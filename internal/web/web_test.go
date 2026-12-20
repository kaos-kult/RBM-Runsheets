package web

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"html/template"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/desk"
	"rbm/internal/model"
	"rbm/internal/server"
	"rbm/internal/store"
)

type site struct {
	t   *testing.T
	srv *server.Server
	ts  *httptest.Server
	c   *http.Client
}

func newSite(t *testing.T) *site {
	t.Helper()
	dir := t.TempDir()
	db, err := store.OpenServer(filepath.Join(dir, "rbm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := model.Load("../../testdata/station-sample.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ImportStation(st, "test"); err != nil {
		t.Fatal(err)
	}
	s := server.New(server.Config{DataDir: dir}, db, log.New(io.Discard, "", 0))
	now := clock.At(clock.D(2026, time.December, 2), 10*60)
	s.Now = func() time.Time { return now }
	if err := s.Replan(); err != nil {
		t.Fatal(err)
	}
	app, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	if err := SetUser(db, "Sam", "admin", "correct horse", "test"); err != nil {
		t.Fatal(err)
	}
	if err := SetUser(db, "Max", "manager", "battery staple", "test"); err != nil {
		t.Fatal(err)
	}
	return &site{t: t, srv: s, ts: ts, c: &http.Client{Jar: jar}}
}

func (s *site) login(name, pw string) {
	resp, err := s.c.PostForm(s.ts.URL+"/login", url.Values{"name": {name}, "password": {pw}})
	if err != nil {
		s.t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Contains(resp.Request.URL.String(), "/login") {
		s.t.Fatalf("login as %s failed", name)
	}
}

func (s *site) get(path string) (int, string) {
	resp, err := s.c.Get(s.ts.URL + path)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (s *site) post(path string, v url.Values) (int, string) {
	resp, err := s.c.PostForm(s.ts.URL+path, v)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSignInRequired(t *testing.T) {
	s := newSite(t)
	code, body := s.get("/deals")
	if code != 200 || !strings.Contains(body, "Sign in") {
		t.Fatal("pages must redirect to sign-in")
	}
	resp, _ := s.c.PostForm(s.ts.URL+"/login", url.Values{"name": {"Sam"}, "password": {"wrong password"}})
	resp.Body.Close()
	if !strings.Contains(resp.Request.URL.String(), "e=1") {
		t.Fatal("a wrong password must be refused")
	}
}

func TestEveryPageRenders(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	for path, want := range map[string]string{
		"/":                           "Week of",
		"/deals":                      "Sponsor C01",
		"/deals/C01":                  "Counts toward the 5-minute limit",
		"/deals/new":                  "New deal",
		"/recordings":                 "Upload a recording",
		"/recordings?status=approved": "approved",
		"/programmes":                 "The Sunday View",
		"/programmes/SUN-0800":        "Played in every episode",
		"/plan":                       "Planned sponsorship",
		"/plan?week=2026-12-07":       "Planned sponsorship",
		"/log":                        "Log for ",
		"/compliance":                 "Counted sponsorship aired",
		"/reports":                    "Sponsor report",
		"/reports/week":               "Weekly report",
		"/settings":                   "Working target per clock hour",
		"/players":                    "Studio players",
		"/users":                      "Sam",
		"/help":                       "Your weekly check",
	} {
		code, body := s.get(path)
		// A template error part-way through still sends 200, so also require the page's end.
		if code != 200 || !strings.Contains(body, want) || strings.Contains(body, "page error") || !strings.Contains(body, "</html>") {
			t.Errorf("%s: status %d, want %q in page\n%.300s", path, code, want, body)
		}
	}
	// A plan hour with spots left.
	h := clock.At(clock.D(2026, time.December, 3), 8*60).Unix()
	if code, body := s.get("/plan/hour?t=" + strconv.FormatInt(h, 10)); code != 200 || !strings.Contains(body, "Spots left") || !strings.Contains(body, "</html>") || !strings.Contains(body, "make-up") && !strings.Contains(body, "still to play") {
		t.Errorf("plan hour: %d\n%.300s", code, body[max(0, len(body)-300):])
	}
}

func TestManagersCantManageUsers(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	if code, _ := s.get("/users"); code != 403 {
		t.Fatalf("a manager must not reach Users, got %d", code)
	}
	if code, _ := s.get("/deals"); code != 200 {
		t.Fatal("a manager can use Deals")
	}
}

func TestDealChangeIsRecordedAndReplanned(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	code, body := s.post("/deals/new", url.Values{"sponsor": {"Blue Mountains Bakery"}, "status": {"active"},
		"obligation": {"contracted"}, "quota": {"12"}, "quotaKind": {"week"}, "maxPerHour": {"1"}, "counts": {"on"}})
	if code != 200 || !strings.Contains(body, "Saved") {
		t.Fatalf("new deal not saved: %d %.200s", code, body)
	}
	st, _ := s.srv.DB.Station()
	var d *model.Deal
	for _, x := range st.Deals {
		if x.Sponsor == "Blue Mountains Bakery" {
			d = x
		}
	}
	if d == nil || d.Obligation != model.Contracted || d.Quota != 12 {
		t.Fatalf("deal stored wrongly: %+v", d)
	}
	hist, _ := s.srv.DB.History("deal", 5)
	if len(hist) == 0 || hist[0].By != "Max" {
		t.Fatalf("change should be recorded against Max: %+v", hist)
	}
	// Bad input is refused with a message, not stored.
	_, body = s.post("/deals/"+d.ID, url.Values{"sponsor": {"Blue Mountains Bakery"}, "status": {"active"}, "obligation": {"target"},
		"quota": {"12"}, "quotaKind": {"week"}, "maxPerHour": {"1"}, "hours": {"evenings"}})
	if !strings.Contains(body, "allowed hours") {
		t.Fatalf("bad hours should be explained: %.300s", body)
	}
}

func TestSettingsCannotPassTheLegalLimit(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	vals := url.Values{"targetCap": {"301"}, "recovery": {"48"}, "repeatGap": {"60"}, "lookahead": {"2"},
		"sliderMin": {"30"}, "sliderMax": {"600"}, "targetLufs": {"-16"}, "promoMin": {"1"}, "breakEvery": {"15"}}
	if _, body := s.post("/settings", vals); !strings.Contains(body, "legal limit") {
		t.Fatal("a target over 300 s must be refused")
	}
	vals.Set("targetCap", "260")
	if _, body := s.post("/settings", vals); !strings.Contains(body, "Saved") {
		t.Fatal("valid settings should save")
	}
	st, _ := s.srv.DB.Station()
	if st.Settings.TargetCapMS != 260_000 || st.Settings.TargetLUFS != -16 {
		t.Fatalf("settings not stored: %+v", st.Settings)
	}
}

func TestOtherSitesCantPost(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	req, _ := http.NewRequest("POST", s.ts.URL+"/settings", strings.NewReader("targetCap=10"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := s.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-site POST must be refused, got %d", resp.StatusCode)
	}
}

func TestUploadMeasuresAndStores(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "cnb-7-12-2026.wav")
	fw.Write(sineWAV(48000, 3.5))
	mw.WriteField("kind", "community")
	mw.WriteField("group", "CNB")
	mw.WriteField("from", "2026-12-07")
	mw.WriteField("to", "2026-12-13")
	mw.WriteField("approve", "on")
	mw.Close()
	resp, err := s.c.Post(s.ts.URL+"/recordings/upload", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "Uploaded") || !strings.Contains(string(page), "3.5 s") {
		t.Fatalf("upload should report its measured length: %.400s", page)
	}
	st, _ := s.srv.DB.Station()
	got := st.Resolve("CNB", clock.D(2026, time.December, 8))
	if got == nil || got.SHA256 == "" || got.Status != "approved" || got.DurationMS != 3500 {
		t.Fatalf("CNB for that week should resolve to the upload: %+v", got)
	}
	// It can be listened to.
	if code, _ := s.get("/audio/" + got.SHA256); code != 200 {
		t.Fatalf("listen: %d", code)
	}
}

func TestSponsorReportCSV(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	code, body := s.get("/reports/sponsor?deal=C01&from=2026-11-01&to=2026-11-30&format=csv")
	if code != 200 || !strings.HasPrefix(body, "Date,Time,Programme,Recording,Seconds,Played in full") {
		t.Fatalf("csv: %d %.100s", code, body)
	}
}

func sineWAV(rate int, seconds float64) []byte {
	n := int(float64(rate) * seconds)
	var data bytes.Buffer
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		binary.Write(&data, binary.LittleEndian, v)
		binary.Write(&data, binary.LittleEndian, v)
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(2), uint32(rate), uint32(rate * 4), uint16(4), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	return b.Bytes()
}

// Drafts that have audio can be confirmed from the normal list, not only
// when it's filtered to drafts (found on the first install).
func TestConfirmDraftsFromFullList(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	st, _ := s.srv.DB.Station()
	rec := *st.Recordings[0]
	rec.Status, rec.SHA256 = "draft", strings.Repeat("a", 64)
	if err := s.srv.DB.PutEntity("recording", rec.ID, &rec, "test"); err != nil {
		t.Fatal(err)
	}
	if code, body := s.get("/recordings"); code != 200 || !strings.Contains(body, "Confirm the ticked recordings") {
		t.Fatalf("the full list should offer to confirm its drafts (%d)", code)
	}
}

func TestPagesHaveFavicon(t *testing.T) {
	s := newSite(t)
	for _, path := range []string{"/login"} {
		if _, body := s.get(path); !strings.Contains(body, `rel="icon"`) {
			t.Fatalf("%s has no favicon", path)
		}
	}
	s.login("Sam", "correct horse")
	if _, body := s.get("/"); !strings.Contains(body, `rel="icon"`) {
		t.Fatal("the dashboard has no favicon")
	}
}

func TestEndAndBringBackProgramme(t *testing.T) {
	s := newSite(t)
	s.login("Sam", "correct horse")
	if _, body := s.post("/programmes/SUN-0800/end", url.Values{"to": {"https://evil.example"}}); !strings.Contains(body, "has ended") {
		t.Fatal("ending should say so (and redirect only to our own page)")
	}
	st, _ := s.srv.DB.Station()
	if p := st.Programme("SUN-0800"); p.ActiveTo.IsZero() {
		t.Fatal("the programme should have an end date")
	}
	_, body := s.get("/programmes")
	if !strings.Contains(body, "Ended programmes (1)") {
		t.Fatal("the ended programme should be folded away under Ended programmes")
	}
	s.post("/programmes/SUN-0800/end", url.Values{"back": {"1"}})
	st, _ = s.srv.DB.Station()
	if !st.Programme("SUN-0800").ActiveTo.IsZero() {
		t.Fatal("Bring back should clear the end date")
	}
}

// The deal page picks programmes from the grid instead of typed names.
func TestDealProgrammePickers(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	st, _ := s.srv.DB.Station()
	name := st.Programme("SUN-0800").Name
	vals := url.Values{"sponsor": {"Blue Mountains Bakery"}, "status": {"active"}, "obligation": {"target"},
		"quota": {"3"}, "quotaKind": {"week"}, "maxPerHour": {"1"},
		"allowed":  {name, "", strings.ToUpper(name), "Old Show That Was Renamed"}, // one tag each; repeats dropped
		"required": {name}}
	if _, body := s.post("/deals/new", vals); !strings.Contains(body, "Saved") {
		t.Fatalf("not saved: %.300s", body)
	}
	st, _ = s.srv.DB.Station()
	var d *model.Deal
	for _, x := range st.Deals {
		if x.Sponsor == "Blue Mountains Bakery" {
			d = x
		}
	}
	if d == nil || len(d.AllowedProgrammes) != 2 || d.AllowedProgrammes[0] != name || len(d.RequiredProgrammes) != 1 {
		t.Fatalf("lists stored wrongly: %+v", d)
	}
	_, body := s.get("/deals/" + d.ID)
	for _, want := range []string{
		`<option value="` + template.HTMLEscapeString(name) + `">`,    // choose from the grid
		`aria-label="Remove ` + template.HTMLEscapeString(name) + `"`, // remove a tag
		`class="tag unknown"`, // a name that no longer matches is flagged
		`/static/picker.js`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("deal page lacks %q", want)
		}
	}
	// The old ";" style still reads.
	vals.Del("required")
	vals.Set("allowed", name+"; Another")
	s.post("/deals/"+d.ID, vals)
	st, _ = s.srv.DB.Station()
	if got := st.Deal(d.ID); len(got.AllowedProgrammes) != 2 || len(got.RequiredProgrammes) != 0 {
		t.Fatalf("after re-save: %+v / %+v", got.AllowedProgrammes, got.RequiredProgrammes)
	}
}

// "Couldn't be planned" names the sponsor, links the deal and says what to do.
func TestShortfallsNameTheSponsorAndAdvise(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	s.post("/deals/new", url.Values{"sponsor": {"Katoomba Kites"}, "status": {"active"}, "obligation": {"contracted"},
		"quota": {"5"}, "quotaKind": {"week"}, "maxPerHour": {"1"}, "counts": {"on"}, "allowed": {"A Show That Was Renamed"}})
	st, _ := s.srv.DB.Station()
	var id string
	for _, d := range st.Deals {
		if d.Sponsor == "Katoomba Kites" {
			id = d.ID
		}
	}
	_, body := s.get("/")
	for _, want := range []string{
		`<a href="/deals/` + id + `">Katoomba Kites</a>`,
		`pill contracted`,
		`matches no current programme`,
		`Upload its recording`, // it has none yet

	} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard lacks %q", want)
		}
	}
}

// A presenter's report shows on This week with advice, until it's marked dealt with.
func TestStudioReportsOnDashboard(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	rec := model.LogRecord{Seq: 1, Player: "studio-B", Type: "event", At: s.srv.Now().Add(-time.Hour),
		Event: &model.Event{Kind: "wrong_programme", Value: "Night Owls",
			Note: "Screen showed: Off air, no programme. Presenter's show: Night Owls, their regular weekly slot."}}
	rec.Hash = rec.ComputeHash()
	if _, err := s.srv.DB.AddLog("studio-B", []model.LogRecord{rec}); err != nil {
		t.Fatal(err)
	}
	_, body := s.get("/")
	for _, want := range []string{"Reported from the studios", "Wrong programme on screen", "Studio B", "Presenter&#39;s show: Night Owls", "program guide"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard lacks %q", want)
		}
	}
	if _, body := s.post("/reports/done", url.Values{"player": {"studio-B"}, "seq": {"1"}, "note": {"Moved to Friday on the website"}}); !strings.Contains(body, "dealt with") {
		t.Fatal("marking dealt with should say so")
	}
	if _, body := s.get("/"); strings.Contains(body, "Reported from the studios") {
		t.Fatal("a report marked dealt with should leave the dashboard")
	}
}

// Emergency stops show on This week and in the weekly report, per programme.
func TestEarlyStopsShown(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	var recs []model.LogRecord
	prev := ""
	for i := 1; i <= 3; i++ {
		rec := model.LogRecord{Seq: int64(i), Player: "studio-A", Type: "event", At: s.srv.Now().Add(-time.Duration(i) * time.Minute), PrevHash: prev,
			Event: &model.Event{Kind: "break_stopped", Programme: "Breakfast", Value: "after the current item",
				Note: "Stopped early (after the current item) with 90 s left; not played: Pies"}}
		rec.Hash = rec.ComputeHash()
		prev = rec.Hash
		recs = append(recs, rec)
	}
	if _, err := s.srv.DB.AddLog("studio-A", recs); err != nil {
		t.Fatal(err)
	}
	_, body := s.get("/")
	for _, want := range []string{"Breaks stopped early", "Emergency stop", "<b>3</b>", "not played: Pies"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard lacks %q", want)
		}
	}
	if _, body := s.get("/reports/week"); !strings.Contains(body, "Breaks stopped early") || !strings.Contains(body, "not played: Pies") {
		t.Fatal("the weekly report should list breaks stopped early")
	}
}

// A play cut in its last second and noted "Counted as played" counts in reports.
func TestCountedAsPlayedNote(t *testing.T) {
	s := newSite(t)
	at := s.srv.Now().Add(-time.Hour)
	rec := model.LogRecord{Seq: 1, Player: "studio-A", Type: "play", At: at,
		Play: &model.Play{Studio: "A", Recording: "X", Started: at, OnAir: true, Counted: true, PlayedMS: 38_972, DurationMS: 39_993}}
	rec.Hash = rec.ComputeHash()
	if _, err := s.srv.DB.AddLog("studio-A", []model.LogRecord{rec}); err != nil {
		t.Fatal(err)
	}
	ps, _ := s.srv.DB.Plays(at.Add(-time.Minute), at.Add(time.Minute))
	if len(ps) != 1 || ps[0].Completed {
		t.Fatalf("without a note the play is cut short: %+v", ps)
	}
	if err := s.srv.DB.AddNote("studio-A", 1, "Counted as played: went to air", "engineer"); err != nil {
		t.Fatal(err)
	}
	ps, _ = s.srv.DB.Plays(at.Add(-time.Minute), at.Add(time.Minute))
	if len(ps) != 1 || !ps[0].Completed || ps[0].PlayedMS != 38_972 {
		t.Fatalf("the note should count it as played, keeping the seconds that aired: %+v", ps)
	}
	if bad, err := s.srv.DB.VerifyChain("studio-A"); err != nil || bad != 0 {
		t.Fatalf("the log itself must be unchanged: %d %v", bad, err)
	}
}

// A sponsor read that went out with the desk's PC channel off shows on This
// week and in the weekly report; one with the desk up doesn't.
func TestDeskDownShown(t *testing.T) {
	s := newSite(t)
	s.login("Max", "battery staple")
	s.srv.Cfg.Desk = desk.Config{URL: "http://bridge.invalid", Player: "studio-A"}.Defaults()
	now := s.srv.Now()
	s.srv.DB.SetMeta("desk_since", now.Add(-time.Hour).UTC().Format(time.RFC3339))
	var recs []model.LogRecord
	prev := ""
	for i, title := range []string{"Pies muted", "Pies fine"} {
		at := now.Add(-time.Duration(30-i*10) * time.Minute)
		rec := model.LogRecord{Seq: int64(i + 1), Player: "studio-A", Type: "play", At: at.Add(30 * time.Second), PrevHash: prev,
			Play: &model.Play{Studio: "A", Recording: title, Started: at, OnAir: true, Counted: true, PlayedMS: 30_000, DurationMS: 30_000, Completed: true}}
		rec.Hash = rec.ComputeHash()
		prev = rec.Hash
		recs = append(recs, rec)
		for k := 0; k <= 30; k += 2 {
			b, _ := json.Marshal(desk.Sample{At: at.Add(time.Duration(k) * time.Second), OK: true, On: i == 1, OnAir: true, Raw: 50})
			s.srv.DB.AddDeskSample(at.Add(time.Duration(k)*time.Second), b)
		}
	}
	if _, err := s.srv.DB.AddLog("studio-A", recs); err != nil {
		t.Fatal(err)
	}
	if err := s.srv.CheckDesk(now); err != nil {
		t.Fatal(err)
	}
	_, body := s.get("/")
	if !strings.Contains(body, "Played with the desk down") || !strings.Contains(body, "Pies muted") || !strings.Contains(body, "PC channel off") {
		t.Fatal("the dashboard should list the muted play")
	}
	if strings.Contains(body, "Pies fine") || !strings.Contains(body, "2 sponsor plays checked") {
		t.Fatal("only the muted play is a problem, and both were checked")
	}
	if _, body := s.get("/reports/week"); !strings.Contains(body, "Pies muted") {
		t.Fatal("the weekly report should list it too")
	}
}
