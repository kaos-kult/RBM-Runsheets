// Package guide keeps the programme grid in step with the station website's
// program guide (the MetaRadio WordPress plugin), so the grid is managed in
// one place (design 4.7).
//
// The website decides each programme's name, day and times. Everything the
// website doesn't know stays here: studio, sponsorship, promo mode, due rules
// and the programme's own recordings, all keyed by our programme ID.
//
// The feed lists the next seven days, dated. A show missing from it may only
// be off for one week, so a missing show is cancelled for that date only; it
// is ended after it has been missing for MissingDaysToEnd days.
//
// Plan is a pure function; the server fetches, decides whether to apply or
// hold, and saves.
package guide

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// MissingDaysToEnd is how long a programme may be absent from the website
// before it is treated as ended rather than off for a week.
const MissingDaysToEnd = 14

// Slot is one programme airing in the feed.
type Slot struct {
	GuideID string
	Name    string
	Date    clock.Date // calendar date it starts
	Weekday string     // "Monday"
	Start   string     // "18:30"
	End     string     // "22:00", or past 24:00 when it ends after midnight
}

type feed struct {
	Guide []struct {
		ProgramID     json.RawMessage `json:"programId"`
		Name          string          `json:"name"`
		StartDateTime string          `json:"startDateTime"`
		EndDateTime   string          `json:"endDateTime"`
	} `json:"guide"`
}

// Parse reads the MetaRadio stationguide JSON
// (/wp-json/metaradio/v1/stationguide/?station=<id>).
func Parse(data []byte) ([]Slot, error) {
	var f feed
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("not a program guide: %w", err)
	}
	const layout = "2006-01-02 15:04:05"
	var out []Slot
	for _, g := range f.Guide {
		id := strings.Trim(string(g.ProgramID), `"`)
		name := strings.TrimSpace(g.Name)
		s, err1 := time.ParseInLocation(layout, g.StartDateTime, clock.Sydney)
		e, err2 := time.ParseInLocation(layout, g.EndDateTime, clock.Sydney)
		if id == "" || name == "" || err1 != nil || err2 != nil {
			return nil, fmt.Errorf("program guide entry %q has a bad id, name or times", name)
		}
		// MetaRadio dates a show ending at midnight with its start date
		// ("2026-12-04 22:00" to "2026-12-04 00:00"): it ends the next day.
		if !e.After(s) {
			e = e.AddDate(0, 0, 1)
		}
		if e.Sub(s) > 24*time.Hour || !e.After(s) {
			return nil, fmt.Errorf("program guide entry %q has a bad id, name or times", name)
		}
		d := clock.D(s.Year(), s.Month(), s.Day())
		endMin := int(e.Sub(time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, clock.Sydney)).Round(time.Minute) / time.Minute)
		out = append(out, Slot{GuideID: id, Name: name, Date: d, Weekday: d.Weekday().String(),
			Start: s.Format("15:04"), End: fmt.Sprintf("%02d:%02d", endMin/60, endMin%60)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date.Before(out[j].Date)
		}
		return out[i].Start < out[j].Start
	})
	return out, nil
}

// Change is one line of the summary management sees.
type Change struct {
	Kind      string // linked, renamed, moved, new, missing, back, ended
	Programme string // our programme ID
	Text      string
}

// Result is what applying a feed would do.
type Result struct {
	Programmes []*model.Programme      // new or changed programmes, to save
	Cancel     []model.ProgrammeChange // one-off cancellations to add (Source "website")
	Uncancel   []model.ProgrammeChange // earlier website cancellations to remove
	Changes    []Change                // what changed, for the summary
	Window     [2]clock.Date           // first and last date the feed covers
	Active     int                     // active programmes before the sync
	FirstSync  bool                    // no programme was linked to the website yet
}

// Big reports whether the change is large enough that a person should look
// before it is applied: the first sync, or more than a quarter of the grid.
func (r Result) Big() bool {
	n := 0
	for _, c := range r.Changes {
		if c.Kind != "back" {
			n++
		}
	}
	return r.FirstSync || n*4 > max(r.Active, 4)
}

// Suspicious reports whether the feed looks broken rather than changed: more
// than half the grid missing at once is far likelier to be a website fault
// than half the station's shows ending in one week.
func (r Result) Suspicious() bool {
	gone := 0
	for _, c := range r.Changes {
		if c.Kind == "missing" || c.Kind == "ended" {
			gone++
		}
	}
	return !r.FirstSync && gone*2 > r.Active
}

// Summary is the changes as plain lines.
func (r Result) Summary() string {
	var b strings.Builder
	for _, c := range r.Changes {
		b.WriteString("• " + c.Text + "\n")
	}
	return b.String()
}

func norm(s string) string {
	// "Drum N Bass", "Drum 'n' Bass", "Pros + Cons" and "Drum & Bass" all say "and".
	s = " " + strings.ToLower(s) + " "
	for _, a := range []string{"&", "+", " 'n' ", " ’n’ ", " n "} {
		s = strings.ReplaceAll(s, a, " and ")
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return strings.TrimPrefix(b.String(), "the")
}

// Plan works out how to bring st's programme grid in line with the feed.
// It doesn't change st.
func Plan(st *model.Station, slots []Slot, today clock.Date) Result {
	var res Result
	if len(slots) == 0 {
		return res
	}
	// The feed always covers the seven days from its first entry, so a
	// weekday with nothing listed means nothing airs that day, not "unknown".
	res.Window = [2]clock.Date{slots[0].Date, slots[0].Date.AddDays(6)}
	dateOf := map[string]clock.Date{} // weekday -> its date in the window
	for i := 0; i < 7; i++ {
		d := slots[0].Date.AddDays(i)
		dateOf[d.Weekday().String()] = d
	}

	// Working copies of the programmes that are still running.
	var active []*model.Programme
	res.FirstSync = true
	for _, p := range st.Programmes {
		if !p.ActiveTo.IsZero() && p.ActiveTo.Before(today) {
			continue
		}
		c := *p
		active = append(active, &c)
		if p.GuideID != "" {
			res.FirstSync = false
		}
	}
	res.Active = len(active)
	// Programmes management has ended stay ended, even while the website
	// still lists them (they shouldn't come back as "new").
	endedSlot := map[string]bool{}
	for _, p := range st.Programmes {
		if !p.ActiveTo.IsZero() && p.ActiveTo.Before(today) && p.GuideID != "" {
			endedSlot[p.GuideID+"|"+p.Weekday] = true
		}
	}
	used := map[*model.Programme]bool{}
	changed := map[*model.Programme]bool{}
	taken := map[string]bool{}
	for _, p := range st.Programmes {
		taken[p.ID] = true
	}

	find := func(s Slot) (*model.Programme, string) {
		// 1. Already linked: same website programme on the same day.
		for _, p := range active {
			if !used[p] && p.GuideID == s.GuideID && p.Weekday == s.Weekday && p.Start == s.Start {
				return p, ""
			}
		}
		for _, p := range active {
			if !used[p] && p.GuideID == s.GuideID && p.Weekday == s.Weekday {
				return p, ""
			}
		}
		// 2. Not linked yet: same day and start time, or same day and name.
		for _, p := range active {
			if !used[p] && p.GuideID == "" && p.Weekday == s.Weekday && p.Start == s.Start {
				return p, "linked"
			}
		}
		for _, p := range active {
			if !used[p] && p.GuideID == "" && p.Weekday == s.Weekday && norm(p.Name) == norm(s.Name) {
				return p, "linked"
			}
		}
		return nil, ""
	}

	for _, s := range slots {
		p, how := find(s)
		if p == nil && endedSlot[s.GuideID+"|"+s.Weekday] {
			continue
		}
		if p == nil {
			id := strings.ToUpper(s.Weekday[:3]) + "-" + strings.ReplaceAll(s.Start, ":", "")
			for i := 2; taken[id]; i++ {
				id = fmt.Sprintf("%s-%s-%d", strings.ToUpper(s.Weekday[:3]), strings.ReplaceAll(s.Start, ":", ""), i)
			}
			taken[id] = true
			// New programmes start without sponsorship until management sets
			// them up: a network show or one-off special shouldn't be given spots.
			p = &model.Programme{ID: id, Name: s.Name, Weekday: s.Weekday, Start: s.Start, End: s.End, Studio: "A",
				PromoMode: model.Automatic, GuideID: s.GuideID, ActiveFrom: s.Date}
			active = append(active, p)
			used[p], changed[p] = true, true
			res.Changes = append(res.Changes, Change{"new", id, fmt.Sprintf("New: %s, %s %s–%s. Set its studio and sponsorship.",
				s.Name, s.Weekday, s.Start, s.End)})
			continue
		}
		used[p] = true
		if how == "linked" {
			p.GuideID = s.GuideID
			changed[p] = true
		}
		if p.Name != s.Name {
			if how != "linked" || norm(p.Name) != norm(s.Name) {
				res.Changes = append(res.Changes, Change{"renamed", p.ID, fmt.Sprintf("Renamed: %s is now %s (%s %s).",
					p.Name, s.Name, p.Weekday, p.Start)})
			}
			p.Name = s.Name
			changed[p] = true
		}
		if p.Start != s.Start || p.End != s.End {
			res.Changes = append(res.Changes, Change{"moved", p.ID, fmt.Sprintf("New times: %s, %s %s–%s (was %s–%s).",
				s.Name, s.Weekday, s.Start, s.End, p.Start, p.End)})
			p.Start, p.End = s.Start, s.End
			changed[p] = true
		}
		if !p.GuideMissing.IsZero() {
			p.GuideMissing = clock.Date{}
			changed[p] = true
			res.Changes = append(res.Changes, Change{"back", p.ID, fmt.Sprintf("Back on the website: %s, %s %s.", p.Name, p.Weekday, p.Start)})
		}
	}

	// Website cancellations for dates the show is now back on.
	for _, c := range st.Changes {
		if c.Source != "website" || c.Kind != "cancelled" || c.Date.Before(res.Window[0]) || c.Date.After(res.Window[1]) {
			continue
		}
		for _, p := range active {
			if p.ID == c.Programme && used[p] && dateOf[p.Weekday] == c.Date {
				res.Uncancel = append(res.Uncancel, c)
			}
		}
	}

	// Programmes the website doesn't list this week.
	cancelled := map[string]bool{}
	for _, c := range st.Changes {
		cancelled[c.Programme+"|"+c.Date.String()] = c.Kind == "cancelled"
	}
	for _, p := range active {
		if used[p] {
			continue
		}
		d := dateOf[p.Weekday]
		if p.GuideMissing.IsZero() {
			p.GuideMissing = today
			changed[p] = true
		}
		if days := p.GuideMissing.DaysUntil(today); days >= MissingDaysToEnd {
			p.ActiveTo = today.AddDays(-1)
			changed[p] = true
			res.Changes = append(res.Changes, Change{"ended", p.ID, fmt.Sprintf("Ended: %s, %s %s, not on the website for %d days.",
				p.Name, p.Weekday, p.Start, days)})
			continue
		}
		if !cancelled[p.ID+"|"+d.String()] && !d.Before(today) {
			res.Cancel = append(res.Cancel, model.ProgrammeChange{Date: d, Programme: p.ID, Kind: "cancelled", Source: "website"})
			res.Changes = append(res.Changes, Change{"missing", p.ID, fmt.Sprintf("Not on the website for %s %s: %s %s is off that day.",
				p.Weekday, d, p.Name, p.Start)})
		}
	}

	for _, p := range active {
		if changed[p] {
			res.Programmes = append(res.Programmes, p)
		}
	}
	sort.Slice(res.Programmes, func(i, j int) bool { return res.Programmes[i].ID < res.Programmes[j].ID })
	return res
}
