package breaks

import (
	"sort"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// Resolve finds the recording a due rule refers to on broadcast day d.
func Resolve(st *model.Station, item string, d clock.Date) *model.Recording {
	return st.Resolve(item, d)
}

// RulesFor returns the due rules that apply to programme p, plus any items
// carried forward into it.
func RulesFor(st *model.Station, p *model.Programme, carried []*model.DueRule) []*model.DueRule {
	var out []*model.DueRule
	seen := map[string]bool{}
	for _, r := range st.DueRules {
		if !r.Applies(p) {
			continue
		}
		out = append(out, r)
		seen[r.Item] = true
	}
	for _, c := range carried {
		if seen[c.Item] || seen[ackFamily(st, c.Item, seen)] {
			continue // never two Acknowledgements in one programme (design 5.1a)
		}
		cc := *c
		cc.Strength = model.Opener
		out = append(out, &cc)
		seen[c.Item] = true
	}
	return out
}

// ackFamily returns a key already present in seen if item is an
// Acknowledgement/Welcome alternative to one the programme carries.
func ackFamily(st *model.Station, item string, seen map[string]bool) string {
	r := st.Recording(item)
	if r == nil || r.Group == "" {
		return ""
	}
	for _, o := range st.Group(r.Group) {
		if seen[o.ID] {
			return o.ID
		}
	}
	return ""
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Pending lists due items still to play in a programme occurrence, given the
// programme's current hour (1-based) and what has already been played in it
// by either studio (recording IDs and group codes).
func Pending(st *model.Station, rules []*model.DueRule, hour int, day clock.Date, played map[string]bool) []Due {
	var out []Due
	for _, r := range rules {
		if r.Hour > hour {
			continue
		}
		rec := Resolve(st, r.Item, day)
		if played[r.Item] || (rec != nil && (played[rec.ID] || (rec.Group != "" && played[rec.Group]))) {
			continue
		}
		out = append(out, Due{Rule: r, Recording: rec})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Rule.Strength < out[j].Rule.Strength })
	return out
}

// PromoHistory is what promo choice needs to know about recent plays.
type PromoHistory struct {
	LastPlayed map[string]time.Time // recording -> last play, either studio
	PlaysWeek  map[string]int       // recording -> plays this broadcast week
	NextAiring map[string]time.Time // programme -> next start
}

// ChoosePromos returns the promo candidates for a break in best-first order
// (R4f): never the programme on air, nothing inside the repeat gap, then
// fewest plays this week, featured weight, and soonest-airing programme
// within the look-ahead window.
func ChoosePromos(st *model.Station, onAir *model.Programme, now time.Time, h PromoHistory) []*model.Recording {
	day := clock.BroadcastDay(now)
	gap := time.Duration(st.Settings.PromoRepeatGapMin) * time.Minute
	look := now.Add(time.Duration(st.Settings.PromoLookaheadDay) * 24 * time.Hour)
	type cand struct {
		r     *model.Recording
		plays int
		feat  float64
		next  time.Time
	}
	var cs []cand
	for _, r := range st.Recordings {
		if r.Kind != model.KindProgrammePromo || !r.Usable(day) || r.Programme == onAir.ID {
			continue
		}
		// Never promote a show that has ended (or no longer exists), even a
		// featured promo, which may otherwise play between airings.
		if p := st.Programme(r.Programme); p == nil || !p.ActiveTo.IsZero() && p.ActiveTo.Before(day) {
			continue
		}
		if t, ok := h.LastPlayed[r.ID]; ok && gap > 0 && now.Sub(t) < gap {
			continue
		}
		next, ok := h.NextAiring[r.Programme]
		if !ok || next.After(look) {
			// Promote only shows airing within the look-ahead window,
			// unless the promo is featured.
			if r.Featured <= 0 {
				continue
			}
			next = look
		}
		cs = append(cs, cand{r, h.PlaysWeek[r.ID], r.Featured, next})
	}
	sort.Slice(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		ea := float64(a.plays) / (1 + a.feat)
		eb := float64(b.plays) / (1 + b.feat)
		if ea != eb {
			return ea < eb
		}
		if !a.next.Equal(b.next) {
			return a.next.Before(b.next)
		}
		return a.r.ID < b.r.ID
	})
	out := make([]*model.Recording, len(cs))
	for i, c := range cs {
		out[i] = c.r
	}
	return out
}

// StationIDs lists the station IDs a break may open with on broadcast day d:
// recordings management has marked "use in breaks", approved, valid today
// and short enough. Least played first, so they rotate (uses counts plays).
func StationIDs(st *model.Station, d clock.Date, uses map[string]int) []*model.Recording {
	var out []*model.Recording
	for _, r := range st.Recordings {
		if r.BreakID && !r.Counts && r.Kind == model.KindStationID && r.Usable(d) && r.DurationMS > 0 && r.DurationMS <= MaxStationIDMS {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if uses[out[i].ID] != uses[out[j].ID] {
			return uses[out[i].ID] < uses[out[j].ID]
		}
		return out[i].ID < out[j].ID
	})
	return out
}
