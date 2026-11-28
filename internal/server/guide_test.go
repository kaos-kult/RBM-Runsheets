package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The website's guide for the week of Monday 30 Nov: the rig's Monday 9 am
// show, under its website name, and a new evening show.
const weekFeed = `{"guide":[
 {"programId":"97","name":"Monday Morning Music","startDateTime":"2026-11-30 09:00:00","endDateTime":"2026-11-30 11:00:00"},
 {"programId":"101","name":"Void Signal","startDateTime":"2026-11-30 19:00:00","endDateTime":"2026-11-30 21:00:00"},
 {"programId":"69","name":"The Sunday View","startDateTime":"2026-12-06 08:00:00","endDateTime":"2026-12-06 10:00:00"}]}`

func TestGuideSync(t *testing.T) {
	r := newRig(t)
	feed := weekFeed
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(feed)) }))
	defer site.Close()
	r.srv.Cfg.GuideURL = site.URL
	ctx := context.Background()

	// First read: held for a person, nothing changed yet.
	if _, err := r.srv.SyncGuide(ctx, false); err != nil {
		t.Fatal(err)
	}
	g := r.srv.GuideState()
	if g.Held == nil || !strings.Contains(g.HeldWhy, "first time") {
		t.Fatalf("the first sync should wait for a person: %+v", g)
	}
	st, _ := r.srv.DB.Station()
	if st.Programme("MON-0900").GuideID != "" || len(st.Programmes) != 1 {
		t.Fatal("nothing may change before the first sync is applied")
	}

	// Applied: the 9 am show is linked and renamed, keeping its ID and
	// settings; the new shows arrive without sponsorship.
	if _, err := r.srv.ApplyHeldGuide(); err != nil {
		t.Fatal(err)
	}
	st, _ = r.srv.DB.Station()
	if p := st.Programme("MON-0900"); p == nil || p.GuideID != "97" || p.Name != "Monday Morning Music" || !p.Sponsorship {
		t.Fatalf("Morning Show should be linked and renamed, sponsorship kept: %+v", p)
	}
	if p := st.Programme("MON-1900"); p == nil || p.Sponsorship || p.Studio != "A" {
		t.Fatalf("Void Signal should be new, without sponsorship: %+v", p)
	}
	if r.srv.GuideState().Held != nil {
		t.Fatal("nothing should be waiting after Apply")
	}

	// A small change later is applied by itself.
	feed = strings.Replace(weekFeed, `"2026-11-30 19:00:00","endDateTime":"2026-11-30 21:00:00"`,
		`"2026-11-30 19:30:00","endDateTime":"2026-11-30 21:30:00"`, 1)
	if _, err := r.srv.SyncGuide(ctx, false); err != nil {
		t.Fatal(err)
	}
	st, _ = r.srv.DB.Station()
	if p := st.Programme("MON-1900"); p.Start != "19:30" || r.srv.GuideState().Held != nil {
		t.Fatalf("small changes should apply by themselves: %+v", p)
	}

	// The website breaks: the grid stays as it was.
	feed = `<html><body>Account Suspended</body></html>`
	if _, err := r.srv.SyncGuide(ctx, false); err == nil {
		t.Fatal("a broken feed should be an error")
	}
	st, _ = r.srv.DB.Station()
	if len(st.Programmes) != 3 || r.srv.GuideState().Error == "" {
		t.Fatal("a broken feed must leave the grid alone and show the problem")
	}

	// Most of the grid vanishing at once is held, not applied.
	feed = `{"guide":[{"programId":"69","name":"The Sunday View","startDateTime":"2026-12-06 08:00:00","endDateTime":"2026-12-06 10:00:00"}]}`
	if _, err := r.srv.SyncGuide(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := r.srv.GuideState(); g.Held == nil || !strings.Contains(g.HeldWhy, "website fault") {
		t.Fatalf("two of three shows vanishing should be held: %+v", g.HeldWhy)
	}
	st, _ = r.srv.DB.Station()
	if len(st.Changes) != 0 {
		t.Fatal("held changes must not cancel anything yet")
	}
}
