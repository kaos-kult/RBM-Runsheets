// Package plan turns deals and the programme grid into planned plays
// ("allotments") per programme clock-hour, and re-plans as plays come in
// so missed spots are made up later (design section 4).
//
// Everything here is a pure function of its inputs: no clock, files or network.
package plan

import (
	"sort"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// Slot is one clock hour of one programme occurrence.
type Slot struct {
	Start       time.Time // start of the clock hour
	ProgStart   time.Time // when this programme occurrence starts
	ProgEnd     time.Time
	Programme   *model.Programme
	Day         clock.Date // broadcast day of the programme occurrence
	Hour        int        // 1 = the programme's first hour
	Sponsorship bool
}

// Key identifies a slot uniquely.
func (s Slot) Key() SlotKey { return SlotKey{s.Programme.ID, s.Start.Unix()} }

type SlotKey struct {
	Programme string
	Hour      int64
}

// Occurrence is one airing of a programme.
type Occurrence struct {
	Programme   *model.Programme
	Day         clock.Date
	Start, End  time.Time
	Sponsorship bool
}

// Occurrences lists programme airings with start days in [from, to].
func Occurrences(st *model.Station, from, to clock.Date) []Occurrence {
	cancelled := map[string]string{}
	for _, c := range st.Changes {
		cancelled[c.Programme+"|"+c.Date.String()] = c.Kind
	}
	var out []Occurrence
	for d := from; !d.After(to); d = d.AddDays(1) {
		for _, p := range st.Programmes {
			if p.Day != d.Weekday() || !d.Within(p.ActiveFrom, p.ActiveTo) {
				continue
			}
			kind := cancelled[p.ID+"|"+d.String()]
			if kind == "cancelled" {
				continue
			}
			start, end := clock.At(d, p.StartMin), clock.At(d, p.EndMin)
			out = append(out, Occurrence{
				Programme: p, Day: clock.BroadcastDay(start), Start: start, End: end,
				Sponsorship: p.Sponsorship && kind != "special",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Programme.ID < out[j].Programme.ID
	})
	return out
}

// Slots splits occurrences into clock-hour slots.
func Slots(st *model.Station, from, to clock.Date) []Slot {
	var out []Slot
	for _, o := range Occurrences(st, from, to) {
		i := 1
		for h := clock.HourStart(o.Start); h.Before(o.End); h = clock.NextHour(h) {
			out = append(out, Slot{Start: h, ProgStart: o.Start, ProgEnd: o.End, Programme: o.Programme,
				Day: o.Day, Hour: i, Sponsorship: o.Sponsorship})
			i++
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// OccurrenceAt returns the programme occurrence on air at t, if any, preferring
// the given studio's programme when two overlap.
func OccurrenceAt(st *model.Station, t time.Time, studio string) (Occurrence, bool) {
	day := clock.BroadcastDay(t)
	var best Occurrence
	found := false
	for _, o := range Occurrences(st, day.AddDays(-1), day.AddDays(1)) {
		if t.Before(o.Start) || !t.Before(o.End) {
			continue
		}
		if !found || o.Programme.Studio == studio {
			best, found = o, true
		}
	}
	return best, found
}
