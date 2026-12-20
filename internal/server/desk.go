package server

import (
	"context"
	"encoding/json"
	"time"

	"rbm/internal/desk"
)

// Desk readings are kept this long; each play's verdict is kept for good.
const deskKeep = 14 * 24 * time.Hour

// DeskNow is the latest reading of the studio desk, for the dashboard.
func (s *Server) DeskNow() (desk.Config, desk.Sample) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Cfg.Desk, s.deskLast
}

// deskLoop reads the studio desk from the Forum IP bridge every few
// seconds and judges each on-air play once it's logged (added 20 Dec 2026).
func (s *Server) deskLoop(ctx context.Context) {
	c := s.Cfg.Desk
	if c.URL == "" || c.Player == "" {
		return
	}
	if v, _ := s.DB.Meta("desk_since"); v == "" {
		s.DB.SetMeta("desk_since", s.Now().UTC().Format(time.RFC3339))
	}
	tick := time.NewTicker(time.Duration(c.EverySec) * time.Second)
	defer tick.Stop()
	var lastErr string
	var lastCheck, lastPrune time.Time
	for {
		now := s.Now()
		smp := desk.Read(ctx, c, now)
		if smp.Err != lastErr {
			if smp.Err != "" {
				s.Log.Printf("studio desk: %s", smp.Err)
			} else {
				s.Log.Printf("studio desk: reading %s channel %s", c.URL, c.Channel)
			}
			lastErr = smp.Err
		}
		s.mu.Lock()
		s.deskLast = smp
		s.mu.Unlock()
		if b, err := json.Marshal(smp); err == nil {
			if err := s.DB.AddDeskSample(now, b); err != nil {
				s.Log.Printf("studio desk: %v", err)
			}
		}
		if now.Sub(lastCheck) >= time.Minute {
			lastCheck = now
			if err := s.CheckDesk(now); err != nil {
				s.Log.Printf("studio desk check: %v", err)
			}
		}
		if now.Sub(lastPrune) >= 6*time.Hour {
			lastPrune = now
			s.DB.PruneDeskSamples(now.Add(-deskKeep))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// CheckDesk gives a desk verdict to each on-air play from the checked studio
// that has finished since the desk was first read.
func (s *Server) CheckDesk(now time.Time) error {
	c := s.Cfg.Desk
	since := now.Add(-deskKeep)
	if v, _ := s.DB.Meta("desk_since"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil && t.After(since) {
			since = t
		}
	}
	recs, err := s.DB.UncheckedPlays(c.Player, since)
	if err != nil {
		return err
	}
	for _, r := range recs {
		p := r.Play
		if p == nil || p.Started.Before(since) {
			continue
		}
		end := p.Ended()
		if now.Sub(end) < 30*time.Second {
			continue
		}
		raw, err := s.DB.DeskSamples(p.Started.Add(-time.Second), end.Add(time.Second))
		if err != nil {
			return err
		}
		var smps []desk.Sample
		for _, b := range raw {
			var x desk.Sample
			if json.Unmarshal(b, &x) == nil {
				smps = append(smps, x)
			}
		}
		b, _ := json.Marshal(desk.Judge(smps, p.Started, end, c.MinDB))
		if err := s.DB.SaveDeskCheck(r.Player, r.Seq, b); err != nil {
			return err
		}
	}
	return nil
}
