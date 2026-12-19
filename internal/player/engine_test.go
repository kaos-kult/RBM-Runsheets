package player

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/store"
)

func wav(seconds float64, freq float64) []byte {
	n := int(Rate * seconds)
	var data bytes.Buffer
	for i := 0; i < n; i++ {
		v := int16(6000 * math.Sin(2*math.Pi*freq*float64(i)/Rate))
		binary.Write(&data, binary.LittleEndian, v)
		binary.Write(&data, binary.LittleEndian, v)
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(2), uint32(Rate), uint32(Rate * 4), uint16(4), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	return b.Bytes()
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

type rig struct {
	t     *testing.T
	eng   *Engine
	store *store.Player
	clk   *testClock
	out   *FakeOutput
	dir   string
	st    *model.Station
	open  []*model.Allotment
}

// Monday 30 Nov 2026: "Late Show" 21:00-23:00 (Studio A) follows "Early Show"
// 19:00-21:00, which carries an Acknowledgement that carries forward.
var monday = clock.D(2026, time.November, 30)

func newRig(t *testing.T, speed float64) *rig {
	t.Helper()
	dir := t.TempDir()
	ps, err := store.OpenPlayer(filepath.Join(dir, "player.db"), "studio-A")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ps.Close() })
	audioDir := filepath.Join(dir, "audio")
	r := &rig{t: t, store: ps, dir: dir, clk: &testClock{t: clock.At(monday, 21*60+10)}, out: &FakeOutput{Speed: speed}}
	st := &model.Station{
		Programmes: []*model.Programme{
			{ID: "EARLY", Name: "Early Show", Weekday: "Monday", Start: "19:00", End: "21:00", Sponsorship: true},
			{ID: "LATE", Name: "Late Show", Weekday: "Monday", Start: "21:00", End: "23:00", Sponsorship: true},
			{ID: "NEXT", Name: "Tomorrow Show", Weekday: "Tuesday", Start: "07:00", End: "09:00", Sponsorship: true},
		},
		Deals: []*model.Deal{
			{ID: "D1", Sponsor: "Pies", Quota: 7, Status: "active", Counts: true},
			{ID: "D2", Sponsor: "Coffee", Quota: 7, Status: "active", Counts: true},
		},
		DueRules: []*model.DueRule{
			{ID: "R1", Item: "CW", Programmes: []string{"LATE"}, Strength: model.ShowStart},
			{ID: "R2", Item: "ACK", Programmes: []string{"EARLY"}, Strength: model.Opener, CarryForward: true},
		},
	}
	add := func(id, group string, kind model.Kind, prog string, secs float64, counts bool) {
		data := wav(secs, 300+float64(len(st.Recordings))*50)
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		os.MkdirAll(filepath.Dir(link.AudioPath(audioDir, sha)), 0o755)
		os.WriteFile(link.AudioPath(audioDir, sha), data, 0o644)
		st.Recordings = append(st.Recordings, &model.Recording{ID: id, Group: group, Kind: kind, Programme: prog, Title: id,
			SHA256: sha, DurationMS: int(secs * 1000), Status: "approved", Counts: counts})
	}
	add("PIES", "D1", model.KindSponsorship, "", 2, true)
	add("COFFEE", "D2", model.KindSponsorship, "", 2.5, true)
	add("CW", "", model.KindSafety, "", 1, false)
	add("FIREBAN", "", model.KindSafety, "", 1.5, false)
	add("ACK", "ACK", model.KindStationID, "", 1.2, false)
	add("LATE-ID", "", model.KindProgrammeID, "LATE", 0.8, false)
	add("PROMO-NEXT", "", model.KindProgrammePromo, "NEXT", 3, false)
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	r.st = st
	h := clock.HourStart(r.clk.now())
	r.open = []*model.Allotment{
		{ID: "a-pies", Deal: "D1", Programme: "LATE", SlotStart: h, WaitingSince: h, State: "open"},
		{ID: "a-coffee", Deal: "D2", Programme: "LATE", SlotStart: h, WaitingSince: h, State: "open"},
	}
	eng, err := New(Config{ID: "studio-A", Studio: "A", Version: "test", Store: ps, AudioDir: audioDir, Out: r.out,
		Now: r.clk.now, Log: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	r.eng = eng
	r.bundle("on_air")
	return r
}

func (r *rig) bundle(mode string) {
	r.eng.OnBundle(&link.Bundle{Version: mode, Player: link.PlayerConfig{ID: "studio-A", Studio: "A", Mode: mode},
		Station: r.st, Allotments: r.open})
}

func (r *rig) waitIdle() {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for r.eng.BreakPlaying() {
		if time.Now().After(deadline) {
			r.t.Fatal("break never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (r *rig) plays() []model.Play {
	recs, _ := r.store.LogAfter(0, 1000)
	var out []model.Play
	for _, x := range recs {
		if x.Play != nil {
			out = append(out, *x.Play)
		}
	}
	return out
}

func TestBreakPlaysLogsAndCrossesOff(t *testing.T) {
	r := newRig(t, 0)
	s := r.eng.State()
	if !s.OnAir || s.Programme != "Late Show" || s.LeftCount != 2 {
		t.Fatalf("screen should show the Late Show with 2 left: %+v", s)
	}
	if s.Card == nil || len(s.Card.ShowStart) != 1 || len(s.Card.Openers) != 1 {
		t.Fatalf("start-of-show card should offer the content warning and the carried-forward Acknowledgement: %+v", s.Card)
	}
	if err := r.eng.StartBreak(0); err != nil {
		t.Fatal(err)
	}
	r.waitIdle()
	got := map[string]model.Play{}
	for _, p := range r.plays() {
		got[p.Recording] = p
	}
	for _, id := range []string{"CW", "ACK", "LATE-ID", "PIES", "COFFEE"} {
		p, ok := got[id]
		if !ok || !p.Completed || !p.OnAir || p.Source != "break" {
			t.Fatalf("%s should have played in full on air: %+v", id, p)
		}
	}
	if got["PIES"].Allotment != "a-pies" || !got["PIES"].Counted {
		t.Fatalf("the sponsor play must record its planned spot and count: %+v", got["PIES"])
	}
	// The plan bundle hasn't changed, but the spots left are crossed off at once.
	if s := r.eng.State(); s.LeftCount != 0 || s.CountedMS != 4500 {
		t.Fatalf("after the break nothing should be left and 4.5 s counted: left %d, counted %d", s.LeftCount, s.CountedMS)
	}
	if res, _ := r.eng.Preview(0); len(res.Items) > 0 {
		for _, it := range res.Items {
			if it.Allotment != "" {
				t.Fatalf("a spot already played was offered again: %+v", it)
			}
		}
	}
	// Every log record verifies in its chain.
	recs, _ := r.store.LogAfter(0, 1000)
	prev := ""
	for _, x := range recs {
		if x.PrevHash != prev || !x.Verify() {
			t.Fatalf("log chain broken at %d", x.Seq)
		}
		prev = x.Hash
	}
}

func TestTestModeCountsNothing(t *testing.T) {
	r := newRig(t, 0)
	r.bundle("test")
	if !r.eng.State().TestMode {
		t.Fatal("screen must show test mode")
	}
	r.eng.StartBreak(0)
	r.waitIdle()
	for _, p := range r.plays() {
		if p.OnAir {
			t.Fatalf("test mode play logged as on air: %+v", p)
		}
	}
	if s := r.eng.State(); s.LeftCount != 2 || s.CountedMS != 0 {
		t.Fatalf("test plays must not fill planned spots or use the limit: %+v", s)
	}
}

func TestSafetyButtonDuringBreakAndStop(t *testing.T) {
	r := newRig(t, 1) // real time
	if err := r.eng.StartBreak(0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := r.eng.Instant("LATE-ID"); err == nil {
		t.Fatal("an ID button must not play during a break")
	}
	if err := r.eng.Instant("FIREBAN"); err != nil {
		t.Fatalf("a safety button must work during a break: %v", err)
	}
	s := r.eng.State()
	if s.Playing == nil || len(s.Playing.Items) < 2 || s.Playing.Items[s.Playing.Index+1].ID != "FIREBAN" {
		t.Fatalf("the fire ban should play straight after the current item: %+v", s.Playing)
	}
	time.Sleep(200 * time.Millisecond)
	r.eng.Stop(true)
	r.waitIdle()
	ps := r.plays()
	last := ps[len(ps)-1]
	if last.Completed || last.PlayedMS <= 0 || last.PlayedMS >= last.DurationMS {
		t.Fatalf("the item cut by Stop should be logged part-played: %+v", last)
	}
	for _, p := range ps {
		if p.Recording == "COFFEE" || p.Recording == "PIES" {
			t.Fatalf("nothing after Stop may play: %+v", p)
		}
	}
	if s := r.eng.State(); s.LeftCount != 2 {
		t.Fatalf("sponsors not played stay left to play: %d", s.LeftCount)
	}
}

func TestOtherStudioCountsTowardTheHour(t *testing.T) {
	r := newRig(t, 0)
	r.st.Settings.TargetCapMS = 4000
	h := clock.HourStart(r.clk.now())
	r.eng.OnPeer(&link.PeerSummary{From: "B", Made: r.clk.now(), Plays: []model.Play{
		{Studio: "B", Programme: "LATE", Recording: "X", Counted: true, OnAir: true, Started: h.Add(time.Minute), PlayedMS: 2500, DurationMS: 2500, Completed: true},
	}})
	if s := r.eng.State(); s.CountedMS != 2500 {
		t.Fatalf("studio B's 2.5 s should count this hour: %d", s.CountedMS)
	}
	res, _ := r.eng.Preview(0)
	if res.CountedMS > 1500 {
		t.Fatalf("only 1.5 s is left under a 4 s target; the break added %d ms", res.CountedMS)
	}
}

func TestBundleWaitsForTheBreakToEnd(t *testing.T) {
	r := newRig(t, 1)
	r.eng.StartBreak(0)
	time.Sleep(100 * time.Millisecond)
	r.eng.OnBundle(&link.Bundle{Version: "new", Player: link.PlayerConfig{Mode: "on_air"}, Station: r.st})
	r.eng.mu.Lock()
	applied := r.eng.bundle.Version == "new"
	r.eng.mu.Unlock()
	if applied {
		t.Fatal("a new plan must not apply in the middle of a break")
	}
	r.eng.Stop(true)
	r.waitIdle()
	r.eng.mu.Lock()
	applied = r.eng.bundle.Version == "new"
	r.eng.mu.Unlock()
	if !applied {
		t.Fatal("the new plan should apply when the break ends")
	}
}

func TestShowStartCardAndModeSwitch(t *testing.T) {
	r := newRig(t, 0)
	if err := r.eng.Acknowledge(true, false); err != nil {
		t.Fatal(err)
	}
	r.waitIdle()
	s := r.eng.State()
	if s.Card != nil || len(s.ShowStart) != 0 {
		t.Fatalf("after Play now the card closes and the content warning is done: %+v", s)
	}
	if err := r.eng.SetPromoMode(model.Manual); err != nil {
		t.Fatal(err)
	}
	if s := r.eng.State(); s.PromoMode != "manual" {
		t.Fatalf("mode switch not applied: %s", s.PromoMode)
	}
	// Manual: no IDs, and promos only up to the hour's minimum (one).
	res, _ := r.eng.Preview(600_000)
	promos := 0
	for _, it := range res.Items {
		if it.Recording.Kind == model.KindProgrammeID {
			t.Fatalf("manual mode must not add IDs: %s", it.Recording.ID)
		}
		if it.Recording.Kind == model.KindProgrammePromo {
			promos++
		}
	}
	if promos > 1 {
		t.Fatalf("manual mode should only add the hour's required promo, got %d", promos)
	}
	recs, _ := r.store.LogAfter(0, 100)
	var ack, mode bool
	for _, x := range recs {
		if x.Event != nil {
			ack = ack || x.Event.Kind == "show_ack"
			mode = mode || (x.Event.Kind == "promo_mode" && x.Event.Value == "manual")
		}
	}
	if !ack || !mode {
		t.Fatal("acknowledgement and mode change must be logged for the server")
	}
}

func TestCrashMidItemIsLoggedSafely(t *testing.T) {
	r := newRig(t, 0)
	// Simulate a crash: an item started but its end was never written.
	start := r.clk.now()
	p := model.Play{Studio: "A", Programme: "LATE", Recording: "PIES", Deal: "D1", Allotment: "a-pies", Counted: true, OnAir: true,
		Source: "break", Started: start, DurationMS: 2000}
	note, _ := jsonMarshal(p)
	r.store.Append(model.LogRecord{Type: "event", At: start, Event: &model.Event{Kind: "play_start", Value: "PIES", Note: note}})
	eng2, err := New(Config{ID: "studio-A", Studio: "A", Version: "test", Store: r.store, AudioDir: filepath.Join(r.dir, "audio"),
		Out: r.out, Now: r.clk.now, Log: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	_ = eng2
	var found *model.Play
	for _, x := range r.plays() {
		if x.Recording == "PIES" {
			x := x
			found = &x
		}
	}
	if found == nil || found.Completed || found.PlayedMS != 2000 {
		t.Fatalf("the interrupted item should be logged as not completed, counted in full: %+v", found)
	}
	recs, _ := r.store.LogAfter(0, 100)
	if last := recs[len(recs)-1]; last.Event == nil || last.Event.Kind != "restart" {
		t.Fatal("a restart should be logged")
	}
}

func TestNoProgrammeAndNoSound(t *testing.T) {
	r := newRig(t, 0)
	r.clk.set(clock.At(monday, 23*60+30))
	s := r.eng.State()
	if s.OnAir || len(s.Safety) != 2 {
		t.Fatalf("with no programme the screen says so and keeps the safety buttons: %+v", s)
	}
	r.clk.set(clock.At(monday, 21*60+10))
	r.out.Broken = true
	if err := r.eng.StartBreak(0); err == nil || !strings.Contains(err.Error(), "No sound output") {
		t.Fatalf("a break with no sound output must say so: %v", err)
	}
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestButtonLabelsStayDistinct(t *testing.T) {
	for in, want := range map[string]string{
		"Total Fire Ban Today Female":                        "Fire ban F",
		"Total Fire Ban Today Male":                          "Fire ban M",
		"Program Content Warning Female (original version)":  "Content warning F",
		"RBM Program Content Warning (Language or Material)": "Content warning (language)",
		"RBM Song Language Warning":                          "Song language warning",
	} {
		if got := buttonLabel(&model.Recording{Title: in}); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestVolumeCheck(t *testing.T) {
	r := newRig(t, 0)
	r.eng.CheckDevice(DeviceStatus{Name: "Desk channel (USB Audio)", Volume: 1})
	if r.eng.AudioOutput() != "Desk channel (USB Audio)" || r.eng.State().VolumeWarn != "" {
		t.Fatal("a correct device should report its name and no warning")
	}
	r.eng.CheckDevice(DeviceStatus{Name: "Desk channel (USB Audio)", Volume: 0.6})
	r.eng.CheckDevice(DeviceStatus{Name: "Desk channel (USB Audio)", Volume: 0.6})
	if w := r.eng.State().VolumeWarn; w != "Windows volume is at 60%" {
		t.Fatalf("screen should warn: %q", w)
	}
	n := 0
	recs, _ := r.store.LogAfter(0, 100)
	for _, x := range recs {
		if x.Event != nil && x.Event.Kind == "volume" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the change should be logged once for the NUC's alert, got %d", n)
	}
	r.eng.CheckDevice(DeviceStatus{Name: "Desk channel (USB Audio)", Volume: 1})
	if r.eng.State().VolumeWarn != "" {
		t.Fatal("the warning should clear when put right")
	}
}

// Report a problem: "Something else" needs words, and "Wrong programme shown"
// records what the screen showed and the presenter's own show.
func TestProblemReports(t *testing.T) {
	r := newRig(t, 0)
	srv := httptest.NewServer(r.eng.Handler())
	defer srv.Close()
	send := func(body string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/problem", strings.NewReader(body))
		req.Header.Set("X-RBM-Studio", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if send(`{"kind":"Something else","note":"  "}`) == 200 {
		t.Fatal("Something else without a message must be refused")
	}
	if send(`{"kind":"Wrong programme shown"}`) == 200 {
		t.Fatal("a wrong-programme report must say which show")
	}
	if send(`{"kind":"Something else","note":"Mic 2 crackles"}`) != 200 ||
		send(`{"kind":"Wrong programme shown","show":"Tomorrow Show","regular":true}`) != 200 {
		t.Fatal("valid reports should be accepted")
	}
	r.clk.set(clock.At(monday, 23*60+30)) // off air
	send(`{"kind":"Wrong programme shown","show":"Night Owls","regular":false}`)
	recs, _ := r.store.LogAfter(0, 1000)
	var notes []string
	for _, x := range recs {
		if x.Event != nil && (x.Event.Kind == "fault" || x.Event.Kind == "wrong_programme") {
			notes = append(notes, x.Event.Kind+": "+x.Event.Value+" | "+x.Event.Note)
		}
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{
		"fault: Something else | Mic 2 crackles",
		"Screen showed: Late Show (Monday 21:00–23:00). Presenter's show: Tomorrow Show, their regular weekly slot.",
		"Screen showed: Off air, no programme. Presenter's show: Night Owls, just this once.",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("log lacks %q:\n%s", want, all)
		}
	}
	// The presenter picks their show from the current programmes.
	resp, _ := http.Get(srv.URL + "/programmes")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "Tomorrow Show") {
		t.Fatalf("programme names: %s", b)
	}
}

// Emergency stop: the first press lets the item on air finish, everything
// after it stays left to play, and the stop is logged for management.
func TestEmergencyStopFinishesTheItemAndIsLogged(t *testing.T) {
	r := newRig(t, 1) // real time
	if err := r.eng.StartBreak(0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	r.eng.Stop(false)
	if s := r.eng.State(); s.Playing == nil || !s.Playing.Stopping {
		t.Fatalf("the screen should show the break stopping after this item: %+v", s.Playing)
	}
	r.waitIdle()
	ps := r.plays()
	if len(ps) != 1 || !ps[0].Completed {
		t.Fatalf("only the item on air should play, in full: %+v", ps)
	}
	recs, _ := r.store.LogAfter(0, 1000)
	var stopped *model.Event
	for _, x := range recs {
		if x.Event != nil && x.Event.Kind == "break_stopped" {
			stopped = x.Event
		}
	}
	if stopped == nil || stopped.Value != "after the current item" {
		t.Fatalf("the stop should be logged: %+v", stopped)
	}
}
