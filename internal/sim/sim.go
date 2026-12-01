// Package sim runs whole broadcast weeks with modelled presenters, using the
// real planner and break builder, to check quota delivery, recovery and the
// hourly limit before anything goes near a studio (design section 19).
package sim

import (
	"fmt"
	"math/rand"
	"sort"
	"time"

	"rbm/internal/breaks"
	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/plan"
)

// Config describes the presenters' behaviour.
type Config struct {
	From          clock.Date // a Monday
	Weeks         int
	Seed          int64
	MissProgramme float64    // chance a programme doesn't use the system at all
	BreakCounts   [4]float64 // chance of 0, 1, 2, 3 breaks in a clock hour
	ShortBreak    float64    // chance the slider is pulled to 60% of default
	LongBreak     float64    // chance the slider is pushed 90 s past default
	StopEarly     float64    // chance a break is stopped part-way
	LaterOpeners  float64    // chance show-start items are left for the first break
}

// Defaults are a cautious guess at real behaviour.
func Defaults(from clock.Date) Config {
	return Config{From: from, Weeks: 2, Seed: 1, MissProgramme: 0.05,
		BreakCounts: [4]float64{0.05, 0.35, 0.45, 0.15}, ShortBreak: 0.15, LongBreak: 0.15,
		StopEarly: 0.05, LaterOpeners: 0.1}
}

// DealWeek is one deal's delivery in one broadcast week.
type DealWeek struct {
	Deal, Sponsor   string
	Week            clock.Date
	Needed          int // weekly need from the deal
	Delivered       int // complete on-air plays
	PlanShort       int // could not even be planned
	Lost            int // missed and not made up within the recovery period
	Recovered       int // missed, then made up
	ObligationLabel string
}

// Report summarises a simulation.
type Report struct {
	Config          Config
	Breaks          int
	Programmes      int
	Missed          int
	HoursWithSpons  int
	MaxCountedMS    int
	OverTarget      int
	OverHard        int
	Deals           []DealWeek
	MissReasons     map[string]int
	DueMissed       map[string]int // "strength: reason" -> count
	DuePlayed       int
	ShowStartAtOpen int
	AvgBreakMS      int
	PartialPlays    int
	Shortfalls      []plan.Shortfall
	SampleBreaks    []string
	ShortfallLog    []string // when planning shortfalls first appeared or changed
}

type world struct {
	cfg       Config
	st        *model.Station
	rng       *rand.Rand
	plays     []model.Play
	allot     []*model.Allotment
	uses      map[string]int
	lastPlay  map[string]time.Time
	weekPlays map[string]map[clock.Date]int
	missedOcc map[string]bool // programme|start -> programme missed
	starts    map[string][]time.Time
	planShort map[string]int // deal|week|stage -> last shortfall count seen
	seq       int64
	rep       *Report
}

func occKey(o plan.Occurrence) string { return o.Programme.ID + "|" + o.Start.Format(time.RFC3339) }

// Run simulates cfg.Weeks broadcast weeks plus the recovery period after them.
func Run(st *model.Station, cfg Config) *Report {
	w := &world{cfg: cfg, st: st, rng: rand.New(rand.NewSource(cfg.Seed)), uses: map[string]int{},
		lastPlay: map[string]time.Time{}, weekPlays: map[string]map[clock.Date]int{},
		missedOcc: map[string]bool{}, starts: map[string][]time.Time{}, planShort: map[string]int{},
		rep: &Report{Config: cfg, MissReasons: map[string]int{}, DueMissed: map[string]int{}}}
	start := clock.WeekStart(cfg.From)
	reportEnd := clock.WeekStart(cfg.From.AddDays(7 * cfg.Weeks))
	end := reportEnd.Add(time.Duration(st.Settings.RecoveryHours+1) * time.Hour)

	occs := plan.Occurrences(st, cfg.From.AddDays(-1), clock.BroadcastDay(end).AddDays(st.Settings.PromoLookaheadDay+1))
	for _, o := range occs {
		w.starts[o.Programme.ID] = append(w.starts[o.Programme.ID], o.Start)
	}

	// Each occurrence is played out in hour-sized steps, interleaved with the
	// hourly planning run (the server's sync). Events are processed in time order.
	type event struct {
		at  time.Time
		occ *plan.Occurrence
	}
	var evs []event
	for i := range occs {
		o := &occs[i]
		if o.Start.Before(start) || !o.Start.Before(end) {
			continue
		}
		evs = append(evs, event{o.Start, o})
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].at.Before(evs[j].at) })

	carried := map[clock.Date][]*model.DueRule{}
	ei := 0
	for h := clock.HourStart(start); h.Before(end); h = clock.NextHour(h) {
		w.replan(h, start)
		for ei < len(evs) && evs[ei].at.Before(clock.NextHour(h)) {
			o := evs[ei].occ
			ei++
			c := carried[o.Day]
			carried[o.Day] = nil
			left := w.runOccurrence(*o, c, o.Start.Before(reportEnd))
			carried[o.Day] = append(carried[o.Day], left...)
		}
	}
	w.replan(clock.NextHour(end), start)
	w.summarise(start, reportEnd)
	return w.rep
}

func (w *world) replan(now, simStart time.Time) {
	res := plan.Run(plan.Input{Station: w.st, Now: now, Allotments: w.allot, Plays: w.plays,
		MissReason: func(a *model.Allotment) string {
			for k, missed := range w.missedOcc {
				if missed && len(k) > len(a.Programme) && k[:len(a.Programme)+1] == a.Programme+"|" {
					t, _ := time.Parse(time.RFC3339, k[len(a.Programme)+1:])
					if !a.SlotStart.Before(clock.HourStart(t)) && a.SlotStart.Before(t.Add(6*time.Hour)) {
						return "programme missed"
					}
				}
			}
			return "not played in breaks"
		}})
	w.allot = res.Allotments
	for _, sf := range res.Shortfalls {
		k := sf.Deal + "|" + sf.Week.String() + "|" + sf.Stage
		if w.planShort[k] != sf.Count && len(w.rep.ShortfallLog) < 200 {
			w.rep.ShortfallLog = append(w.rep.ShortfallLog, fmt.Sprintf("%s %s: %s week %s short %d (%s)",
				now.In(clock.Sydney).Format("Mon 02 Jan 15:04"), sf.Stage, sf.Deal, sf.Week, sf.Count, sf.Reason))
		}
		w.planShort[k] = sf.Count
	}
	w.rep.Shortfalls = res.Shortfalls
}

// runOccurrence plays out one programme. It returns carry-forward rules if
// the programme was missed (design 5.1a).
func (w *world) runOccurrence(o plan.Occurrence, carried []*model.DueRule, inReport bool) []*model.DueRule {
	k := occKey(o)
	rules := breaks.RulesFor(w.st, o.Programme, carried)
	if inReport {
		w.rep.Programmes++
	}
	if w.rng.Float64() < w.cfg.MissProgramme {
		w.missedOcc[k] = true
		if inReport {
			w.rep.Missed++
		}
		var out []*model.DueRule
		for _, r := range rules {
			if inReport {
				w.rep.DueMissed[string(r.Strength)+": programme missed"]++
			}
			if r.CarryForward {
				out = append(out, r)
			}
		}
		return out
	}
	played := map[string]bool{}
	mark := func(r *model.Recording) {
		played[r.ID] = true
		if r.Group != "" {
			played[r.Group] = true
		}
	}
	// Start-of-show card: most presenters play show-start items straight away.
	t := o.Start.Add(30 * time.Second)
	if w.rng.Float64() >= w.cfg.LaterOpeners {
		for _, d := range breaks.Pending(w.st, rules, 1, o.Day, played) {
			if d.Rule.Strength == model.ShowStart && d.Recording != nil {
				w.play(o, d.Recording, "", "", "show_start", t, d.Recording.DurationMS)
				t = t.Add(ms(d.Recording.DurationMS))
				mark(d.Recording)
				if inReport {
					w.rep.ShowStartAtOpen++
				}
			}
		}
	}
	first := true
	hourIdx := 0
	for h := clock.HourStart(o.Start); h.Before(o.End); h = clock.NextHour(h) {
		hourIdx++
		lo, hi := maxT(h, o.Start).Add(2*time.Minute), minT(clock.NextHour(h), o.End).Add(-time.Minute)
		if !lo.Before(hi) {
			continue
		}
		n := pick(w.rng, w.cfg.BreakCounts[:])
		var at []time.Time
		for i := 0; i < n; i++ {
			at = append(at, lo.Add(time.Duration(w.rng.Int63n(int64(hi.Sub(lo))))))
		}
		sort.Slice(at, func(i, j int) bool { return at[i].Before(at[j]) })
		for _, bt := range at {
			if bt.Before(t) {
				bt = t // still playing the previous break
			}
			res := w.buildBreak(o, h, hourIdx, bt, rules, played, first)
			if len(res.Items) == 0 {
				continue
			}
			first = false
			t = w.airBreak(o, bt, res, mark, inReport)
		}
	}
	// Anything still due at the end of the programme is reported (design 4.5a).
	for _, d := range breaks.Pending(w.st, rules, 99, o.Day, played) {
		reason := "didn't fit the breaks taken"
		if d.Recording == nil {
			reason = "no valid recording"
		}
		if inReport {
			w.rep.DueMissed[string(d.Rule.Strength)+": "+reason]++
		}
	}
	return nil
}

func (w *world) buildBreak(o plan.Occurrence, hour time.Time, hourIdx int, at time.Time, rules []*model.DueRule,
	played map[string]bool, first bool) breaks.Result {
	filled := map[string]bool{}
	for _, p := range w.plays {
		if p.Allotment != "" && p.Completed {
			filled[p.Allotment] = true
		}
	}
	var left []breaks.LeftToPlay
	for _, a := range w.allot {
		if a.State == "open" && a.Programme == o.Programme.ID && a.SlotStart.Equal(hour) && !filled[a.ID] {
			left = append(left, breaks.LeftToPlay{Allotment: a, Deal: w.st.Deal(a.Deal)})
		}
	}
	counted := map[time.Time]int{}
	for _, p := range w.plays {
		for h, v := range p.CountedByHour() {
			if !h.Before(hour.Add(-time.Hour)) {
				counted[h] += v
			}
		}
	}
	var own []*model.Recording
	for _, r := range w.st.Recordings {
		if r.Kind == model.KindProgrammeID && r.Programme == o.Programme.ID && r.Usable(o.Day) {
			own = append(own, r)
		}
	}
	sort.SliceStable(own, func(i, j int) bool { return w.uses[own[i].ID] < w.uses[own[j].ID] })
	next := map[string]time.Time{}
	for pid, ss := range w.starts {
		i := sort.Search(len(ss), func(i int) bool { return ss[i].After(at) })
		if i < len(ss) {
			next[pid] = ss[i]
		}
	}
	week := clock.WeekOf(clock.BroadcastDay(at))
	pw := map[string]int{}
	for id, m := range w.weekPlays {
		pw[id] = m[week]
	}
	promos := breaks.ChoosePromos(w.st, o.Programme, at, breaks.PromoHistory{LastPlayed: w.lastPlay, PlaysWeek: pw, NextAiring: next})
	promosThisHour := 0
	for _, p := range w.plays {
		if p.Kind == model.KindProgrammePromo && p.Completed && clock.HourStart(p.Started).Equal(hour) {
			promosThisHour++
		}
	}
	req := breaks.Request{St: w.st, Start: at, Mode: o.Programme.PromoMode, Day: o.Day, LeftToPlay: left, Uses: w.uses,
		PromosThisHour: promosThisHour,
		CountedMS:      counted, Due: breaks.Pending(w.st, rules, hourIdx, o.Day, played), FirstBreak: first,
		OwnIDs: own, StationIDs: breaks.StationIDs(w.st, o.Day, w.uses), Promos: promos}
	if !o.Sponsorship {
		req.LeftToPlay = nil
	}
	def := breaks.Build(req)
	switch r := w.rng.Float64(); {
	case r < w.cfg.ShortBreak:
		req.LengthMS = def.DefaultMS * 6 / 10
	case r < w.cfg.ShortBreak+w.cfg.LongBreak:
		req.LengthMS = def.DefaultMS + 90_000
	default:
		return def
	}
	return breaks.Build(req)
}

func (w *world) airBreak(o plan.Occurrence, at time.Time, res breaks.Result, mark func(*model.Recording), inReport bool) time.Time {
	stopAt := -1
	if w.rng.Float64() < w.cfg.StopEarly && res.TotalMS > 0 {
		stopAt = w.rng.Intn(res.TotalMS)
	}
	t := at
	if inReport {
		w.rep.Breaks++
		w.rep.AvgBreakMS += res.TotalMS
		if len(w.rep.SampleBreaks) < 6 && w.rng.Float64() < 0.02 {
			line := fmt.Sprintf("%s %s %s:", o.Day, clock.Label(at), o.Programme.Name)
			for _, it := range res.Items {
				line += fmt.Sprintf(" [%s] %s (%ds);", it.Group, it.Recording.Title, it.Recording.DurationMS/1000)
			}
			w.rep.SampleBreaks = append(w.rep.SampleBreaks, line)
		}
	}
	for _, it := range res.Items {
		dur := it.Recording.DurationMS
		if stopAt >= 0 && it.OffsetMS >= stopAt {
			break
		}
		playedMS := dur
		if stopAt >= 0 && it.OffsetMS+dur > stopAt {
			playedMS = stopAt - it.OffsetMS
			if inReport {
				w.rep.PartialPlays++
			}
		}
		w.play(o, it.Recording, it.Allotment, it.Deal, "break", t, playedMS)
		if playedMS == dur {
			mark(it.Recording)
		}
		t = t.Add(ms(playedMS))
	}
	return t
}

func (w *world) play(o plan.Occurrence, r *model.Recording, allot, deal, src string, at time.Time, playedMS int) {
	w.seq++
	w.plays = append(w.plays, model.Play{Seq: w.seq, Studio: "A", Programme: o.Programme.ID, Recording: r.ID,
		Kind: r.Kind, Deal: deal, Allotment: allot, Counted: r.Counts, OnAir: true, Source: src, Started: at,
		PlayedMS: playedMS, DurationMS: r.DurationMS, Completed: playedMS == r.DurationMS})
	w.uses[r.ID]++
	w.lastPlay[r.ID] = at
	wk := clock.WeekOf(clock.BroadcastDay(at))
	if w.weekPlays[r.ID] == nil {
		w.weekPlays[r.ID] = map[clock.Date]int{}
	}
	w.weekPlays[r.ID][wk]++
}

func (w *world) summarise(start, reportEnd time.Time) {
	// Hourly limit, from what actually aired.
	hours := map[time.Time]int{}
	for _, p := range w.plays {
		for h, v := range p.CountedByHour() {
			hours[h] += v
		}
	}
	for h, v := range hours {
		if h.Before(start) || !h.Before(reportEnd) || v == 0 {
			continue
		}
		w.rep.HoursWithSpons++
		if v > w.rep.MaxCountedMS {
			w.rep.MaxCountedMS = v
		}
		if v > w.st.Settings.TargetCapMS {
			w.rep.OverTarget++
		}
		if v > model.HardCapMS {
			w.rep.OverHard++
		}
	}
	if w.rep.Breaks > 0 {
		w.rep.AvgBreakMS /= w.rep.Breaks
	}
	// Delivery per deal and week.
	type key struct {
		deal string
		week clock.Date
	}
	dw := map[key]*DealWeek{}
	get := func(d string, wk clock.Date) *DealWeek {
		k := key{d, wk}
		if dw[k] == nil {
			deal := w.st.Deal(d)
			dw[k] = &DealWeek{Deal: d, Sponsor: deal.Sponsor, Week: wk, ObligationLabel: string(deal.Obligation)}
		}
		return dw[k]
	}
	weeks := []clock.Date{}
	for k := 0; k < w.cfg.Weeks; k++ {
		weeks = append(weeks, w.cfg.From.AddDays(7*k))
	}
	for _, wk := range weeks {
		for _, deal := range w.st.Deals {
			if n := plan.WeeklyNeed(w.st, deal, wk, w.plays); n > 0 {
				get(deal.ID, wk).Needed = n
			}
		}
	}
	for _, a := range w.allot {
		if a.Week.Before(w.cfg.From) || !a.Week.Before(w.cfg.From.AddDays(7*w.cfg.Weeks)) {
			continue
		}
		d := get(a.Deal, a.Week)
		switch a.State {
		case "played":
			d.Delivered++
			if a.Origin == "recovered" {
				d.Recovered++
			}
		case "missed":
			w.rep.MissReasons[a.Reason]++
			if a.Recovered && contains(a.Reason, "not recovered") {
				d.Lost++
			}
		}
	}
	for _, d := range dw {
		// Whatever is neither delivered nor lost to a miss was squeezed out:
		// the hours it could use were full (reported as a planning shortfall).
		d.PlanShort = max(0, d.Needed-d.Delivered-d.Lost)
	}
	for _, d := range dw {
		w.rep.Deals = append(w.rep.Deals, *d)
	}
	sort.Slice(w.rep.Deals, func(i, j int) bool {
		a, b := w.rep.Deals[i], w.rep.Deals[j]
		if a.Week != b.Week {
			return a.Week.Before(b.Week)
		}
		return a.Deal < b.Deal
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func pick(rng *rand.Rand, weights []float64) int {
	r := rng.Float64()
	for i, w := range weights {
		if r < w {
			return i
		}
		r -= w
	}
	return len(weights) - 1
}

func ms(v int) time.Duration { return time.Duration(v) * time.Millisecond }
func maxT(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func minT(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
