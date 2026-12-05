package plan

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// Input is everything one planning run needs.
type Input struct {
	Station    *model.Station
	Now        time.Time
	Allotments []*model.Allotment // as left by the previous run
	Plays      []model.Play       // every collected play (on-air ones are used)
	// MissReason explains why an allotment went unplayed (design 4.5).
	// Optional; the default is "not played in breaks".
	MissReason func(a *model.Allotment) string
}

// Shortfall is a play that could not be planned or recovered (R25).
type Shortfall struct {
	Deal   string     `json:"deal"`
	Week   clock.Date `json:"week"`
	Count  int        `json:"count"`
	Stage  string     `json:"stage"` // plan / recovery
	Reason string     `json:"reason"`
	Why    string     `json:"why,omitempty"`   // one of the Why… kinds
	Hours  int        `json:"hours,omitempty"` // sponsored hours left that the deal could use
}

// Result is the new allotment list plus anything that could not be placed.
type Result struct {
	Allotments []*model.Allotment
	Shortfalls []Shortfall
}

type planner struct {
	in      Input
	st      *model.Station
	now     time.Time
	cur     time.Time // start of the current clock hour
	next    time.Time // start of the next clock hour
	from    time.Time // first hour planned: the next one, or the current one if it was never planned
	curCap  int       // counted-ms limit for the current hour when it is planned late
	slots   []Slot
	slotSet map[SlotKey]Slot
	load    map[int64]int // clock-hour start (unix) -> expected counted ms
	all     []*model.Allotment
	inSlot  map[SlotKey]map[string]int    // deal count per slot
	perProg map[string]map[string]int     // day|programme -> deal -> count
	perDay  map[string]map[string]int     // day -> deal -> count
	durs    map[string]map[clock.Date]int // deal -> day -> longest usable recording
	short   []Shortfall
}

// Run performs one planning pass (design 4.4): settle the past, re-plan the
// future of every week in the horizon, and recover missed spots.
func Run(in Input) Result {
	p := &planner{in: in, st: in.Station, now: in.Now}
	p.cur = clock.HourStart(in.Now)
	p.next = clock.NextHour(p.cur)
	today := clock.BroadcastDay(in.Now)
	firstWeek := clock.WeekOf(today)
	lastWeek := clock.WeekOf(today.AddDays(p.st.Settings.HorizonDays))
	p.slots = Slots(p.st, firstWeek, lastWeek.AddDays(6))
	p.slotSet = map[SlotKey]Slot{}
	for _, s := range p.slots {
		p.slotSet[s.Key()] = s
	}
	p.durs = map[string]map[clock.Date]int{}

	for _, a := range in.Allotments {
		c := *a
		p.all = append(p.all, &c)
	}
	p.from = p.next
	// An hour already under way is never re-planned, so spots don't move under
	// a presenter. But an hour that was never planned at all (deals or
	// recordings confirmed mid-hour, or the very first run) is filled for the
	// time it has left, in proportion, if at least LateMinutes remain.
	if left := p.next.Sub(in.Now); left >= LateMinutes*time.Minute {
		planned := false
		for _, a := range p.all {
			if a.SlotStart.Equal(p.cur) {
				planned = true
				break
			}
		}
		if !planned {
			p.from = p.cur
			p.curCap = int(int64(p.st.Settings.TargetCapMS) * int64(left) / int64(time.Hour))
		}
	}
	p.settle()
	for w := firstWeek; !w.After(lastWeek); w = w.AddDays(7) {
		p.planWeek(w)
	}
	p.recover()

	sort.Slice(p.all, func(i, j int) bool {
		if !p.all[i].SlotStart.Equal(p.all[j].SlotStart) {
			return p.all[i].SlotStart.Before(p.all[j].SlotStart)
		}
		return p.all[i].ID < p.all[j].ID
	})
	return Result{Allotments: p.all, Shortfalls: p.short}
}

// settle marks played and missed allotments and drops ones whose programme
// no longer exists in the future.
func (p *planner) settle() {
	played := map[string]bool{}
	for _, pl := range p.in.Plays {
		if pl.Allotment != "" && pl.OnAir && pl.Completed {
			played[pl.Allotment] = true
		}
	}
	for _, a := range p.all {
		if a.State != "open" {
			continue
		}
		if played[a.ID] {
			a.State = "played"
			continue
		}
		_, exists := p.slotSet[SlotKey{a.Programme, a.SlotStart.Unix()}]
		if !clock.NextHour(a.SlotStart).After(p.now) {
			a.State = "missed"
			a.Reason = "not played in breaks"
			if p.in.MissReason != nil {
				a.Reason = p.in.MissReason(a)
			}
		} else if !exists && !a.SlotStart.Before(p.cur) {
			a.State = "missed"
			a.Reason = "programme cancelled"
		}
	}
}

func (p *planner) dur(dealID string, day clock.Date) int {
	m := p.durs[dealID]
	if m == nil {
		m = map[clock.Date]int{}
		p.durs[dealID] = m
	}
	if v, ok := m[day]; ok {
		return v
	}
	best := 0
	for _, r := range p.st.Group(dealID) {
		if r.Usable(day) && r.DurationMS > best {
			best = r.DurationMS
		}
	}
	m[day] = best
	return best
}

func dayProg(day clock.Date, prog string) string { return day.String() + "|" + prog }

// index rebuilds load and count indexes from the live allotments.
func (p *planner) index() {
	p.load = map[int64]int{}
	p.inSlot = map[SlotKey]map[string]int{}
	p.perProg = map[string]map[string]int{}
	p.perDay = map[string]map[string]int{}
	for _, a := range p.all {
		if a.State == "missed" {
			continue
		}
		p.count(a, +1)
	}
	// Reserve room for due items whose recording counts toward the limit
	// (design 4.1), e.g. BMCC notices while their status is undecided.
	for _, s := range p.slots {
		if s.Start.Before(p.cur) {
			continue
		}
		for _, r := range p.st.DueRules {
			if !r.Applies(s.Programme) || max(r.Hour, 1) != s.Hour {
				continue
			}
			if rec := p.st.Resolve(r.Item, s.Day); rec != nil && rec.Counts {
				p.load[s.Start.Unix()] += rec.DurationMS
			}
		}
	}
}

func (p *planner) count(a *model.Allotment, n int) {
	k := SlotKey{a.Programme, a.SlotStart.Unix()}
	s, ok := p.slotSet[k]
	day := clock.BroadcastDay(a.SlotStart)
	if ok {
		day = s.Day
	}
	p.load[a.SlotStart.Unix()] += n * p.dur(a.Deal, day)
	inc := func(m map[string]map[string]int, key string) {
		if m[key] == nil {
			m[key] = map[string]int{}
		}
		m[key][a.Deal] += n
	}
	if p.inSlot[k] == nil {
		p.inSlot[k] = map[string]int{}
	}
	p.inSlot[k][a.Deal] += n
	inc(p.perProg, dayProg(day, a.Programme))
	inc(p.perDay, day.String())
}

// eligible reports whether deal d may be placed in slot s at all (ignoring room).
func (p *planner) eligible(d *model.Deal, s Slot) bool {
	if !s.Sponsorship || !d.Active(s.Day) || !d.HourAllowed(clock.LocalHour(s.Start)) {
		return false
	}
	if len(d.AllowedProgrammes) > 0 && !model.MatchesProgramme(s.Programme, d.AllowedProgrammes) {
		return false
	}
	if len(d.ExcludedProgrammes) > 0 && model.MatchesProgramme(s.Programme, d.ExcludedProgrammes) {
		return false
	}
	return p.dur(d.ID, s.Day) > 0
}

// fits reports whether one more play of d fits in s.
func (p *planner) fits(d *model.Deal, s Slot) bool {
	if p.inSlot[s.Key()][d.ID] >= d.MaxPerHour {
		return false
	}
	if d.MaxPerProgramme > 0 && p.perProg[dayProg(s.Day, s.Programme.ID)][d.ID] >= d.MaxPerProgramme {
		return false
	}
	if !d.Counts {
		return true
	}
	limit := p.st.Settings.TargetCapMS
	if s.Start.Equal(p.cur) {
		limit = p.curCap // a late-planned current hour gets its share of the time left
	}
	return p.load[s.Start.Unix()]+p.dur(d.ID, s.Day) <= limit
}

func tiebreak(parts ...string) uint64 {
	h := sha256.New()
	for _, s := range parts {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return binary.BigEndian.Uint64(h.Sum(nil)[:8])
}

type score struct {
	inProg, onDay, load int
	tie                 uint64
}

func (a score) less(b score) bool {
	if a.inProg != b.inProg {
		return a.inProg < b.inProg
	}
	if a.onDay != b.onDay {
		return a.onDay < b.onDay
	}
	if a.load != b.load {
		return a.load < b.load
	}
	return a.tie < b.tie
}

func (p *planner) slotScore(d *model.Deal, s Slot, salt string) score {
	return score{
		inProg: p.perProg[dayProg(s.Day, s.Programme.ID)][d.ID],
		onDay:  p.perDay[s.Day.String()][d.ID],
		load:   p.load[s.Start.Unix()] / 30_000,
		tie:    tiebreak(salt, d.ID, s.Programme.ID, fmt.Sprint(s.Start.Unix())),
	}
}

func (p *planner) newAllotment(d *model.Deal, s Slot, week clock.Date, origin string) *model.Allotment {
	n := p.inSlot[s.Key()][d.ID]
	a := &model.Allotment{
		ID:           fmt.Sprintf("%s.%s.%d.%d", d.ID, s.Programme.ID, s.Start.Unix(), n+1),
		Deal:         d.ID,
		Programme:    s.Programme.ID,
		SlotStart:    s.Start,
		WaitingSince: s.Start,
		Week:         week,
		Origin:       origin,
		State:        "open",
	}
	p.all = append(p.all, a)
	p.count(a, +1)
	return a
}

// WeeklyNeed is how many plays deal d needs in broadcast week w (design 4.2),
// given the plays already collected (used for total-over-period deals).
func WeeklyNeed(st *model.Station, d *model.Deal, w clock.Date, plays []model.Play) int {
	return weeklyNeed(d, w, w, plays)
}

// WeeklyNeedFrom is WeeklyNeed counting only the days from `from` onward:
// the share planned when the system first plans a week part-way through.
func WeeklyNeedFrom(d *model.Deal, w, from clock.Date, plays []model.Play) int {
	return weeklyNeed(d, w, from, plays)
}

// weeklyNeed counts only the active days from `from` onward. A week the system
// first plans part-way through gets the share for the days left (design 4.2).
func weeklyNeed(d *model.Deal, w, from clock.Date, plays []model.Play) int {
	active, left := 0, 0
	for i := 0; i < 7; i++ {
		day := w.AddDays(i)
		if d.Active(day) {
			active++
			if !day.Before(from) {
				left++
			}
		}
	}
	if left == 0 {
		return 0
	}
	full := weeklyNeedFull(d, w, active, plays)
	if left == active {
		return full
	}
	return int(math.Round(float64(full) * float64(left) / float64(active)))
}

func weeklyNeedFull(d *model.Deal, w clock.Date, active int, plays []model.Play) int {
	switch {
	case len(d.EventDates) > 0:
		// Quota is per event, spread over each event's lead window.
		return int(math.Round(float64(d.Quota) * float64(active) / float64(d.LeadDays+1)))
	case d.QuotaKind == "total":
		before := 0
		ws := clock.WeekStart(w)
		for _, pl := range plays {
			if pl.Deal == d.ID && pl.OnAir && pl.Completed && pl.Started.Before(ws) {
				before++
			}
		}
		weeksLeft := 1
		if !d.End.IsZero() {
			weeksLeft = clock.WeekOf(d.End).DaysUntil(w)/-7 + 1
			if weeksLeft < 1 {
				weeksLeft = 1
			}
		}
		left := d.Quota - before
		if left <= 0 {
			return 0
		}
		return int(math.Ceil(float64(left) / float64(weeksLeft)))
	default:
		return int(math.Round(float64(d.Quota) * float64(active) / 7))
	}
}

// LateMinutes is the least time left in a never-planned current hour for it
// to be planned at all.
const LateMinutes = 15

// planWeek replaces the future planned allotments of week w (design 4.3, 4.4).
// The current hour and the past are never re-planned (except a current hour
// that was never planned; see Run).
func (p *planner) planWeek(w clock.Date) {
	end := w.AddDays(7)
	inWeek := func(day clock.Date) bool { return !day.Before(w) && day.Before(end) }

	// Drop future planned allotments of this week; they are re-placed below.
	kept := p.all[:0]
	for _, a := range p.all {
		if a.Week == w && a.Origin == "planned" && a.State == "open" && !a.SlotStart.Before(p.from) {
			continue
		}
		kept = append(kept, a)
	}
	p.all = kept
	p.index()

	var future []Slot
	for _, s := range p.slots {
		if inWeek(s.Day) && !s.Start.Before(p.from) {
			future = append(future, s)
		}
	}

	need := map[string]int{}
	for _, d := range p.st.Deals {
		known := false
		n := 0
		for _, a := range p.all {
			if a.Deal == d.ID && a.Week == w {
				known = true
				if a.Origin == "planned" {
					n-- // already placed in the current hour or the past (played or missed)
				}
			}
		}
		from := w
		if !known && clock.WeekStart(w).Before(p.from) {
			// First time this deal is planned for a week already under way:
			// only the days still ahead count.
			from = clock.BroadcastDay(p.from)
		}
		n += weeklyNeed(d, w, from, p.in.Plays)
		if n > 0 {
			need[d.ID] = n
		}
	}

	// Required programmes first (e.g. a sponsor on the show named after it).
	for _, d := range p.st.Deals {
		if need[d.ID] == 0 || len(d.RequiredProgrammes) == 0 {
			continue
		}
		for _, s := range future {
			if need[d.ID] == 0 {
				break
			}
			if !model.MatchesProgramme(s.Programme, d.RequiredProgrammes) || !p.eligible(d, s) {
				continue
			}
			if p.perProg[dayProg(s.Day, s.Programme.ID)][d.ID] > 0 || !p.fits(d, s) {
				continue
			}
			p.newAllotment(d, s, w, "planned")
			need[d.ID]--
		}
	}

	eligibleCount := map[string]int{}
	for _, d := range p.st.Deals {
		if need[d.ID] == 0 {
			continue
		}
		for _, s := range future {
			if p.eligible(d, s) {
				eligibleCount[d.ID]++
			}
		}
	}
	order := make([]*model.Deal, 0, len(need))
	for _, d := range p.st.Deals {
		if need[d.ID] > 0 {
			order = append(order, d)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Obligation.Rank() != b.Obligation.Rank() {
			return a.Obligation.Rank() < b.Obligation.Rank()
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		sa := float64(eligibleCount[a.ID]) / float64(need[a.ID])
		sb := float64(eligibleCount[b.ID]) / float64(need[b.ID])
		if sa != sb {
			return sa < sb
		}
		return a.ID < b.ID
	})

	stuck := map[string]bool{}
	for {
		progress := false
		for _, d := range order {
			if need[d.ID] == 0 || stuck[d.ID] {
				continue
			}
			var best *Slot
			var bestScore score
			for i := range future {
				s := future[i]
				if !p.eligible(d, s) || !p.fits(d, s) {
					continue
				}
				sc := p.slotScore(d, s, w.String())
				if best == nil || sc.less(bestScore) {
					best, bestScore = &future[i], sc
				}
			}
			if best == nil {
				stuck[d.ID] = true
				continue
			}
			p.newAllotment(d, *best, w, "planned")
			need[d.ID]--
			progress = true
		}
		if !progress {
			break
		}
	}
	for _, d := range order {
		if need[d.ID] > 0 {
			why, reason, hours := p.whyNot(d, future)
			p.short = append(p.short, Shortfall{Deal: d.ID, Week: w, Count: need[d.ID], Stage: "plan", Why: why, Reason: reason, Hours: hours})
		}
	}
}

// Shortfall kinds, so the pages can say what to do about each.
const (
	WhyDates      = "dates"      // the deal's dates or event window leave no sponsored hours
	WhyRecording  = "recording"  // no confirmed recording for the days it could play
	WhyProgrammes = "programmes" // its programme lists rule out every hour
	WhyHours      = "hours"      // its hour limit rules out every hour
	WhyLimits     = "limits"     // most-per-hour / most-per-programme reached
	WhyFull       = "full"       // every hour it may use is full
	WhyRecovery   = "recovery"   // a missed spot found no room within the recovery time
)

func (p *planner) whyNot(d *model.Deal, slots []Slot) (string, string, int) {
	open, withRec, progOK, hourOK, eligible := 0, 0, 0, 0, 0
	for _, s := range slots {
		if !s.Sponsorship || !d.Active(s.Day) {
			continue
		}
		open++
		if p.dur(d.ID, s.Day) == 0 {
			continue
		}
		withRec++
		inProg := (len(d.AllowedProgrammes) == 0 || model.MatchesProgramme(s.Programme, d.AllowedProgrammes)) &&
			!(len(d.ExcludedProgrammes) > 0 && model.MatchesProgramme(s.Programme, d.ExcludedProgrammes))
		inHour := d.HourAllowed(clock.LocalHour(s.Start))
		if inProg {
			progOK++
		}
		if inHour {
			hourOK++
		}
		if inProg && inHour {
			eligible++
		}
	}
	switch {
	case open == 0 && len(d.EventDates) > 0:
		return WhyDates, "no sponsored hours inside its event window this week", eligible
	case open == 0:
		return WhyDates, "no sponsored hours between its start and end dates this week", eligible
	case withRec == 0:
		return WhyRecording, "no confirmed recording it can use on those days", eligible
	case progOK == 0:
		return WhyProgrammes, "none of its allowed programmes has a sponsored hour this week", eligible
	case hourOK == 0:
		return WhyHours, fmt.Sprintf("no sponsored hours between %s this week", d.AllowedHours), eligible
	case eligible == 0:
		return WhyProgrammes, fmt.Sprintf("its programmes and its hours (%s) don't overlap this week", d.AllowedHours), eligible
	}
	for _, s := range slots {
		if p.eligible(d, s) && p.load[s.Start.Unix()]+p.dur(d.ID, s.Day) <= p.st.Settings.TargetCapMS {
			lim := fmt.Sprintf("%d per hour", d.MaxPerHour)
			if d.MaxPerProgramme > 0 {
				lim += fmt.Sprintf(", %d per programme", d.MaxPerProgramme)
			}
			return WhyLimits, fmt.Sprintf("its %d usable hours are used up at %s", eligible, lim), eligible
		}
	}
	return WhyFull, fmt.Sprintf("all %d hours it may use are full at the %d s working target", eligible, p.st.Settings.TargetCapMS/1000), eligible
}

// recover places a make-up allotment for each missed one, inside its deadline
// (design 4.4). Recovered spots keep the original waiting-since time, so breaks
// play them before ordinary spots of the same obligation.
func (p *planner) recover() {
	p.index()
	var missed []*model.Allotment
	for _, a := range p.all {
		if a.State == "missed" && !a.Recovered {
			missed = append(missed, a)
		}
	}
	sort.Slice(missed, func(i, j int) bool {
		if !missed[i].WaitingSince.Equal(missed[j].WaitingSince) {
			return missed[i].WaitingSince.Before(missed[j].WaitingSince)
		}
		return missed[i].ID < missed[j].ID
	})
	recovery := time.Duration(p.st.Settings.RecoveryHours) * time.Hour
	failed := map[string]int{}
	for _, a := range missed {
		d := p.st.Deal(a.Deal)
		if d == nil {
			a.Recovered = true
			continue
		}
		deadline := a.Deadline
		if deadline.IsZero() {
			deadline = clock.NextHour(a.SlotStart).Add(recovery)
		}
		var best *Slot
		for i := range p.slots {
			s := p.slots[i]
			if s.Start.Before(p.cur) || !s.Start.Before(deadline) {
				continue
			}
			// A recovery may run after the deal's own dates end, but only
			// within the recovery window, so check eligibility on its terms.
			if !p.recoveryEligible(d, s) || !p.fits(d, s) {
				continue
			}
			if best == nil {
				best = &p.slots[i]
				continue
			}
			// Earliest first; same hour: the programme not already carrying it.
			if s.Start.Before(best.Start) {
				best = &p.slots[i]
			}
		}
		if best == nil {
			if !p.now.Before(deadline) {
				a.Recovered = true
				a.Reason += "; not recovered before the deadline"
				failed[d.ID+"|"+a.Week.String()]++
			}
			continue
		}
		r := p.newAllotment(d, *best, a.Week, "recovered")
		r.WaitingSince = a.WaitingSince
		r.Parent = a.ID
		r.Deadline = deadline
		a.Recovered = true
	}
	keys := make([]string, 0, len(failed))
	for k := range failed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var deal, week string
		for i := range k {
			if k[i] == '|' {
				deal, week = k[:i], k[i+1:]
			}
		}
		wd, _ := clock.ParseDate(week)
		p.short = append(p.short, Shortfall{Deal: deal, Week: wd, Count: failed[k], Stage: "recovery", Why: WhyRecovery,
			Reason: fmt.Sprintf("no room to make up the spot within %d hours", p.st.Settings.RecoveryHours)})
	}
}

func (p *planner) recoveryEligible(d *model.Deal, s Slot) bool {
	if !s.Sponsorship || d.Status != "active" || !d.HourAllowed(clock.LocalHour(s.Start)) {
		return false
	}
	if len(d.AllowedProgrammes) > 0 && !model.MatchesProgramme(s.Programme, d.AllowedProgrammes) {
		return false
	}
	if len(d.ExcludedProgrammes) > 0 && model.MatchesProgramme(s.Programme, d.ExcludedProgrammes) {
		return false
	}
	// Event promotions can't be made up after the event itself.
	if len(d.EventDates) > 0 && !d.Active(s.Day) {
		return false
	}
	return p.dur(d.ID, s.Day) > 0
}
