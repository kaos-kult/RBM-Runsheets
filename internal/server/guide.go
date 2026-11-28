package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"rbm/internal/clock"
	"rbm/internal/guide"
	"rbm/internal/store"
)

// Meta keys for the website guide sync (design 4.7).
const (
	metaGuideChecked = "guide_checked"      // RFC 3339, last attempt
	metaGuideOK      = "guide_ok"           // RFC 3339, last good read
	metaGuideError   = "guide_error"        // last problem, "" when fine
	metaGuideLast    = "guide_last_summary" // what the last applied sync changed
	metaGuideHeld    = "guide_held"         // the feed waiting for a person, raw JSON
	metaGuideWhy     = "guide_held_why"
)

// GuideStatus is what the Programmes page shows about the sync.
type GuideStatus struct {
	URL, Error, LastSummary, HeldWhy string
	Checked, OK                      time.Time
	Held                             *guide.Result
}

// GuideIfDue syncs the programme grid from the website when it's time.
func (s *Server) GuideIfDue(ctx context.Context) {
	if s.Cfg.GuideURL == "" || s.Now().Sub(s.lastGuide) < time.Duration(s.Cfg.GuideEveryMin)*time.Minute {
		return
	}
	s.lastGuide = s.Now()
	if _, err := s.SyncGuide(ctx, false); err != nil {
		s.Log.Printf("guide: %v", err)
	}
}

func (s *Server) fetchGuide(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Cfg.GuideURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "rbm-scheduler guide sync")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("website answered %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 5<<20))
}

// SyncGuide reads the website's program guide and brings the grid in line.
// Big or suspicious changes are held for a person unless apply is true (the
// Apply button). It returns what the feed would change.
func (s *Server) SyncGuide(ctx context.Context, apply bool) (guide.Result, error) {
	now := s.Now()
	s.DB.SetMeta(metaGuideChecked, now.Format(time.RFC3339))
	var res guide.Result
	data, err := s.fetchGuide(ctx)
	if err == nil {
		res, err = s.useGuide(data, apply, now)
	}
	if err != nil {
		s.DB.SetMeta(metaGuideError, err.Error())
		// Keep the last good grid; tell someone if it stays broken.
		if ok, _ := s.DB.Meta(metaGuideOK); ok == "" || olderThan(ok, now, 6*time.Hour) {
			s.alertOncePerDay("guide-failed", "guide", "Programme guide not updating",
				"The website's program guide couldn't be read ("+err.Error()+"). The programme grid stays as it was.", "default")
		}
		return guide.Result{}, err
	}
	s.DB.SetMeta(metaGuideError, "")
	s.DB.SetMeta(metaGuideOK, now.Format(time.RFC3339))
	return res, nil
}

// ApplyHeldGuide applies the feed that was held for a person.
func (s *Server) ApplyHeldGuide() (guide.Result, error) {
	data, _ := s.DB.Meta(metaGuideHeld)
	if data == "" {
		return guide.Result{}, errors.New("no programme guide changes are waiting")
	}
	return s.useGuide([]byte(data), true, s.Now())
}

// IgnoreHeldGuide drops the held changes; the next hourly check looks again.
func (s *Server) IgnoreHeldGuide() {
	s.DB.SetMeta(metaGuideHeld, "")
	s.DB.SetMeta(metaGuideWhy, "")
}

func (s *Server) useGuide(data []byte, apply bool, now time.Time) (guide.Result, error) {
	slots, err := guide.Parse(data)
	if err != nil {
		return guide.Result{}, err
	}
	if len(slots) == 0 {
		return guide.Result{}, errors.New("the website's program guide is empty")
	}
	st, err := s.DB.Station()
	if err != nil {
		return guide.Result{}, err
	}
	res := guide.Plan(st, slots, clock.BroadcastDay(now))
	why := ""
	switch {
	case res.Suspicious():
		why = "More than half the programmes are missing from the website at once, which looks like a website fault."
	case res.FirstSync:
		why = "This is the first time the grid is taken from the website. Check the matches before they're used."
	case res.Big():
		why = "More than a quarter of the grid would change at once."
	}
	if why != "" && !apply {
		if held, _ := s.DB.Meta(metaGuideHeld); held != string(data) {
			s.DB.SetMeta(metaGuideHeld, string(data))
			s.DB.SetMeta(metaGuideWhy, why)
		}
		s.alertOncePerDay("guide-held", "guide", "Programme guide changes waiting",
			why+" See Programmes on the management pages.\n"+res.Summary(), "default")
		return res, nil
	}
	if len(res.Programmes)+len(res.Cancel)+len(res.Uncancel) == 0 {
		s.IgnoreHeldGuide()
		return res, nil
	}
	for _, p := range res.Programmes {
		if err := s.DB.PutEntity(store.KindProgramme, p.ID, p, "website"); err != nil {
			return res, err
		}
	}
	for _, c := range res.Cancel {
		if err := s.DB.PutEntity(store.KindChange, c.Date.String()+"|"+c.Programme, c, "website"); err != nil {
			return res, err
		}
	}
	for _, c := range res.Uncancel {
		if err := s.DB.DeleteEntity(store.KindChange, c.Date.String()+"|"+c.Programme, "website"); err != nil {
			return res, err
		}
	}
	s.IgnoreHeldGuide()
	if len(res.Changes) > 0 {
		sum := now.In(clock.Sydney).Format("Mon 2 Jan 15:04") + "\n" + res.Summary()
		s.DB.SetMeta(metaGuideLast, sum)
		s.alert("guide", "Programme grid updated from the website", res.Summary(), "low")
	}
	if err := s.Replan(); err != nil {
		return res, err
	}
	return res, nil
}

// GuideState reports the sync for the Programmes page.
func (s *Server) GuideState() GuideStatus {
	g := GuideStatus{URL: s.Cfg.GuideURL}
	g.Error, _ = s.DB.Meta(metaGuideError)
	g.LastSummary, _ = s.DB.Meta(metaGuideLast)
	g.HeldWhy, _ = s.DB.Meta(metaGuideWhy)
	if v, _ := s.DB.Meta(metaGuideChecked); v != "" {
		g.Checked, _ = time.Parse(time.RFC3339, v)
	}
	if v, _ := s.DB.Meta(metaGuideOK); v != "" {
		g.OK, _ = time.Parse(time.RFC3339, v)
	}
	if held, _ := s.DB.Meta(metaGuideHeld); held != "" {
		if slots, err := guide.Parse([]byte(held)); err == nil {
			if st, err := s.DB.Station(); err == nil {
				r := guide.Plan(st, slots, clock.BroadcastDay(s.Now()))
				g.Held = &r
			}
		}
	}
	return g
}

func olderThan(rfc string, now time.Time, d time.Duration) bool {
	t, err := time.Parse(time.RFC3339, rfc)
	return err != nil || now.Sub(t) > d
}
