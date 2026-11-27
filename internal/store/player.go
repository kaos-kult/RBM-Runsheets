package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"rbm/internal/model"
)

var playerMigrations = []string{`
CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE log(seq INTEGER PRIMARY KEY, at INTEGER NOT NULL, data TEXT NOT NULL, hash TEXT NOT NULL,
	acked INTEGER NOT NULL DEFAULT 0)
`}

// Player is a studio PC's database: the plan bundle it holds, its own log and
// the replay counter for signed requests.
type Player struct {
	db   *sql.DB
	id   string
	mu   sync.Mutex // serialises appends so the chain stays linear
	last struct {
		seq  int64
		hash string
	}
}

// OpenPlayer opens a player database.
func OpenPlayer(path, playerID string) (*Player, error) {
	db, err := open(path, playerMigrations)
	if err != nil {
		return nil, err
	}
	p := &Player{db: db, id: playerID}
	err = db.QueryRow(`SELECT seq, hash FROM log ORDER BY seq DESC LIMIT 1`).Scan(&p.last.seq, &p.last.hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, err
	}
	return p, nil
}

func (p *Player) Close() error { return p.db.Close() }

func (p *Player) meta(key string) string {
	var v string
	p.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	return v
}

func (p *Player) setMeta(tx interface {
	Exec(string, ...any) (sql.Result, error)
}, key, value string) error {
	_, err := tx.Exec(`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// AcceptCounter records a request counter if it is higher than any seen
// before. Replays are refused by counter, never by clock (design 7.1).
func (p *Player) AcceptCounter(c int64) (bool, error) {
	tx, err := p.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur string
	tx.QueryRow(`SELECT value FROM meta WHERE key = 'counter'`).Scan(&cur)
	last, _ := strconv.ParseInt(cur, 10, 64)
	if c <= last {
		return false, nil
	}
	if err := p.setMeta(tx, "counter", strconv.FormatInt(c, 10)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Append seals a record onto the chain and stores it before returning, so a
// play's start is on disk before its audio starts (design 6.1).
func (p *Player) Append(r model.LogRecord) (model.LogRecord, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r.Seq = p.last.seq + 1
	r.Player = p.id
	if r.At.IsZero() {
		r.At = time.Now()
	}
	r.Seal(p.last.hash)
	b, _ := json.Marshal(r)
	if _, err := p.db.Exec(`INSERT INTO log(seq, at, data, hash) VALUES(?, ?, ?, ?)`, r.Seq, ms(r.At), string(b), r.Hash); err != nil {
		return r, err
	}
	p.last.seq, p.last.hash = r.Seq, r.Hash
	return r, nil
}

// LastSeq is the highest sequence number in the log.
func (p *Player) LastSeq() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last.seq
}

// LogAfter returns up to limit records after seq, oldest first.
func (p *Player) LogAfter(seq int64, limit int) ([]model.LogRecord, error) {
	rows, err := p.db.Query(`SELECT data FROM log WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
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

// Since returns records with At at or after t (for building breaks locally).
func (p *Player) Since(t time.Time) ([]model.LogRecord, error) {
	rows, err := p.db.Query(`SELECT data FROM log WHERE at >= ? ORDER BY seq`, ms(t))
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

// Ack marks records up to seq as collected by the server. Collected records
// are kept for 90 days anyway (design 7.2).
func (p *Player) Ack(upto int64) error {
	if _, err := p.db.Exec(`UPDATE log SET acked = 1 WHERE seq <= ?`, upto); err != nil {
		return err
	}
	_, err := p.db.Exec(`DELETE FROM log WHERE acked = 1 AND at < ? AND seq < (SELECT MAX(seq) FROM log)`,
		time.Now().Add(-90*24*time.Hour).UnixMilli())
	return err
}

// AckedSeq is the highest sequence number the server has confirmed.
func (p *Player) AckedSeq() int64 {
	var v sql.NullInt64
	p.db.QueryRow(`SELECT MAX(seq) FROM log WHERE acked = 1`).Scan(&v)
	return v.Int64
}

// Bundle returns the stored plan bundle (raw JSON) and its version.
func (p *Player) Bundle() ([]byte, string) {
	return []byte(p.meta("bundle")), p.meta("bundle_version")
}

// SetBundle stores a new plan bundle.
func (p *Player) SetBundle(raw []byte, version string) error {
	tx, err := p.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := p.setMeta(tx, "bundle", string(raw)); err != nil {
		return err
	}
	if err := p.setMeta(tx, "bundle_version", version); err != nil {
		return err
	}
	return tx.Commit()
}

// Relay returns the latest relay document from the server.
func (p *Player) Relay() []byte { return []byte(p.meta("relay")) }

// SetRelay stores a relay document.
func (p *Player) SetRelay(raw []byte) error { return p.setMeta(p.db, "relay", string(raw)) }

// Meta and SetMeta expose small player settings (e.g. last sync time).
func (p *Player) Meta(key string) string          { return p.meta(key) }
func (p *Player) SetMeta(key, value string) error { return p.setMeta(p.db, key, value) }
