package web

import (
	"sort"
	"strings"
	"time"

	"rbm/internal/breaks"
	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/plan"
)

// DealRow is one deal's delivery for a broadcast week (R60).
type DealRow struct {
	Deal                                *model.Deal
	Need, Planned, Played, MadeUp, Open int
	Missed, Lost                        int
}

// weekDelivery summarises every deal for broadcast week w.
func (a *App) weekDelivery(st *model.Station, w clock.Date) ([]DealRow, map[string]int, error) {
	from := clock.WeekStart(w)
	all, err := a.S.DB.AllotmentsBetween(from.Add(-24*time.Hour), from.Add(10*24*time.Hour))
	if err != nil {
		return nil, nil, err
	}
	plays, err := a.S.DB.Plays(from.Add(-60*24*time.Hour), from.Add(7*24*time.Hour))
	if err != nil {
		return nil, nil, err
	}
	rows := map[string]*DealRow{}
	get := func(id string) *DealRow {
		if rows[id] == nil {
			rows[id] = &DealRow{Deal: st.Deal(id)}
		}
		return rows[id]
	}
	reasons := map[string]int{}
	// In the week the system started, only the days from its first plan count.
	needFrom := w
	if v, _ := a.S.DB.Meta("first_planned"); v != "" {
		if first, err := clock.ParseDate(v); err == nil && clock.WeekOf(first) == w {
			needFrom = first
		}
	}
	for _, d := range st.Deals {
		if n := plan.WeeklyNeedFrom(d, w, needFrom, plays); n > 0 {
			get(d.ID).Need = n
		}
	}
	for _, al := range all {
		if al.Week != w || st.Deal(al.Deal) == nil {
			continue
		}
		r := get(al.Deal)
		if al.Origin == "planned" {
			r.Planned++
		}
		switch al.State {
		case "played":
			r.Played++
			if al.Origin == "recovered" {
				r.MadeUp++
			}
		case "missed":
			r.Missed++
			reasons[strings.Split(al.Reason, ";")[0]]++
			if strings.Contains(al.Reason, "not recovered") {
				r.Lost++
			}
		case "open":
			r.Open++
		}
	}
	var out []DealRow
	for _, r := range rows {
		if r.Deal != nil {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Need != out[j].Need {
			return out[i].Need > out[j].Need
		}
		return out[i].Deal.Sponsor < out[j].Deal.Sponsor
	})
	return out, reasons, nil
}

// longest is a deal's longest usable recording on a day (for planned seconds).
func longest(st *model.Station, deal string, day clock.Date) int {
	best := 0
	for _, r := range st.Group(deal) {
		if r.Usable(day) && r.DurationMS > best {
			best = r.DurationMS
		}
	}
	return best
}

// HeatRow is one clock hour across the seven days of a week.
type HeatRow struct {
	Hour  int
	Cells [7]HeatCell
}

type HeatCell struct {
	Start time.Time
	MS    int
	Used  bool // a programme is on air in this hour
}

// heat builds a week grid of counted seconds per clock hour.
func heat(w clock.Date, values map[time.Time]int, onAir map[time.Time]bool) []HeatRow {
	hours := map[int]bool{}
	for t := range onAir {
		hours[clock.LocalHour(t)] = true
	}
	for t, v := range values {
		if v > 0 {
			hours[clock.LocalHour(t)] = true
		}
	}
	var hs []int
	for h := range hours {
		hs = append(hs, h)
	}
	sort.Ints(hs)
	var out []HeatRow
	for _, h := range hs {
		row := HeatRow{Hour: h}
		for d := 0; d < 7; d++ {
			day := w.AddDays(d)
			if h < clock.DayStartHour {
				day = day.AddDays(1) // after midnight belongs to the next calendar date
			}
			t := clock.HourStart(clock.At(day, h*60))
			row.Cells[d] = HeatCell{Start: t, MS: values[t], Used: onAir[t]}
		}
		out = append(out, row)
	}
	return out
}

// NoticeMiss is a due item that didn't play (design 4.5a).
type NoticeMiss struct {
	When      time.Time
	Programme string
	Item      string
	Reason    string
}

// noticesNotPlayed checks every programme occurrence in a week against the
// due rules and what was played.
func (a *App) noticesNotPlayed(st *model.Station, w clock.Date, now time.Time) ([]NoticeMiss, error) {
	from := clock.WeekStart(w)
	to := from.Add(7 * 24 * time.Hour)
	recs, err := a.S.DB.Records("", from.Add(-time.Hour), to.Add(6*time.Hour))
	if err != nil {
		return nil, err
	}
	var out []NoticeMiss
	for _, o := range plan.Occurrences(st, w, w.AddDays(6)) {
		if !o.End.Before(now) {
			continue
		}
		played := map[string]bool{}
		used := false
		for _, r := range recs {
			switch {
			case r.Play != nil && r.Play.OnAir && r.Play.Programme == o.Programme.ID && !r.Play.Started.Before(o.Start.Add(-5*time.Minute)) && r.Play.Started.Before(o.End.Add(15*time.Minute)):
				used = true
				if r.Play.Completed {
					played[r.Play.Recording] = true
					if rec := st.Recording(r.Play.Recording); rec != nil && rec.Group != "" {
						played[rec.Group] = true
					}
				}
			case r.Event != nil && r.Event.Kind == "show_ack" && r.Event.Programme == o.Programme.ID && clock.BroadcastDay(r.At) == o.Day:
				used = true
			}
		}
		for _, d := range breaks.Pending(st, breaks.RulesFor(st, o.Programme, nil), 99, o.Day, played) {
			reason := "didn't fit the breaks taken"
			switch {
			case d.Recording == nil:
				reason = "no valid recording"
			case !used:
				reason = "programme missed (no breaks taken)"
			}
			title := d.Rule.Item
			if d.Recording != nil {
				title = d.Recording.Title
			}
			out = append(out, NoticeMiss{When: o.Start, Programme: o.Programme.Name, Item: title, Reason: reason})
		}
	}
	return out, nil
}
