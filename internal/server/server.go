// Package server is the NUC role: it plans, keeps the master log, syncs the
// studio players once a minute, sends alerts and backs itself up
// (design sections 4, 7, 11 and 15).
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"rbm/internal/clock"
	"rbm/internal/desk"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/notify"
	"rbm/internal/plan"
	"rbm/internal/store"
)

// Config is the server part of rbm.json.
type Config struct {
	DataDir          string        `json:"dataDir"`
	Listen           string        `json:"listen"` // management pages, management VLAN interface only
	SyncIntervalSec  int           `json:"syncIntervalSec"`
	Notify           notify.Config `json:"notify"`
	OffsiteBackupDir string        `json:"offsiteBackupDir"` // required (design 15.3)
	// OffsiteRemote, if set, is an rclone remote (e.g. "rbmbackup:") that
	// the off-site folder is uploaded to after each nightly backup; the
	// folder is then a local staging copy (SharePoint, set up 22 Dec 2026).
	OffsiteRemote string `json:"offsiteRemote"`
	RclonePath    string `json:"rclonePath"`   // default rclone on PATH
	RcloneConfig  string `json:"rcloneConfig"` // rclone.conf holding the remote's sign-in
	BackupHour    int    `json:"backupHour"`
	// GuideURL is the website's MetaRadio program guide feed, e.g.
	// https://www.rbm.org.au/wp-json/metaradio/v1/stationguide/?station=1.
	// Empty means the programme grid is managed on the Programmes page (design 4.7).
	GuideURL      string `json:"guideUrl"`
	GuideEveryMin int    `json:"guideEveryMin"` // default 60
	// Desk is the studio console bridge to check sponsor plays against
	// (Forum IP bridge, Studio A). Empty URL turns the check off.
	Desk desk.Config `json:"desk"`
}

// Server is the running NUC service.
type Server struct {
	Cfg      Config
	DB       *store.Server
	AudioDir string
	Notify   *notify.Sender
	Now      func() time.Time
	Log      *log.Logger

	mu            sync.Mutex
	clients       map[string]*link.Client
	planKey       string
	lastPlan      time.Time
	lastCycle     time.Time
	lastBeat      time.Time
	lastBackupDay string
	lastGuide     time.Time
	planErr       error
	deskLast      desk.Sample
}

// New prepares a server around an open database.
func New(cfg Config, db *store.Server, logger *log.Logger) *Server {
	if cfg.SyncIntervalSec <= 0 {
		cfg.SyncIntervalSec = 60
	}
	if cfg.BackupHour == 0 {
		cfg.BackupHour = 2
	}
	if cfg.GuideEveryMin <= 0 {
		cfg.GuideEveryMin = 60
	}
	cfg.Desk = cfg.Desk.Defaults()
	if logger == nil {
		logger = log.New(os.Stderr, "rbm server ", log.LstdFlags)
	}
	return &Server{Cfg: cfg, DB: db, AudioDir: filepath.Join(cfg.DataDir, "audio"), Notify: notify.New(cfg.Notify),
		Now: time.Now, Log: logger, clients: map[string]*link.Client{}}
}

// ---------------------------------------------------------------- audio

// StoreAudio keeps a recording by content hash and returns the hash (design 7.5).
func (s *Server) StoreAudio(data []byte) (string, error) { return StoreAudio(s.AudioDir, data) }

// StoreAudio keeps data in dir by its SHA-256 and returns the hash.
func StoreAudio(dir string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	dst := link.AudioPath(dir, sha)
	if _, err := os.Stat(dst); err == nil {
		return sha, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp := dst + ".part"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", err
	}
	return sha, os.Rename(tmp, dst)
}

// ---------------------------------------------------------------- planning

// liveFrom is where the planner's working set of allotments begins: the
// start of last week, so recoveries that cross a week boundary are covered.
func liveFrom(now time.Time) time.Time {
	return clock.WeekStart(clock.WeekOf(clock.BroadcastDay(now)).AddDays(-7))
}

// Replan runs the planner on the stored data and saves the result (design 4.4).
func (s *Server) Replan() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replanLocked()
}

func (s *Server) replanLocked() error {
	now := s.Now()
	st, err := s.DB.Station()
	if err != nil {
		return s.planFailed(err)
	}
	from := liveFrom(now)
	allot, err := s.DB.LiveAllotments(from)
	if err != nil {
		return s.planFailed(err)
	}
	recs, err := s.DB.Records("", from.Add(-24*time.Hour), now.Add(time.Hour))
	if err != nil {
		return s.planFailed(err)
	}
	var plays []model.Play
	for _, r := range recs {
		if r.Play != nil {
			plays = append(plays, *r.Play)
		}
	}
	res := plan.Run(plan.Input{Station: st, Now: now, Allotments: allot, Plays: plays,
		MissReason: s.missReason(st, recs)})
	if err := s.DB.SaveAllotments(from, res.Allotments); err != nil {
		return s.planFailed(err)
	}
	b, _ := json.Marshal(res.Shortfalls)
	s.DB.SetMeta("shortfalls", string(b))
	s.DB.SetMeta("planned_at", now.UTC().Format(time.RFC3339))
	if first, _ := s.DB.Meta("first_planned"); first == "" {
		// The week the system starts in is only planned from this day on.
		s.DB.SetMeta("first_planned", clock.BroadcastDay(now).String())
	}
	s.lastPlan, s.planErr = now, nil
	return nil
}

func (s *Server) planFailed(err error) error {
	s.planErr = err
	s.Log.Printf("planning failed: %v", err)
	return err
}

// missReason explains a missed allotment (design 4.5), in order: a fault on a
// player, a player offline, the programme not using the system at all, or
// spots not played in the breaks that were taken.
func (s *Server) missReason(st *model.Station, recs []model.LogRecord) func(a *model.Allotment) string {
	var faults []time.Time
	offline := s.offlineSpans()
	usedProg := map[string]bool{} // programme|broadcast day with any play or acknowledgement
	for _, r := range recs {
		switch {
		case r.Event != nil && r.Event.Kind == "fault":
			faults = append(faults, r.At)
		case r.Event != nil && r.Event.Kind == "show_ack":
			usedProg[r.Event.Programme+"|"+clock.BroadcastDay(r.At).String()] = true
		case r.Play != nil && r.Play.OnAir:
			usedProg[r.Play.Programme+"|"+clock.BroadcastDay(r.Play.Started).String()] = true
		}
	}
	return func(a *model.Allotment) string {
		from, to := a.SlotStart.Add(-10*time.Minute), clock.NextHour(a.SlotStart).Add(10*time.Minute)
		for _, f := range faults {
			if !f.Before(from) && f.Before(to) {
				return "fault reported on a studio player"
			}
		}
		for _, o := range offline {
			if o.from.Before(clock.NextHour(a.SlotStart)) && (o.to.IsZero() || o.to.After(a.SlotStart)) {
				return "studio player offline"
			}
		}
		if !usedProg[a.Programme+"|"+clock.BroadcastDay(a.SlotStart).String()] {
			return "programme missed (no breaks taken)"
		}
		return "not played in breaks"
	}
}

type offSpan struct {
	from, to time.Time
}

func (s *Server) offlineSpans() []offSpan {
	raw, _ := s.DB.Meta("offline_spans")
	var list []map[string]string
	var out []offSpan
	if json.Unmarshal([]byte(raw), &list) == nil {
		for _, m := range list {
			f, _ := time.Parse(time.RFC3339, m["from"])
			t, _ := time.Parse(time.RFC3339, m["to"])
			out = append(out, offSpan{f, t})
		}
	}
	return out
}

func (s *Server) markOffline(player string, offline bool) {
	raw, _ := s.DB.Meta("offline_spans")
	var list []map[string]string
	json.Unmarshal([]byte(raw), &list)
	now := s.Now().UTC().Format(time.RFC3339)
	if offline {
		list = append(list, map[string]string{"player": player, "from": now, "to": ""})
	} else {
		for i := len(list) - 1; i >= 0; i-- {
			if list[i]["player"] == player && list[i]["to"] == "" {
				list[i]["to"] = now
				break
			}
		}
	}
	// Keep a month of history.
	cut := s.Now().Add(-31 * 24 * time.Hour)
	kept := list[:0]
	for _, m := range list {
		if t, err := time.Parse(time.RFC3339, m["to"]); err == nil && t.Before(cut) {
			continue
		}
		kept = append(kept, m)
	}
	b, _ := json.Marshal(kept)
	s.DB.SetMeta("offline_spans", string(b))
}

// ---------------------------------------------------------------- bundles

// Bundle builds the plan bundle for one player (design 7.3).
func (s *Server) Bundle(p *store.PlayerInfo) (*link.Bundle, error) {
	st, err := s.DB.Station()
	if err != nil {
		return nil, err
	}
	now := s.Now()
	from := clock.HourStart(now).Add(-time.Hour)
	to := now.Add(7 * 24 * time.Hour)
	all, err := s.DB.LiveAllotments(from)
	if err != nil {
		return nil, err
	}
	var open []*model.Allotment
	for _, a := range all {
		if a.State == "open" && a.SlotStart.Before(to) {
			open = append(open, a)
		}
	}
	today := clock.BroadcastDay(now)
	last := clock.BroadcastDay(to)
	seen := map[string]bool{}
	var audio []string
	for _, r := range st.Recordings {
		if r.SHA256 == "" || r.Status != "approved" || seen[r.SHA256] {
			continue
		}
		if (!r.ValidTo.IsZero() && r.ValidTo.Before(today)) || (!r.ValidFrom.IsZero() && r.ValidFrom.After(last)) {
			continue
		}
		seen[r.SHA256] = true
		audio = append(audio, r.SHA256)
	}
	sort.Strings(audio)
	mode := p.Mode
	if mode == "" {
		mode = "on_air"
	}
	b := &link.Bundle{Player: link.PlayerConfig{ID: p.ID, Studio: p.Studio, Mode: mode}, Station: st,
		Allotments: open, Audio: audio}
	raw, _ := json.Marshal(b)
	sum := sha256.Sum256(raw)
	b.Version = hex.EncodeToString(sum[:8])
	b.Made = now
	return b, nil
}

// Relay builds what a player needs to know about the other studio (design 7.2 step 8).
func (s *Server) Relay(p *store.PlayerInfo) (*link.Relay, error) {
	now := s.Now()
	st, err := s.DB.Station()
	if err != nil {
		return nil, err
	}
	gap := time.Duration(st.Settings.PromoRepeatGapMin) * time.Minute
	from := clock.HourStart(now).Add(-time.Hour)
	dayStart := clock.At(clock.BroadcastDay(now), clock.DayStartHour*60)
	if dayStart.After(from) {
		dayStart = from
	}
	recs, err := s.DB.Records("", dayStart, now.Add(time.Minute))
	if err != nil {
		return nil, err
	}
	r := &link.Relay{Made: now}
	for _, rec := range recs {
		if rec.Player == p.ID {
			continue
		}
		switch {
		case rec.Play != nil && !rec.Play.Started.Before(from):
			r.Plays = append(r.Plays, *rec.Play)
		case rec.Event != nil && rec.Event.Kind == "show_ack":
			r.Acks = append(r.Acks, rec)
		}
		if rec.Play != nil && rec.Play.Kind == model.KindProgrammePromo && now.Sub(rec.Play.Started) < gap {
			r.PromosPlayed = append(r.PromosPlayed, *rec.Play)
		}
	}
	return r, nil
}

// ---------------------------------------------------------------- sync

func (s *Server) client(p *store.PlayerInfo) (*link.Client, error) {
	if c := s.clients[p.ID]; c != nil {
		return c, nil
	}
	key, err := hex.DecodeString(p.Key)
	if err != nil || len(key) < 16 {
		return nil, fmt.Errorf("player %s: bad key", p.ID)
	}
	base := p.Address
	if !strings.HasPrefix(base, "http") {
		base = "http://" + base
	}
	c := link.NewClient(p.ID, base, key, p.Counter)
	c.Now = s.Now
	s.clients[p.ID] = c
	return c, nil
}

// expectedOnline: by default a player is expected while a programme is
// scheduled in its studio (design 7.2 step 9).
func (s *Server) expectedOnline(p *store.PlayerInfo, st *model.Station) bool {
	switch p.ExpectedOnline {
	case "always":
		return true
	case "never":
		return false
	}
	o, ok := plan.OccurrenceAt(st, s.Now(), p.Studio)
	return ok && o.Programme.Studio == p.Studio
}

// collect asks a player for its status and new log records. It reports
// whether new records were stored.
func (s *Server) collect(ctx context.Context, p *store.PlayerInfo, st *model.Station) (bool, error) {
	c, err := s.client(p)
	if err != nil {
		return false, err
	}
	p.LastTry = s.Now()
	status, offset, err := c.Status(ctx)
	if err != nil {
		p.Failures++
		p.LastError = err.Error()
		if p.Failures >= 3 && !p.OfflineAlerted {
			p.OfflineAlerted = true
			s.markOffline(p.ID, true)
			if s.expectedOnline(p, st) {
				s.alert("player_offline", fmt.Sprintf("Studio %s player unreachable", p.Studio),
					fmt.Sprintf("The NUC hasn't reached the Studio %s player for %d minutes: %v", p.Studio, p.Failures*s.Cfg.SyncIntervalSec/60, err), "high")
			}
		}
		return false, err
	}
	if p.OfflineAlerted {
		s.markOffline(p.ID, false)
		if s.expectedOnline(p, st) {
			s.alert("player_online", fmt.Sprintf("Studio %s player back", p.Studio), "The NUC can reach it again.", "default")
		}
	}
	p.Failures, p.OfflineAlerted, p.LastError = 0, false, ""
	p.LastSeen, p.Version, p.PlanVersion = s.Now(), status.Version, status.PlanVersion
	p.ClockOffsetMS = offset.Milliseconds()
	if offset > 5*time.Second || offset < -5*time.Second {
		s.alertOncePerDay("clock:"+p.ID, "clock", fmt.Sprintf("Studio %s clock is %s", p.Studio, describeOffset(offset)),
			"Please correct the studio PC's time setting. The player keeps working, using the corrected time.", "high")
	}
	if status.AudioOutput != "" && p.AudioOutput != "" && status.AudioOutput != p.AudioOutput {
		s.alert("device", fmt.Sprintf("Studio %s sound output changed", p.Studio),
			fmt.Sprintf("It was %q and is now %q. Check that the desk channel is still the default output.", p.AudioOutput, status.AudioOutput), "high")
	}
	if status.AudioOutput != "" {
		p.AudioOutput = status.AudioOutput
	}

	added := 0
	for {
		last, _, err := s.DB.LastLog(p.ID)
		if err != nil {
			return added > 0, err
		}
		recs, err := c.Log(ctx, last)
		if err != nil || len(recs) == 0 {
			if err == nil {
				err = c.Ack(ctx, last)
			}
			return added > 0, err
		}
		n, err := s.DB.AddLog(p.ID, recs)
		added += n
		if errors.Is(err, store.ErrChain) {
			s.alert("chain", fmt.Sprintf("Studio %s log doesn't match", p.Studio),
				"Records from the player don't continue the stored log's hash chain. Collection is paused for this player until checked.", "urgent")
			return added > 0, err
		}
		if err != nil {
			return added > 0, err
		}
		s.applyEvents(p, recs, st)
	}
}

// applyEvents acts on events collected from a player.
func (s *Server) applyEvents(p *store.PlayerInfo, recs []model.LogRecord, st *model.Station) {
	for _, r := range recs {
		if r.Event == nil {
			continue
		}
		switch r.Event.Kind {
		case "promo_mode":
			// The most recent change wins, presenter or management (design 7.3).
			prog := st.Programme(r.Event.Programme)
			if prog == nil || !r.At.After(prog.PromoSetAt) {
				continue
			}
			prog.PromoMode = model.PromoMode(r.Event.Value)
			prog.PromoSetAt = r.At
			prog.PromoSetBy = "Studio " + p.Studio
			s.DB.PutEntity(store.KindProgramme, prog.ID, prog, "studio "+p.Studio)
		case "fault":
			s.alert("fault", fmt.Sprintf("Fault reported in Studio %s", p.Studio),
				fmt.Sprintf("%s – %s %s", r.At.In(clock.Sydney).Format("Mon 2 Jan 15:04"), r.Event.Value, r.Event.Note), "urgent")
		case "wrong_programme":
			s.alert("wrong_programme", fmt.Sprintf("Studio %s: wrong programme on screen", p.Studio),
				fmt.Sprintf("%s – %s", r.At.In(clock.Sydney).Format("Mon 2 Jan 15:04"), r.Event.Note), "high")
		case "restart":
			// More than 3 restarts in an hour means the player keeps failing (design 11).
			recent, _ := s.DB.Records("event", r.At.Add(-time.Hour), r.At.Add(time.Second))
			n := 0
			for _, x := range recent {
				if x.Player == p.ID && x.Event != nil && x.Event.Kind == "restart" {
					n++
				}
			}
			if n > 3 {
				key := "restarts:" + p.ID + ":" + clock.HourStart(r.At).Format(time.RFC3339)
				if v, _ := s.DB.Meta(key); v == "" {
					s.DB.SetMeta(key, "1")
					s.alert("restarts", fmt.Sprintf("Studio %s player keeps restarting", p.Studio),
						fmt.Sprintf("It has restarted %d times in the last hour.", n), "high")
				}
			}
		case "volume":
			s.alert("volume", fmt.Sprintf("Studio %s Windows volume changed", p.Studio), r.Event.Note, "high")
		}
	}
}

// deliver sends audio the player lacks, then the plan, then the relay.
// The plan is only sent once every audio upload has succeeded (design 7.2).
func (s *Server) deliver(ctx context.Context, p *store.PlayerInfo) error {
	c, err := s.client(p)
	if err != nil {
		return err
	}
	b, err := s.Bundle(p)
	if err != nil {
		return err
	}
	if b.Version != p.PlanVersion {
		have, err := c.AudioList(ctx)
		if err != nil {
			return err
		}
		got := map[string]bool{}
		for _, h := range have {
			got[h] = true
		}
		for _, sha := range b.Audio {
			if got[sha] {
				continue
			}
			data, err := os.ReadFile(link.AudioPath(s.AudioDir, sha))
			if err != nil {
				return fmt.Errorf("audio %s missing on the NUC: %w", sha[:12], err)
			}
			if err := c.PutAudio(ctx, sha, data); err != nil {
				return fmt.Errorf("sending audio %s: %w", sha[:12], err)
			}
		}
		if err := c.PutPlan(ctx, b); err != nil {
			return err
		}
		p.PlanVersion = b.Version
	}
	r, err := s.Relay(p)
	if err != nil {
		return err
	}
	return c.PutRelay(ctx, r)
}

// Cycle is one round: collect from every player, re-plan if anything
// changed, then deliver plans, audio and relays (design 7.2).
func (s *Server) Cycle(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	players, err := s.DB.Players()
	if err != nil {
		s.Log.Printf("players: %v", err)
		return
	}
	st, err := s.DB.Station()
	if err != nil {
		s.Log.Printf("station: %v", err)
		return
	}
	changed := false
	reachable := map[string]bool{}
	for _, p := range players {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		n, err := s.collect(cctx, p, st)
		cancel()
		changed = changed || n
		reachable[p.ID] = err == nil
		if err != nil {
			s.Log.Printf("collect %s: %v", p.ID, err)
		}
	}
	key := s.DB.DataVersion() + "|" + clock.HourStart(s.Now()).Format(time.RFC3339)
	if changed || key != s.planKey {
		if s.replanLocked() == nil {
			s.planKey = key
		}
	}
	for _, p := range players {
		if reachable[p.ID] {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			if err := s.deliver(cctx, p); err != nil {
				p.LastError = err.Error()
				s.Log.Printf("deliver %s: %v", p.ID, err)
			}
			cancel()
		}
		if c := s.clients[p.ID]; c != nil {
			p.Counter = c.Counter()
		}
		if err := s.DB.PutPlayer(p); err != nil {
			s.Log.Printf("save player %s: %v", p.ID, err)
		}
	}
	s.lastCycle = s.Now()
}

// ---------------------------------------------------------------- alerts

func (s *Server) alert(kind, title, body, priority string) {
	if err := s.DB.Enqueue(kind, title, body, priority); err != nil {
		s.Log.Printf("alert %s: %v", title, err)
	}
	s.Log.Printf("ALERT %s: %s", title, body)
}

func (s *Server) alertOncePerDay(key, kind, title, body, priority string) {
	day := clock.BroadcastDay(s.Now()).String()
	if v, _ := s.DB.Meta("alerted:" + key); v == day {
		return
	}
	s.DB.SetMeta("alerted:"+key, day)
	s.alert(kind, title, body, priority)
}

// FlushNotifications sends queued alerts; failures stay queued for retry.
func (s *Server) FlushNotifications(ctx context.Context) {
	if !s.Notify.Configured() {
		return
	}
	pending, err := s.DB.PendingNotifications()
	if err != nil {
		return
	}
	for _, n := range pending {
		err := s.Notify.Send(ctx, n.Title, n.Body, n.Priority)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		s.DB.MarkNotification(n.ID, err == nil, msg)
	}
}

// healthy is true while planning and syncing are working; only then is the
// outside heartbeat sent, so a hung server also stops pinging (design 11).
func (s *Server) healthy() bool {
	now := s.Now()
	return s.planErr == nil && now.Sub(s.lastPlan) < 2*time.Hour && now.Sub(s.lastCycle) < 10*time.Minute
}

func (s *Server) heartbeat(ctx context.Context) {
	if s.Now().Sub(s.lastBeat) < 5*time.Minute || !s.healthy() {
		return
	}
	if err := s.Notify.Heartbeat(ctx); err != nil {
		s.Log.Printf("heartbeat: %v", err)
		return
	}
	s.lastBeat = s.Now()
}

// ---------------------------------------------------------------- backups

// BackupIfDue makes the nightly backup and the off-site copy (design 15.3).
func (s *Server) BackupIfDue() {
	now := s.Now().In(clock.Sydney)
	day := now.Format("2006-01-02")
	if now.Hour() != s.Cfg.BackupHour || s.lastBackupDay == day {
		return
	}
	if v, _ := s.DB.Meta("backup_day"); v == day {
		s.lastBackupDay = day
		return
	}
	s.lastBackupDay = day
	if err := s.Backup(now); err != nil {
		s.alert("backup", "Nightly backup failed", err.Error(), "high")
		return
	}
	s.DB.SetMeta("backup_day", day)
}

// Backup writes tonight's database copy, prunes old copies and mirrors the
// database and audio to the off-site folder.
func (s *Server) Backup(now time.Time) error {
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	name := "rbm-" + now.Format("2006-01-02") + ".db"
	if err := s.DB.Backup(filepath.Join(dir, name)); err != nil {
		return err
	}
	pruneBackups(dir, now)
	if s.Cfg.OffsiteBackupDir == "" {
		s.alertOncePerDay("offsite", "backup", "No off-site backup set",
			"Set an off-site backup folder in rbm.json (offsiteBackupDir). Until then a dead NUC disk would lose the deals and the proof-of-broadcast log.", "high")
		return nil
	}
	off := s.Cfg.OffsiteBackupDir
	if err := copyFile(filepath.Join(dir, name), filepath.Join(off, "backups", name)); err != nil {
		return fmt.Errorf("off-site copy: %w", err)
	}
	if err := s.copyAudio(off); err != nil {
		return fmt.Errorf("off-site copy: %w", err)
	}
	if s.Cfg.OffsiteRemote == "" {
		return nil
	}
	// The remote keeps every copy; the local staging folder is pruned like
	// the backups folder.
	pruneBackups(filepath.Join(off, "backups"), now)
	return s.Upload()
}

// Upload sends the off-site folder to the rclone remote (SharePoint). Only
// new or changed files are sent, and nothing on the remote is deleted.
func (s *Server) Upload() error {
	bin := s.Cfg.RclonePath
	if bin == "" {
		bin = "rclone"
	}
	args := []string{"copy", s.Cfg.OffsiteBackupDir, s.Cfg.OffsiteRemote, "--exclude", "*.part", "--transfers", "2", "--retries", "5", "--low-level-retries", "20"}
	if s.Cfg.RcloneConfig != "" {
		args = append(args, "--config", s.Cfg.RcloneConfig)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 600 {
			msg = "…" + msg[len(msg)-600:]
		}
		return fmt.Errorf("upload to %s failed: %v %s", s.Cfg.OffsiteRemote, err, msg)
	}
	s.Log.Printf("off-site upload to %s done", s.Cfg.OffsiteRemote)
	return nil
}

// firstUpload makes a backup and uploads it as soon as an off-site remote is
// first set, rather than waiting for the night (and alerts if it fails).
func (s *Server) firstUpload() {
	if s.Cfg.OffsiteRemote == "" {
		return
	}
	key := "offsite_first_" + s.Cfg.OffsiteRemote
	if v, _ := s.DB.Meta(key); v != "" {
		return
	}
	if err := s.Backup(s.Now().In(clock.Sydney)); err != nil {
		s.alert("backup", "Off-site backup failed", err.Error(), "high")
		return
	}
	s.DB.SetMeta(key, s.Now().UTC().Format(time.RFC3339))
	s.alert("backup", "Off-site backup working", "The first backup was uploaded to "+s.Cfg.OffsiteRemote+". From now on it's uploaded after each night's backup, and you'll only hear about it if an upload fails.", "low")
}

// copyAudio mirrors the audio store into the off-site folder.
func (s *Server) copyAudio(off string) error {
	return filepath.WalkDir(s.AudioDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".part") {
			return err
		}
		rel, _ := filepath.Rel(s.AudioDir, path)
		dst := filepath.Join(off, "audio", rel)
		if _, err := os.Stat(dst); err == nil {
			return nil // audio never changes once stored
		}
		return copyFile(path, dst)
	})
}

// pruneBackups keeps 14 daily copies and 8 weekly (Monday) copies.
func pruneBackups(dir string, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		n := e.Name()
		if !strings.HasPrefix(n, "rbm-") || !strings.HasSuffix(n, ".db") {
			continue
		}
		d, err := time.ParseInLocation("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(n, "rbm-"), ".db"), clock.Sydney)
		if err != nil {
			continue
		}
		age := now.Sub(d)
		keep := age < 14*24*time.Hour || (d.Weekday() == time.Monday && age < 8*7*24*time.Hour)
		if !keep {
			os.Remove(filepath.Join(dir, n))
		}
	}
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------------------------------------------------------------- loop

// Run is the server's main loop until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	if err := s.Replan(); err != nil {
		s.Log.Printf("first plan: %v", err)
	}
	go s.deskLoop(ctx)
	go s.firstUpload()
	tick := time.NewTicker(time.Duration(s.Cfg.SyncIntervalSec) * time.Second)
	defer tick.Stop()
	for {
		s.Cycle(ctx)
		s.GuideIfDue(ctx)
		s.FlushNotifications(ctx)
		s.heartbeat(ctx)
		s.BackupIfDue()
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func describeOffset(d time.Duration) string {
	dir := "fast"
	if d < 0 {
		dir, d = "slow", -d
	}
	d = d.Round(time.Second)
	m, sec := int(d/time.Minute), int(d%time.Minute/time.Second)
	if m > 0 {
		return fmt.Sprintf("%d min %d s %s", m, sec, dir)
	}
	return fmt.Sprintf("%d s %s", sec, dir)
}
