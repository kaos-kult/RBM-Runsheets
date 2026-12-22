package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/store"
)

type studio struct {
	id    string
	store *store.Player
	http  *httptest.Server
	dir   string
	now   time.Time
	key   []byte
	got   *link.Bundle
}

type rig struct {
	t       *testing.T
	srv     *Server
	now     time.Time
	studios map[string]*studio
	dir     string
}

// Monday 30 Nov 2026, 09:10 Sydney: "Morning Show" (09:00-11:00) is on air.
var monday = clock.D(2026, time.November, 30)

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	db, err := store.OpenServer(filepath.Join(dir, "server", "rbm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := &rig{t: t, now: clock.At(monday, 9*60+10), studios: map[string]*studio{}, dir: dir}
	r.srv = New(Config{DataDir: filepath.Join(dir, "server"), OffsiteBackupDir: filepath.Join(dir, "offsite")}, db,
		log.New(io.Discard, "", 0))
	r.srv.Now = func() time.Time { return r.now }

	st := &model.Station{
		Programmes: []*model.Programme{{ID: "MON-0900", Name: "Morning Show", Weekday: "Monday", Start: "09:00", End: "11:00", Sponsorship: true}},
		Deals:      []*model.Deal{{ID: "D1", Sponsor: "Pies", Quota: 7, Status: "active", Counts: true}},
		DueRules:   []*model.DueRule{{ID: "R1", Item: "CNB", Strength: model.Notice, Hour: 1}},
	}
	for i, spec := range []struct{ id, group string }{{"A1", "D1"}, {"CNB", "CNB"}} {
		sha, err := r.srv.StoreAudio([]byte(fmt.Sprintf("audio %d %s", i, spec.id)))
		if err != nil {
			t.Fatal(err)
		}
		kind := model.KindSponsorship
		if spec.group == "CNB" {
			kind = model.KindCommunity
		}
		st.Recordings = append(st.Recordings, &model.Recording{ID: spec.id, Group: spec.group, Kind: kind, SHA256: sha,
			DurationMS: 30_000, Status: "approved", Counts: kind == model.KindSponsorship, Title: spec.id})
	}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := db.ImportStation(st, "test"); err != nil {
		t.Fatal(err)
	}
	r.addStudio("A")
	r.addStudio("B")
	return r
}

func (r *rig) addStudio(letter string) *studio {
	s := &studio{id: "studio-" + letter, dir: filepath.Join(r.dir, "studio"+letter), now: r.now}
	ps, err := store.OpenPlayer(filepath.Join(s.dir, "player.db"), s.id)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { ps.Close() })
	s.store = ps
	s.key = []byte(strings.Repeat(letter, 32))
	h := link.NewPlayerHandler(link.PlayerOptions{ID: s.id, Studio: letter, Version: "test", Key: s.key, Store: ps,
		AudioDir: filepath.Join(s.dir, "audio"), Now: func() time.Time { return s.now },
		OnBundle: func(b *link.Bundle) { s.got = b }})
	s.http = httptest.NewServer(h)
	r.t.Cleanup(s.http.Close)
	r.studios[letter] = s
	if err := r.srv.DB.PutPlayer(&store.PlayerInfo{ID: s.id, Studio: letter, Address: s.http.URL,
		Key: hex.EncodeToString(s.key), Mode: "on_air", ExpectedOnline: "always"}); err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *rig) cycle() { r.srv.Cycle(context.Background()) }

func (r *rig) alerts(kind string) int {
	ns, _ := r.srv.DB.PendingNotifications()
	n := 0
	for _, x := range ns {
		if x.Kind == kind {
			n++
		}
	}
	return n
}

func (r *rig) openAllotment(prog string) *model.Allotment {
	as, _ := r.srv.DB.LiveAllotments(clock.HourStart(r.now))
	for _, a := range as {
		if a.State == "open" && a.Programme == prog && a.SlotStart.Equal(clock.HourStart(r.now)) {
			return a
		}
	}
	return nil
}

func TestFullCycle(t *testing.T) {
	r := newRig(t)
	r.now = clock.At(monday, 8*60+30) // plan before the show: the hour under way is never re-planned
	r.srv.Replan()
	r.now = clock.At(monday, 9*60+10)
	a := r.openAllotment("MON-0900")
	if a == nil {
		t.Fatal("no open allotment planned for the current hour")
	}
	r.cycle()
	A := r.studios["A"]
	if A.got == nil || len(A.got.Allotments) == 0 || len(A.got.Audio) != 2 {
		t.Fatalf("studio A should hold a plan with its audio: %+v", A.got)
	}
	for _, sha := range A.got.Audio {
		if _, err := os.Stat(link.AudioPath(filepath.Join(A.dir, "audio"), sha)); err != nil {
			t.Fatalf("audio %s not on the player", sha)
		}
	}
	// Studio A plays the planned spot and acknowledges the show.
	start := r.now.Add(time.Minute)
	A.store.Append(model.LogRecord{Type: "event", At: r.now, Event: &model.Event{Kind: "show_ack", Programme: "MON-0900"}})
	A.store.Append(model.LogRecord{Type: "play", At: start, Play: &model.Play{Studio: "A", Programme: "MON-0900",
		Recording: "A1", Kind: model.KindSponsorship, Deal: "D1", Allotment: a.ID, Counted: true, OnAir: true,
		Source: "break", Started: start, PlayedMS: 30_000, DurationMS: 30_000, Completed: true}})
	r.now = r.now.Add(2 * time.Minute)
	r.cycle()
	if seq, _, _ := r.srv.DB.LastLog("studio-A"); seq != 2 {
		t.Fatalf("server should hold 2 records from A, has %d", seq)
	}
	if A.store.AckedSeq() != 2 {
		t.Fatalf("player should know both records were collected, acked %d", A.store.AckedSeq())
	}
	as, _ := r.srv.DB.LiveAllotments(clock.HourStart(r.now))
	for _, x := range as {
		if x.ID == a.ID && x.State != "played" {
			t.Fatalf("allotment should be played after collection, is %s", x.State)
		}
	}
	// Studio B is told about A's play through the relay.
	var rl link.Relay
	if b := r.studios["B"].store.Relay(); !bytes.Contains(b, []byte(a.ID)) {
		t.Fatalf("studio B's relay should include A's play of %s: %s", a.ID, b)
	} else if err := jsonUnmarshal(b, &rl); err != nil || len(rl.Acks) != 1 {
		t.Fatalf("relay should carry A's start-of-show acknowledgement: %v %+v", err, rl.Acks)
	}
	// Collecting again stores nothing twice.
	r.cycle()
	if seq, _, _ := r.srv.DB.LastLog("studio-A"); seq != 2 {
		t.Fatalf("repeat collection duplicated records: %d", seq)
	}
	if bad, _ := r.srv.DB.VerifyChain("studio-A"); bad != 0 {
		t.Fatalf("chain should verify, breaks at %d", bad)
	}
}

func TestSignaturesAndReplays(t *testing.T) {
	r := newRig(t)
	A := r.studios["A"]
	c := link.NewClient(A.id, A.http.URL, A.key, 0)
	if _, _, err := c.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Wrong key: refused.
	bad := link.NewClient(A.id, A.http.URL, []byte(strings.Repeat("x", 32)), time.Now().UnixMilli()+1e6)
	if _, _, err := bad.Status(context.Background()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a request signed with the wrong key must be refused, got %v", err)
	}
	// Replaying a captured request: refused by counter.
	cnt := c.Counter()
	tms := time.Now().UnixMilli()
	req, _ := http.NewRequest("GET", A.http.URL+"/v1/status", nil)
	req.Header.Set(link.HeaderPlayer, A.id)
	req.Header.Set(link.HeaderCounter, fmt.Sprint(cnt))
	req.Header.Set(link.HeaderTime, fmt.Sprint(tms))
	req.Header.Set(link.HeaderSig, link.Sign(A.key, "GET", "/v1/status", cnt, time.UnixMilli(tms), nil))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("a replayed counter must be refused, got %d", resp.StatusCode)
	}
}

func TestClockDriftDoesNotStopSync(t *testing.T) {
	r := newRig(t)
	A := r.studios["A"]
	A.now = r.now.Add(3*time.Minute + 10*time.Second) // studio PC's clock is fast
	r.cycle()
	ps, _ := r.srv.DB.Players()
	for _, p := range ps {
		if p.ID == A.id {
			if p.ClockOffsetMS < 189_000 || p.ClockOffsetMS > 191_000 || p.PlanVersion == "" {
				t.Fatalf("sync should work and measure +190 s, got %d ms, plan %q", p.ClockOffsetMS, p.PlanVersion)
			}
		}
	}
	if r.alerts("clock") != 1 {
		t.Fatal("expected one clock alert")
	}
	ns, _ := r.srv.DB.PendingNotifications()
	for _, n := range ns {
		if n.Kind == "clock" && !strings.Contains(n.Title, "3 min 10 s fast") {
			t.Fatalf("alert should give the actual difference: %q", n.Title)
		}
	}
	r.cycle()
	if r.alerts("clock") != 1 {
		t.Fatal("the clock alert should not repeat within the day")
	}
}

func TestPlanNotSentWithoutItsAudio(t *testing.T) {
	r := newRig(t)
	st, _ := r.srv.DB.Station()
	// Lose one audio file on the NUC: the plan must not reach the player.
	os.Remove(link.AudioPath(r.srv.AudioDir, st.Recording("CNB").SHA256))
	r.cycle()
	if r.studios["A"].got != nil {
		t.Fatal("player received a plan whose audio it doesn't have")
	}
	// And the player itself refuses such a plan.
	b, _ := r.srv.Bundle(&store.PlayerInfo{ID: "studio-B", Studio: "B"})
	c := link.NewClient("studio-B", r.studios["B"].http.URL, r.studios["B"].key, time.Now().UnixMilli()+1e7)
	if err := c.PutPlan(context.Background(), b); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("player must refuse a plan with missing audio, got %v", err)
	}
}

func TestTamperedLogIsRefused(t *testing.T) {
	r := newRig(t)
	A := r.studios["A"]
	rec, _ := A.store.Append(model.LogRecord{Type: "event", At: r.now, Event: &model.Event{Kind: "show_ack", Programme: "MON-0900"}})
	rec.Event.Programme = "SOMETHING-ELSE" // altered after sealing
	if _, err := r.srv.DB.AddLog(A.id, []model.LogRecord{rec}); err == nil {
		t.Fatal("an altered record must be refused")
	}
	if n, err := r.srv.DB.AddLog(A.id, []model.LogRecord{{Seq: 5, Player: A.id, Type: "event"}}); err == nil || n != 0 {
		t.Fatal("a gap in the sequence must be refused")
	}
}

func TestOfflineAlertOnce(t *testing.T) {
	r := newRig(t)
	r.studios["B"].http.Close()
	for i := 0; i < 5; i++ {
		r.cycle()
		r.now = r.now.Add(time.Minute)
	}
	if n := r.alerts("player_offline"); n != 1 {
		t.Fatalf("want exactly one offline alert for Studio B, got %d", n)
	}
	// A player not expected online raises nothing.
	ps, _ := r.srv.DB.Players()
	for _, p := range ps {
		if p.ID == "studio-B" {
			p.ExpectedOnline, p.Failures, p.OfflineAlerted = "", 0, false
			r.srv.DB.PutPlayer(p)
		}
	}
	r.srv.DB.Enqueue("x", "x", "x", "low") // marker
	before := r.alerts("player_offline")
	r.now = clock.At(monday, 22*60) // no programme on air in Studio B
	for i := 0; i < 4; i++ {
		r.cycle()
	}
	if r.alerts("player_offline") != before {
		t.Fatal("Studio B with no programme scheduled must not raise alerts")
	}
}

func TestPresenterPromoModeChange(t *testing.T) {
	r := newRig(t)
	A := r.studios["A"]
	A.store.Append(model.LogRecord{Type: "event", At: r.now, Event: &model.Event{Kind: "promo_mode", Programme: "MON-0900", Value: "manual"}})
	r.cycle()
	st, _ := r.srv.DB.Station()
	p := st.Programme("MON-0900")
	if p.PromoMode != model.Manual || p.PromoSetBy != "Studio A" {
		t.Fatalf("presenter's mode change should be stored: %+v", p)
	}
	// The next plan carries it, so it applies in either studio (R4a).
	r.cycle()
	if r.studios["B"].got == nil || r.studios["B"].got.Station.Programme("MON-0900").PromoMode != model.Manual {
		t.Fatal("Studio B's plan should carry the new mode")
	}
}

func TestBackupAndOffsiteCopy(t *testing.T) {
	r := newRig(t)
	if err := r.srv.Backup(r.now); err != nil {
		t.Fatal(err)
	}
	name := "rbm-" + r.now.In(clock.Sydney).Format("2006-01-02") + ".db"
	for _, p := range []string{
		filepath.Join(r.srv.Cfg.DataDir, "backups", name),
		filepath.Join(r.srv.Cfg.OffsiteBackupDir, "backups", name),
	} {
		if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
			t.Fatalf("backup missing: %s", p)
		}
	}
	n := 0
	filepath.WalkDir(filepath.Join(r.srv.Cfg.OffsiteBackupDir, "audio"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	if n != 2 {
		t.Fatalf("off-site copy should hold both audio files, has %d", n)
	}
	// The backup is a working database.
	db, err := store.OpenServer(filepath.Join(r.srv.Cfg.OffsiteBackupDir, "backups", name))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if st, err := db.Station(); err != nil || len(st.Deals) != 1 {
		t.Fatalf("restored backup should load: %v", err)
	}
}

// With a remote set, the off-site folder is uploaded with rclone after the backup.
func TestOffsiteUpload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as a stand-in for rclone")
	}
	r := newRig(t)
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "rclone")
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" > "+argsFile+"\n[ -z \"$FAIL\" ]\n"), 0o755)
	r.srv.Cfg.OffsiteRemote, r.srv.Cfg.RclonePath, r.srv.Cfg.RcloneConfig = "rbmbackup:", fake, "/x/rclone.conf"
	if err := r.srv.Backup(r.now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(argsFile)
	want := "copy " + r.srv.Cfg.OffsiteBackupDir + " rbmbackup: "
	if !strings.HasPrefix(string(b), want) || !strings.Contains(string(b), "--config /x/rclone.conf") {
		t.Fatalf("rclone called with %q", b)
	}
	t.Setenv("FAIL", "1")
	if err := r.srv.Backup(r.now); err == nil || !strings.Contains(err.Error(), "upload to rbmbackup: failed") {
		t.Fatalf("a failed upload must fail the backup, so it's alerted: %v", err)
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
