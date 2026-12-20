package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"rbm/internal/model"
)

var serverMigrations = []string{`
CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE entity(kind TEXT NOT NULL, id TEXT NOT NULL, data TEXT NOT NULL,
	updated_at INTEGER NOT NULL, updated_by TEXT NOT NULL, PRIMARY KEY(kind, id));
CREATE TABLE entity_history(seq INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, id TEXT NOT NULL,
	old TEXT, new TEXT, by TEXT NOT NULL, at INTEGER NOT NULL);
CREATE TABLE allotment(id TEXT PRIMARY KEY, deal TEXT NOT NULL, programme TEXT NOT NULL,
	slot_start INTEGER NOT NULL, week TEXT NOT NULL, state TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX allotment_slot ON allotment(slot_start);
CREATE TABLE log(player TEXT NOT NULL, seq INTEGER NOT NULL, type TEXT NOT NULL, at INTEGER NOT NULL,
	programme TEXT, recording TEXT, deal TEXT, allotment TEXT, counted INTEGER, on_air INTEGER,
	completed INTEGER, started INTEGER, played_ms INTEGER, data TEXT NOT NULL,
	prev_hash TEXT NOT NULL, hash TEXT NOT NULL, collected_at INTEGER NOT NULL, PRIMARY KEY(player, seq));
CREATE INDEX log_started ON log(started);
CREATE TABLE log_note(player TEXT NOT NULL, seq INTEGER NOT NULL, note TEXT NOT NULL, by TEXT NOT NULL, at INTEGER NOT NULL);
CREATE TABLE player(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE notification(id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, title TEXT NOT NULL,
	body TEXT NOT NULL, priority TEXT NOT NULL, created INTEGER NOT NULL, sent INTEGER NOT NULL DEFAULT 0,
	attempts INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '')
`, `
CREATE TABLE desk_sample(at INTEGER NOT NULL, data TEXT NOT NULL);
CREATE INDEX desk_sample_at ON desk_sample(at);
CREATE TABLE desk_check(player TEXT NOT NULL, seq INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(player, seq))
`}

// Server is the NUC's database.
type Server struct {
	db   *sql.DB
	path string
}

// OpenServer opens the server database at path.
func OpenServer(path string) (*Server, error) {
	db, err := open(path, serverMigrations)
	if err != nil {
		return nil, err
	}
	return &Server{db: db, path: path}, nil
}

func (s *Server) Close() error { return s.db.Close() }

// ---------------------------------------------------------------- meta

func (s *Server) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Server) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ---------------------------------------------------------------- station data

// Entity kinds stored as JSON, one row each, with full change history (R28).
const (
	KindSettings  = "settings"
	KindConfig    = "config"
	KindProgramme = "programme"
	KindDeal      = "deal"
	KindRecording = "recording"
	KindDueRule   = "due_rule"
	KindChange    = "programme_change"
)

// PutEntity stores v under (kind, id) and records the change in history.
func (s *Server) PutEntity(kind, id string, v any, by string) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old sql.NullString
	err = tx.QueryRow(`SELECT data FROM entity WHERE kind = ? AND id = ?`, kind, id).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old.Valid && old.String == string(b) {
		return nil // unchanged
	}
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO entity(kind, id, data, updated_at, updated_by) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(kind, id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		kind, id, string(b), now, by); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO entity_history(kind, id, old, new, by, at) VALUES(?, ?, ?, ?, ?, ?)`,
		kind, id, old, string(b), by, now); err != nil {
		return err
	}
	if err := s.bumpData(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteEntity removes (kind, id), recording it in history.
func (s *Server) DeleteEntity(kind, id, by string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old sql.NullString
	tx.QueryRow(`SELECT data FROM entity WHERE kind = ? AND id = ?`, kind, id).Scan(&old)
	if _, err := tx.Exec(`DELETE FROM entity WHERE kind = ? AND id = ?`, kind, id); err != nil {
		return err
	}
	tx.Exec(`INSERT INTO entity_history(kind, id, old, new, by, at) VALUES(?, ?, ?, NULL, ?, ?)`, kind, id, old, by, time.Now().UnixMilli())
	if err := s.bumpData(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// bumpData increments the data version so the planner knows to re-run.
func (s *Server) bumpData(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('data_version', '1')
		ON CONFLICT(key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)`)
	return err
}

// DataVersion changes whenever station data changes.
func (s *Server) DataVersion() string {
	v, _ := s.Meta("data_version")
	return v
}

func (s *Server) entities(kind string, each func(data []byte) error) error {
	rows, err := s.db.Query(`SELECT data FROM entity WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return err
		}
		if err := each(b); err != nil {
			return err
		}
	}
	return rows.Err()
}

// GetEntity loads one entity into v; it reports false if absent.
func (s *Server) GetEntity(kind, id string, v any) (bool, error) {
	var b []byte
	err := s.db.QueryRow(`SELECT data FROM entity WHERE kind = ? AND id = ?`, kind, id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// Station assembles the station from stored entities and prepares it.
func (s *Server) Station() (*model.Station, error) {
	st := &model.Station{}
	if _, err := s.GetEntity(KindSettings, "station", &st.Settings); err != nil {
		return nil, err
	}
	load := func(kind string, add func([]byte) error) error { return s.entities(kind, add) }
	err := errors.Join(
		load(KindProgramme, func(b []byte) error {
			var v model.Programme
			st.Programmes = append(st.Programmes, &v)
			return json.Unmarshal(b, &v)
		}),
		load(KindDeal, func(b []byte) error {
			var v model.Deal
			st.Deals = append(st.Deals, &v)
			return json.Unmarshal(b, &v)
		}),
		load(KindRecording, func(b []byte) error {
			var v model.Recording
			st.Recordings = append(st.Recordings, &v)
			return json.Unmarshal(b, &v)
		}),
		load(KindDueRule, func(b []byte) error {
			var v model.DueRule
			st.DueRules = append(st.DueRules, &v)
			return json.Unmarshal(b, &v)
		}),
		load(KindChange, func(b []byte) error {
			var v model.ProgrammeChange
			st.Changes = append(st.Changes, v)
			return json.Unmarshal(b, &st.Changes[len(st.Changes)-1])
		}),
	)
	if err != nil {
		return nil, err
	}
	return st, st.Prepare()
}

// ImportStation stores a whole station (used by `rbm import-json`).
func (s *Server) ImportStation(st *model.Station, by string) error {
	put := func(kind, id string, v any) error { return s.PutEntity(kind, id, v, by) }
	errs := []error{put(KindSettings, "station", st.Settings)}
	for _, p := range st.Programmes {
		errs = append(errs, put(KindProgramme, p.ID, p))
	}
	for _, d := range st.Deals {
		errs = append(errs, put(KindDeal, d.ID, d))
	}
	for _, r := range st.Recordings {
		errs = append(errs, put(KindRecording, r.ID, r))
	}
	for _, r := range st.DueRules {
		errs = append(errs, put(KindDueRule, r.ID, r))
	}
	for _, c := range st.Changes {
		errs = append(errs, put(KindChange, fmt.Sprintf("%s|%s", c.Date, c.Programme), c))
	}
	return errors.Join(errs...)
}

// ---------------------------------------------------------------- allotments

// LiveAllotments returns allotments with slots from `since` onward.
func (s *Server) LiveAllotments(since time.Time) ([]*model.Allotment, error) {
	rows, err := s.db.Query(`SELECT data FROM allotment WHERE slot_start >= ? ORDER BY slot_start, id`, ms(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Allotment
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var a model.Allotment
		if err := json.Unmarshal(b, &a); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// SaveAllotments replaces every allotment from `since` onward with list.
// Older allotments are kept as history.
func (s *Server) SaveAllotments(since time.Time, list []*model.Allotment) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM allotment WHERE slot_start >= ?`, ms(since)); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO allotment(id, deal, programme, slot_start, week, state, data) VALUES(?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, a := range list {
		if a.SlotStart.Before(since) {
			continue
		}
		b, _ := json.Marshal(a)
		if _, err := stmt.Exec(a.ID, a.Deal, a.Programme, ms(a.SlotStart), a.Week.String(), a.State, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- log

// ErrChain means collected records don't continue the stored hash chain.
var ErrChain = errors.New("log records do not continue the stored hash chain")

// LastLog returns the highest stored sequence number and hash for a player.
func (s *Server) LastLog(player string) (int64, string, error) {
	var seq int64
	var hash string
	err := s.db.QueryRow(`SELECT seq, hash FROM log WHERE player = ? ORDER BY seq DESC LIMIT 1`, player).Scan(&seq, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return seq, hash, err
}

// AddLog stores records collected from a player. They must continue the
// player's hash chain exactly; records already stored are skipped (so a
// repeated collection is harmless).
func (s *Server) AddLog(player string, recs []model.LogRecord) (added int, err error) {
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var lastSeq int64
	var lastHash string
	if err := tx.QueryRow(`SELECT seq, hash FROM log WHERE player = ? ORDER BY seq DESC LIMIT 1`, player).Scan(&lastSeq, &lastHash); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	now := time.Now().UnixMilli()
	for _, r := range recs {
		if r.Seq <= lastSeq {
			continue
		}
		if r.Seq != lastSeq+1 || r.PrevHash != lastHash || !r.Verify() || r.Player != player {
			return added, fmt.Errorf("%w: player %s seq %d", ErrChain, player, r.Seq)
		}
		b, _ := json.Marshal(r)
		var p model.Play
		if r.Play != nil {
			p = *r.Play
		}
		prog := p.Programme
		if r.Event != nil {
			prog = r.Event.Programme
		}
		if _, err := tx.Exec(`INSERT INTO log(player, seq, type, at, programme, recording, deal, allotment, counted, on_air,
			completed, started, played_ms, data, prev_hash, hash, collected_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			player, r.Seq, r.Type, ms(r.At), prog, p.Recording, p.Deal, p.Allotment, b2i(p.Counted), b2i(p.OnAir),
			b2i(p.Completed), ms(p.Started), p.PlayedMS, string(b), r.PrevHash, r.Hash, now); err != nil {
			return added, err
		}
		lastSeq, lastHash = r.Seq, r.Hash
		added++
	}
	return added, tx.Commit()
}

// Records returns log records of the given type ("" = all) with At in [from, to).
func (s *Server) Records(typ string, from, to time.Time) ([]model.LogRecord, error) {
	q := `SELECT data FROM log WHERE at >= ? AND at < ?`
	args := []any{ms(from), ms(to)}
	if typ != "" {
		q += ` AND type = ?`
		args = append(args, typ)
	}
	rows, err := s.db.Query(q+` ORDER BY at, player, seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LogRecord
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var r model.LogRecord
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.applyCountedNotes(out)
}

// CountedAsPlayed starts a log note that counts a play cut short as played:
// it went to air, but was stopped in its last moments (decided 19 Dec 2026,
// for a sponsor read stopped one second before its end). The log record
// itself is never changed; every reader sees the play as completed.
const CountedAsPlayed = "Counted as played"

func (s *Server) applyCountedNotes(recs []model.LogRecord) error {
	short := false
	for _, r := range recs {
		if r.Play != nil && !r.Play.Completed {
			short = true
			break
		}
	}
	if !short {
		return nil
	}
	rows, err := s.db.Query(`SELECT player, seq FROM log_note WHERE note LIKE ?`, CountedAsPlayed+"%")
	if err != nil {
		return err
	}
	defer rows.Close()
	counted := map[string]bool{}
	for rows.Next() {
		var p string
		var seq int64
		if err := rows.Scan(&p, &seq); err != nil {
			return err
		}
		counted[fmt.Sprintf("%s|%d", p, seq)] = true
	}
	for i := range recs {
		if p := recs[i].Play; p != nil && !p.Completed && counted[fmt.Sprintf("%s|%d", recs[i].Player, recs[i].Seq)] {
			c := *p
			c.Completed = true // PlayedMS stays what aired, for the hour's limit
			recs[i].Play = &c
		}
	}
	return rows.Err()
}

// Plays returns plays (as the planner wants them) started in [from, to).
func (s *Server) Plays(from, to time.Time) ([]model.Play, error) {
	recs, err := s.Records("play", from, to)
	if err != nil {
		return nil, err
	}
	out := make([]model.Play, 0, len(recs))
	for _, r := range recs {
		if r.Play != nil {
			out = append(out, *r.Play)
		}
	}
	return out, nil
}

// VerifyChain re-checks every stored record of a player. It returns the first
// broken sequence number, or 0 if the chain is intact (design 10).
func (s *Server) VerifyChain(player string) (int64, error) {
	rows, err := s.db.Query(`SELECT data FROM log WHERE player = ? ORDER BY seq`, player)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	prev, want := "", int64(1)
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return 0, err
		}
		var r model.LogRecord
		if err := json.Unmarshal(b, &r); err != nil || r.Seq != want || r.PrevHash != prev || !r.Verify() {
			return want, nil
		}
		prev, want = r.Hash, want+1
	}
	return 0, rows.Err()
}

// ---------------------------------------------------------------- players

// PlayerInfo is a paired studio player and its last known status.
type PlayerInfo struct {
	ID             string    `json:"id"`
	Studio         string    `json:"studio"`
	Address        string    `json:"address"` // host:port on the presenter VLAN
	Key            string    `json:"key"`     // hex HMAC key shared with the player
	Mode           string    `json:"mode"`    // on_air / test
	ExpectedOnline string    `json:"expectedOnline"`
	Counter        int64     `json:"counter"`
	LastSeen       time.Time `json:"lastSeen"`
	LastTry        time.Time `json:"lastTry"`
	Failures       int       `json:"failures"`
	OfflineAlerted bool      `json:"offlineAlerted"`
	Version        string    `json:"version"`
	ClockOffsetMS  int64     `json:"clockOffsetMs"`
	PlanVersion    string    `json:"planVersion"`
	AudioOutput    string    `json:"audioOutput"`
	DiskFreeMB     int64     `json:"diskFreeMb"`
	LastError      string    `json:"lastError"`
}

func (s *Server) PutPlayer(p *PlayerInfo) error {
	b, _ := json.Marshal(p)
	_, err := s.db.Exec(`INSERT INTO player(id, data) VALUES(?, ?) ON CONFLICT(id) DO UPDATE SET data = excluded.data`, p.ID, string(b))
	return err
}

func (s *Server) Players() ([]*PlayerInfo, error) {
	rows, err := s.db.Query(`SELECT data FROM player ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PlayerInfo
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var p PlayerInfo
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- notifications

type Notification struct {
	ID       int64
	Kind     string
	Title    string
	Body     string
	Priority string // urgent / high / default / low
	Created  time.Time
	Attempts int
}

// Enqueue adds an alert to send.
func (s *Server) Enqueue(kind, title, body, priority string) error {
	_, err := s.db.Exec(`INSERT INTO notification(kind, title, body, priority, created) VALUES(?, ?, ?, ?, ?)`,
		kind, title, body, priority, time.Now().UnixMilli())
	return err
}

// PendingNotifications returns unsent alerts, oldest first.
func (s *Server) PendingNotifications() ([]Notification, error) {
	rows, err := s.db.Query(`SELECT id, kind, title, body, priority, created, attempts FROM notification WHERE sent = 0 ORDER BY id LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		var created int64
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Priority, &created, &n.Attempts); err != nil {
			return nil, err
		}
		n.Created = fromMS(created)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Server) MarkNotification(id int64, sent bool, errText string) error {
	_, err := s.db.Exec(`UPDATE notification SET sent = ?, attempts = attempts + 1, error = ? WHERE id = ?`,
		b2i(sent), errText, id)
	return err
}

// ---------------------------------------------------------------- backup

// Backup writes a consistent copy of the database to dest (design 15.3).
func (s *Server) Backup(dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	os.Remove(dest)
	_, err := s.db.Exec(`VACUUM INTO ?`, dest)
	return err
}

// AllotmentsBetween returns allotments with slots in [from, to).
func (s *Server) AllotmentsBetween(from, to time.Time) ([]*model.Allotment, error) {
	rows, err := s.db.Query(`SELECT data FROM allotment WHERE slot_start >= ? AND slot_start < ? ORDER BY slot_start, id`, ms(from), ms(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Allotment
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var a model.Allotment
		if err := json.Unmarshal(b, &a); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// Change is one entry of an entity's history (R28: who changed what, when).
type Change struct {
	Kind, ID, Old, New, By string
	At                     time.Time
}

// History returns recent changes of a kind ("" = all), newest first.
func (s *Server) History(kind string, limit int) ([]Change, error) {
	q := `SELECT kind, id, COALESCE(old, ''), COALESCE(new, ''), by, at FROM entity_history`
	args := []any{}
	if kind != "" {
		q += ` WHERE kind = ?`
		args = append(args, kind)
	}
	rows, err := s.db.Query(q+` ORDER BY seq DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Change
	for rows.Next() {
		var c Change
		var at int64
		if err := rows.Scan(&c.Kind, &c.ID, &c.Old, &c.New, &c.By, &at); err != nil {
			return nil, err
		}
		c.At = fromMS(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddNote attaches a correction note to a log record (R51).
func (s *Server) AddNote(player string, seq int64, note, by string) error {
	_, err := s.db.Exec(`INSERT INTO log_note(player, seq, note, by, at) VALUES(?, ?, ?, ?, ?)`, player, seq, note, by, time.Now().UnixMilli())
	return err
}

// Notes returns correction notes keyed by "player|seq".
func (s *Server) Notes() (map[string][]string, error) {
	rows, err := s.db.Query(`SELECT player, seq, note, by, at FROM log_note ORDER BY at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var p, note, by string
		var seq, at int64
		if err := rows.Scan(&p, &seq, &note, &by, &at); err != nil {
			return nil, err
		}
		k := fmt.Sprintf("%s|%d", p, seq)
		out[k] = append(out[k], fmt.Sprintf("%s (%s, %s)", note, by, fromMS(at).Format("2 Jan 15:04")))
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- studio desk

// AddDeskSample keeps one reading of the studio desk (see package desk).
func (s *Server) AddDeskSample(at time.Time, data []byte) error {
	_, err := s.db.Exec(`INSERT INTO desk_sample(at, data) VALUES(?, ?)`, ms(at), string(data))
	return err
}

// DeskSamples returns the readings between from and to, oldest first.
func (s *Server) DeskSamples(from, to time.Time) ([][]byte, error) {
	rows, err := s.db.Query(`SELECT data FROM desk_sample WHERE at >= ? AND at <= ? ORDER BY at`, ms(from), ms(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, []byte(b))
	}
	return out, rows.Err()
}

// PruneDeskSamples drops readings older than before; each play's verdict is kept.
func (s *Server) PruneDeskSamples(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM desk_sample WHERE at < ?`, ms(before))
	return err
}

// UncheckedPlays returns player's on-air plays logged since, with no desk verdict yet.
func (s *Server) UncheckedPlays(player string, since time.Time) ([]model.LogRecord, error) {
	rows, err := s.db.Query(`SELECT data FROM log l WHERE type = 'play' AND player = ? AND at >= ? AND on_air = 1
		AND NOT EXISTS (SELECT 1 FROM desk_check d WHERE d.player = l.player AND d.seq = l.seq) ORDER BY at`, player, ms(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LogRecord
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var r model.LogRecord
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveDeskCheck keeps the desk verdict on one play.
func (s *Server) SaveDeskCheck(player string, seq int64, data []byte) error {
	_, err := s.db.Exec(`INSERT INTO desk_check(player, seq, data) VALUES(?, ?, ?)
		ON CONFLICT(player, seq) DO UPDATE SET data = excluded.data`, player, seq, string(data))
	return err
}

// DeskChecks returns the desk verdicts on plays logged between from and to,
// keyed "player/seq".
func (s *Server) DeskChecks(from, to time.Time) (map[string][]byte, error) {
	rows, err := s.db.Query(`SELECT d.player, d.seq, d.data FROM desk_check d JOIN log l ON l.player = d.player AND l.seq = d.seq
		WHERE l.at >= ? AND l.at < ?`, ms(from), ms(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var p, b string
		var seq int64
		if err := rows.Scan(&p, &seq, &b); err != nil {
			return nil, err
		}
		out[fmt.Sprintf("%s/%d", p, seq)] = []byte(b)
	}
	return out, rows.Err()
}
