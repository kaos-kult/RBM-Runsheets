// Package breaks builds one break from what is left to play this hour (design section 5).
// It is a pure function: the player, the simulator and the tests all call it.
package breaks

import (
	"sort"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// Group is an item's place in the on-air order (design 5.1 step 5, R4g).
type Group int

const (
	GShowStart Group = iota // content warning, Codes of Practice not yet played
	GOpener                 // Acknowledgement / Welcome to Country
	GStationID              // a station ID, opening the break
	GNotice                 // CNB, BMCC
	GSponsor                // counted sponsorship, one unbroken run
	GPromo                  // promos for other programmes
	GOwnID                  // the show's own ID, last, leading back into the show
)

func (g Group) String() string {
	return [...]string{"show start", "opener", "station ID", "notice", "sponsor", "promo", "own ID"}[g]
}

// MaxStationIDMS is the longest recording used as a station ID in a break.
// Longer station items (e.g. a 90-second membership appeal) stay on the buttons.
const MaxStationIDMS = 20_000

// Item is one entry in a break.
type Item struct {
	Group     Group
	Recording *model.Recording
	Allotment string
	Deal      string
	Counted   bool
	OffsetMS  int // expected start, from the start of the break
}

// LeftToPlay is an open allotment for the current slot: sponsorship still
// to play this hour.
type LeftToPlay struct {
	Allotment *model.Allotment
	Deal      *model.Deal
}

// Due is an uncounted item due in this programme (design 5.1a).
type Due struct {
	Rule      *model.DueRule
	Recording *model.Recording // nil if no valid recording exists
}

// Request is everything the builder needs. The caller is responsible for
// removing allotments already filled by this studio or the other one.
type Request struct {
	St         *model.Station
	Start      time.Time // when the break would start
	LengthMS   int       // slider value; 0 = the default length
	Mode       model.PromoMode
	Day        clock.Date
	LeftToPlay []LeftToPlay
	Uses       map[string]int     // plays per recording, for rotation
	CountedMS  map[time.Time]int  // counted ms already aired per clock hour (both studios)
	Due        []Due              // pending show-start items, openers and notices
	FirstBreak bool               // openers go in the programme's first break
	OwnIDs     []*model.Recording // the show's own IDs, best first
	StationIDs []*model.Recording // station IDs marked for breaks, best first (see StationIDs)
	Promos     []*model.Recording // promos for other programmes, best first, already filtered
	// PromosThisHour is how many promos for other programmes have already
	// aired this clock hour (both studios, breaks or buttons).
	PromosThisHour int
}

// Leftover is sponsorship left to play, or a due item, that didn't go in, and why.
type Leftover struct {
	Allotment string
	Deal      string
	Title     string
	Reason    string
}

const (
	ReasonLength      = "beyond the length you chose"
	ReasonLimit       = "over the hour's sponsorship limit"
	ReasonNoAudio     = "no valid recording"
	ReasonNoticeAlone = "in your next break: the notice plays on its own"
	ReasonOwnBreak    = "plays on its own, in a break of its own"
)

// Result is a built break.
type Result struct {
	Items       []Item
	LengthMS    int // the length actually used for the slider
	TotalMS     int
	CountedMS   int
	HourCounted map[time.Time]int // counted ms per clock hour after this break
	LeftOut     []Leftover
	MinMS       int
	DefaultMS   int
	// NoticeOnly: this break is a notice (CNB, BMCC) on its own, with
	// nothing before or after it (decided 19 Dec 2026); its length is fixed.
	NoticeOnly bool
}

// Build builds a break. It never lets counted sponsorship exceed the working
// target in any clock hour, and independently never the 300 s legal limit.
func Build(r Request) Result {
	set := r.St.Settings
	mandatory := 0
	for _, d := range r.Due {
		if d.Recording != nil && (d.Rule.Strength == model.ShowStart || (d.Rule.Strength == model.Opener && r.FirstBreak)) {
			mandatory += d.Recording.DurationMS
		}
	}
	// Notices play on their own (decided 19 Dec 2026, management's wish):
	// once anything that must open the show has played, the next break is
	// the notice alone, and sponsors wait for the break after.
	if mandatory == 0 {
		if res, ok := noticeBreak(r); ok {
			return res
		}
	}
	minMS := max(set.SliderMinMS, mandatory)
	def := selectItems(r, set.SliderMaxMS, false)
	defMS := clamp(suggested(r, def), minMS, set.SliderMaxMS)

	L := r.LengthMS
	if L == 0 {
		L = defMS
	}
	L = clamp(L, minMS, set.SliderMaxMS)
	sel := selectItems(r, L, r.Mode == model.Automatic)
	items := order(sel.items, r.St)

	// Settle hour boundaries: drop the last counted item until every clock
	// hour the break touches stays within the working target (design 5.1).
	for {
		hc, ok := hourTotals(r, items, set.TargetCapMS)
		if ok {
			res := Result{Items: items, LengthMS: L, HourCounted: hc, LeftOut: sel.leftOut, MinMS: minMS, DefaultMS: defMS}
			for _, it := range items {
				res.TotalMS += it.Recording.DurationMS
				if it.Counted {
					res.CountedMS += it.Recording.DurationMS
				}
			}
			return hardGuard(r, res)
		}
		items, sel.leftOut = dropLastCounted(items, sel.leftOut, ReasonLimit)
	}
}

// BreaksLeft is how many breaks the presenter is encouraged to take in the
// rest of the clock hour: one every BreakEveryMin minutes, and at least one.
func BreaksLeft(r Request) int {
	every := r.St.Settings.BreakEveryMin
	if every <= 0 || r.Start.IsZero() {
		return 1
	}
	left := clock.NextHour(clock.HourStart(r.Start)).Sub(r.Start)
	n := int((left + time.Duration(every)*time.Minute - time.Minute) / (time.Duration(every) * time.Minute))
	return max(n, 1)
}

// suggested is the length the slider starts at. Rather than everything left
// this hour in one long break, it is this break's share: what's left
// (sponsors and required promos) divided between the breaks still to
// come this hour, rounded up to whole items, plus anything that must go in
// now (show-start items, openers) and the IDs that frame every break. Late in
// the hour it becomes everything left, so nothing is stranded.
func suggested(r Request, all selection) int {
	n := BreaksLeft(r)
	if n <= 1 {
		return all.total
	}
	share := 0
	for _, it := range all.items {
		switch it.Group {
		case GSponsor, GNotice, GPromo:
			share += it.Recording.DurationMS
		}
	}
	share = (share + n - 1) / n
	got, total := 0, 0
	for _, it := range all.items {
		switch it.Group {
		case GSponsor, GNotice, GPromo:
			if got >= share {
				continue
			}
			got += it.Recording.DurationMS
		}
		total += it.Recording.DurationMS
	}
	return total
}

// noticeBreak is a break of the first due notice alone, if one can play now
// within the hour's limit (a BMCC notice may count while undecided).
func noticeBreak(r Request) (Result, bool) {
	for _, d := range r.Due {
		if d.Rule.Strength != model.Notice || d.Recording == nil {
			continue
		}
		items := []Item{{Group: GNotice, Recording: d.Recording, Counted: d.Recording.Counts}}
		hc, ok := hourTotals(r, items, r.St.Settings.TargetCapMS)
		if !ok {
			continue
		}
		ms := d.Recording.DurationMS
		res := Result{Items: items, LengthMS: ms, TotalMS: ms, HourCounted: hc, MinMS: ms, DefaultMS: ms, NoticeOnly: true}
		if d.Recording.Counts {
			res.CountedMS = ms
		}
		for _, o := range r.LeftToPlay {
			res.LeftOut = append(res.LeftOut, Leftover{Allotment: o.Allotment.ID, Deal: o.Deal.ID, Title: o.Deal.Sponsor, Reason: ReasonNoticeAlone})
		}
		return res, true
	}
	return Result{}, false
}

type selection struct {
	items   []Item
	leftOut []Leftover
	total   int
}

func selectItems(r Request, L int, promos bool) selection {
	var s selection
	hour := clock.HourStart(r.Start)
	budget := r.St.Settings.TargetCapMS - r.CountedMS[hour]
	counted := 0
	add := func(it Item) {
		it.Counted = it.Recording.Counts
		s.items = append(s.items, it)
		s.total += it.Recording.DurationMS
		if it.Counted {
			counted += it.Recording.DurationMS
		}
	}
	// A due item whose recording counts (e.g. BMCC notices while their status
	// is undecided) must fit the hour's limit like any sponsorship.
	overLimit := func(rec *model.Recording) bool { return rec.Counts && counted+rec.DurationMS > budget }
	// 1. Show-start items and (in the first break) openers: always in, limit permitting.
	for _, d := range r.Due {
		if d.Recording == nil {
			s.leftOut = append(s.leftOut, Leftover{Title: d.Rule.Item, Reason: ReasonNoAudio})
			continue
		}
		g := GShowStart
		switch {
		case d.Rule.Strength == model.ShowStart:
		case d.Rule.Strength == model.Opener && r.FirstBreak:
			g = GOpener
		default:
			continue
		}
		if overLimit(d.Recording) {
			s.leftOut = append(s.leftOut, Leftover{Title: d.Recording.Title, Reason: ReasonLimit})
			continue
		}
		add(Item{Group: g, Recording: d.Recording})
	}
	// 2. Sponsorship left to play: obligation first, then longest waiting.
	left := append([]LeftToPlay(nil), r.LeftToPlay...)
	sort.SliceStable(left, func(i, j int) bool {
		a, b := left[i], left[j]
		if a.Deal.Obligation.Rank() != b.Deal.Obligation.Rank() {
			return a.Deal.Obligation.Rank() < b.Deal.Obligation.Rank()
		}
		if !a.Allotment.WaitingSince.Equal(b.Allotment.WaitingSince) {
			return a.Allotment.WaitingSince.Before(b.Allotment.WaitingSince)
		}
		return a.Allotment.ID < b.Allotment.ID
	})
	uses := map[string]int{}
	for k, v := range r.Uses {
		uses[k] = v
	}
	for _, o := range left {
		rec := pickRecording(r.St, o.Deal, r.Day, uses)
		lo := Leftover{Allotment: o.Allotment.ID, Deal: o.Deal.ID}
		if rec == nil {
			lo.Reason = ReasonNoAudio
			s.leftOut = append(s.leftOut, lo)
			continue
		}
		lo.Title = rec.Title
		if overLimit(rec) {
			lo.Reason = ReasonLimit
			s.leftOut = append(s.leftOut, lo)
			continue
		}
		if s.total+rec.DurationMS > L {
			lo.Reason = ReasonLength
			s.leftOut = append(s.leftOut, lo)
			continue
		}
		uses[rec.ID]++
		add(Item{Group: GSponsor, Recording: rec, Allotment: o.Allotment.ID, Deal: o.Deal.ID})
	}
	// 3. Notices never go in an ordinary break: they play on their own, in
	// a break of their own (see noticeBreak). Say so on the preview.
	for _, d := range r.Due {
		if d.Rule.Strength == model.Notice && d.Recording != nil {
			s.leftOut = append(s.leftOut, Leftover{Title: d.Recording.Title, Reason: ReasonOwnBreak})
		}
	}
	// 4. The hour's required promos for other programmes, in both modes
	// (decided 1 Dec 2026). Promos already played this hour, from a break or
	// a button, count toward the minimum. They come after sponsors and
	// notices, before IDs, when the length is short.
	used := map[string]bool{}
	var chosen []int // promo positions; the last may be swapped to fit the length better
	required := r.St.Settings.PromoMinPerHour - r.PromosThisHour
	for _, p := range r.Promos {
		if required <= 0 {
			break
		}
		if s.total+p.DurationMS > L {
			continue
		}
		used[p.ID] = true
		required--
		chosen = append(chosen, len(s.items))
		add(Item{Group: GPromo, Recording: p})
	}
	if required > 0 && len(r.Promos) > 0 {
		s.leftOut = append(s.leftOut, Leftover{Title: "Promo for another programme", Reason: ReasonLength})
	}
	// 5. Automatic mode: the show's own ID, which closes every break and leads
	// back into the show, then a station ID to open it. Both are in the
	// default length, even when promos are off, and both come before promos
	// when the length is short.
	if r.Mode == model.Automatic {
		if len(r.OwnIDs) > 0 && s.total+r.OwnIDs[0].DurationMS <= L {
			add(Item{Group: GOwnID, Recording: r.OwnIDs[0]})
		}
		for _, id := range r.StationIDs {
			if id.DurationMS <= MaxStationIDMS && s.total+id.DurationMS <= L {
				add(Item{Group: GStationID, Recording: id})
				break
			}
		}
	}
	if !promos {
		return s
	}
	// 6. Automatic mode: more promos for other programmes, to fill the chosen length.
	for _, p := range r.Promos {
		if used[p.ID] || s.total+p.DurationMS > L {
			continue
		}
		used[p.ID] = true
		chosen = append(chosen, len(s.items))
		add(Item{Group: GPromo, Recording: p})
	}
	// Snap: swap the last promo for a longer unused one if that gets closer to L.
	if n := len(chosen); n > 0 {
		last := chosen[n-1]
		gap := L - s.total
		cur := s.items[last].Recording
		var best *model.Recording
		for _, p := range r.Promos {
			if used[p.ID] || p.DurationMS <= cur.DurationMS || p.DurationMS > cur.DurationMS+gap {
				continue
			}
			if best == nil || p.DurationMS > best.DurationMS {
				best = p
			}
		}
		if best != nil {
			s.total += best.DurationMS - cur.DurationMS
			s.items[last].Recording = best
		}
	}
	return s
}

// pickRecording rotates a deal's versions by weight and use (R23), choosing
// the right date variant for event promotions.
func pickRecording(st *model.Station, d *model.Deal, day clock.Date, uses map[string]int) *model.Recording {
	var best *model.Recording
	var bestScore float64
	for _, rec := range st.Group(d.ID) {
		if !rec.Usable(day) || !VariantFits(rec, d, day) {
			continue
		}
		sc := float64(uses[rec.ID]) / rec.Weight
		if best == nil || sc < bestScore || (sc == bestScore && rec.ID < best.ID) {
			best, bestScore = rec, sc
		}
	}
	return best
}

// VariantFits reports whether a date-variant recording suits broadcast day d.
func VariantFits(rec *model.Recording, d *model.Deal, day clock.Date) bool {
	if rec.Variant == "" || len(d.EventDates) == 0 {
		return true
	}
	next := -1
	for _, e := range d.EventDates {
		if n := day.DaysUntil(e); n >= 0 && (next < 0 || n < next) {
			next = n
		}
	}
	switch rec.Variant {
	case "event_day":
		return next == 0
	case "day_before":
		return next == 1
	case "event_week":
		return next >= 2
	}
	return true
}

// order arranges items in on-air order, keeping competitors apart.
func order(items []Item, st *model.Station) []Item {
	sort.SliceStable(items, func(i, j int) bool { return items[i].Group < items[j].Group })
	// Separate sponsors from the same competitor group where possible.
	var sp []Item
	first := -1
	for i, it := range items {
		if it.Group == GSponsor {
			if first < 0 {
				first = i
			}
			sp = append(sp, it)
		}
	}
	if len(sp) > 2 {
		group := func(it Item) string {
			if d := st.Deal(it.Deal); d != nil {
				return d.CompetitorGroup
			}
			return ""
		}
		out := []Item{}
		rest := sp
		for len(rest) > 0 {
			pick := 0
			if len(out) > 0 {
				prev := group(out[len(out)-1])
				for i, it := range rest {
					if g := group(it); g == "" || g != prev {
						pick = i
						break
					}
				}
			}
			out = append(out, rest[pick])
			rest = append(append([]Item{}, rest[:pick]...), rest[pick+1:]...)
		}
		copy(items[first:first+len(out)], out)
	}
	off := 0
	for i := range items {
		items[i].OffsetMS = off
		off += items[i].Recording.DurationMS
	}
	return items
}

// hourTotals adds the break's counted seconds to each clock hour by expected
// air time, splitting items that cross the hour (design 5.1).
func hourTotals(r Request, items []Item, capMS int) (map[time.Time]int, bool) {
	out := map[time.Time]int{}
	for h, v := range r.CountedMS {
		out[h] = v
	}
	added := map[time.Time]bool{}
	for _, it := range items {
		if !it.Counted {
			continue
		}
		p := model.Play{Counted: true, OnAir: true,
			Started: r.Start.Add(time.Duration(it.OffsetMS) * time.Millisecond), PlayedMS: it.Recording.DurationMS}
		for h, ms := range p.CountedByHour() {
			out[h] += ms
			added[h] = true
		}
	}
	for h := range added {
		if out[h] > capMS {
			return out, false
		}
	}
	return out, true
}

func dropLastCounted(items []Item, leftOut []Leftover, reason string) ([]Item, []Leftover) {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Counted {
			it := items[i]
			leftOut = append(leftOut, Leftover{Allotment: it.Allotment, Deal: it.Deal, Title: it.Recording.Title, Reason: reason})
			items = append(items[:i:i], items[i+1:]...)
			off := 0
			for j := range items {
				items[j].OffsetMS = off
				off += items[j].Recording.DurationMS
			}
			return items, leftOut
		}
	}
	return items, leftOut
}

// hardGuard is the independent check against the legal limit (R29). It does
// not trust anything above: if somehow an hour would exceed 300 s, counted
// items are removed until it doesn't.
func hardGuard(r Request, res Result) Result {
	for {
		if hc, ok := hourTotals(r, res.Items, model.HardCapMS); ok {
			res.HourCounted = hc
			return res
		}
		res.Items, res.LeftOut = dropLastCounted(res.Items, res.LeftOut, ReasonLimit)
		res.TotalMS, res.CountedMS = 0, 0
		for _, it := range res.Items {
			res.TotalMS += it.Recording.DurationMS
			if it.Counted {
				res.CountedMS += it.Recording.DurationMS
			}
		}
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if hi >= lo && v > hi {
		return hi
	}
	return v
}
