package breaks

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

func station(t testing.TB, deals []*model.Deal, recs []*model.Recording, rules []*model.DueRule) *model.Station {
	st := &model.Station{
		Programmes: []*model.Programme{{ID: "P1", Name: "Test Show", Weekday: "Monday", Start: "09:00", End: "11:00", Sponsorship: true}},
		Deals:      deals, Recordings: recs, DueRules: rules,
	}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	return st
}

func deal(id string, ob model.Obligation, group string) *model.Deal {
	return &model.Deal{ID: id, Sponsor: id, Obligation: ob, Quota: 10, Status: "active", Counts: true, CompetitorGroup: group}
}

func rec(id, group string, kind model.Kind, ms int) *model.Recording {
	return &model.Recording{ID: id, Group: group, Kind: kind, Title: id, DurationMS: ms, Status: "approved", Counts: kind == model.KindSponsorship}
}

var day = clock.D(2026, time.November, 30) // a Monday

func leftToPlay(st *model.Station, id, dealID string, since time.Time) LeftToPlay {
	return LeftToPlay{Allotment: &model.Allotment{ID: id, Deal: dealID, WaitingSince: since}, Deal: st.Deal(dealID)}
}

func TestContractedBeforeRecoveredFiller(t *testing.T) {
	st := station(t,
		[]*model.Deal{deal("C", model.Contracted, ""), deal("F", model.Filler, "")},
		[]*model.Recording{rec("c1", "C", model.KindSponsorship, 60_000), rec("f1", "F", model.KindSponsorship, 60_000)}, nil)
	start := clock.At(day, 9*60+10)
	r := Build(Request{St: st, Start: start, Day: day, LengthMS: 60_000, Mode: model.Manual,
		LeftToPlay: []LeftToPlay{
			leftToPlay(st, "f-recovered", "F", start.Add(-30*time.Hour)), // much older, but Filler
			leftToPlay(st, "c-now", "C", start),
		}})
	if len(r.Items) != 1 || r.Items[0].Allotment != "c-now" {
		t.Fatalf("want only the Contracted spot, got %+v", r.Items)
	}
}

func TestHourLimitAndCrossing(t *testing.T) {
	st := station(t, []*model.Deal{deal("A", model.Target, ""), deal("B", model.Target, "")},
		[]*model.Recording{rec("a", "A", model.KindSponsorship, 50_000), rec("b", "B", model.KindSponsorship, 50_000)}, nil)
	// Break starts at 9:59:20; 9am already has 240 s counted, 10am has 250 s.
	start := clock.At(day, 9*60+59).Add(20 * time.Second)
	h9, h10 := clock.HourStart(start), clock.NextHour(clock.HourStart(start))
	r := Build(Request{St: st, Start: start, Day: day, LengthMS: 300_000, Mode: model.Manual,
		CountedMS:  map[time.Time]int{h9: 240_000, h10: 250_000},
		LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start), leftToPlay(st, "b1", "B", start)}})
	// Spot a: 40 s in 9am (280 > 270), so it can't go in at all under the target.
	for h, v := range r.HourCounted {
		if v > st.Settings.TargetCapMS && v != map[time.Time]int{h9: 240_000, h10: 250_000}[h] {
			t.Fatalf("hour %v over target: %d", h, v)
		}
	}
	if r.CountedMS != 0 {
		t.Fatalf("nothing counted should fit, got %d ms: %+v", r.CountedMS, r.Items)
	}
}

func TestCrossingSplitsSeconds(t *testing.T) {
	st := station(t, []*model.Deal{deal("A", model.Target, "")},
		[]*model.Recording{rec("a", "A", model.KindSponsorship, 60_000)}, nil)
	start := clock.At(day, 9*60+59).Add(30 * time.Second) // 30 s before 10am
	h9, h10 := clock.HourStart(start), clock.NextHour(clock.HourStart(start))
	r := Build(Request{St: st, Start: start, Day: day, LengthMS: 60_000, Mode: model.Manual,
		CountedMS:  map[time.Time]int{h9: 100_000, h10: 0},
		LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start)}})
	if r.HourCounted[h9] != 130_000 || r.HourCounted[h10] != 30_000 {
		t.Fatalf("want 130 s / 30 s split, got %d / %d", r.HourCounted[h9], r.HourCounted[h10])
	}
}

func TestShowStartAndOpenersAlwaysIn(t *testing.T) {
	recs := []*model.Recording{
		rec("cw", "", model.KindSafety, 20_000), rec("ack", "ACK", model.KindStationID, 12_000),
		rec("cnb", "CNB", model.KindCommunity, 125_000), rec("a", "A", model.KindSponsorship, 40_000),
	}
	rules := []*model.DueRule{
		{ID: "r1", Item: "cw", Strength: model.ShowStart}, {ID: "r2", Item: "ACK", Strength: model.Opener},
		{ID: "r3", Item: "CNB", Strength: model.Notice, Hour: 1},
	}
	st := station(t, []*model.Deal{deal("A", model.Target, "")}, recs, rules)
	start := clock.At(day, 9*60+5)
	due := Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{})
	r := Build(Request{St: st, Start: start, Day: day, LengthMS: 30_000, Mode: model.Manual, FirstBreak: true,
		Due: due, LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start)}})
	if r.MinMS != 32_000 || r.LengthMS != 32_000 {
		t.Fatalf("min length should rise to the openers (32 s), got min %d length %d", r.MinMS, r.LengthMS)
	}
	if len(r.Items) != 2 || r.Items[0].Recording.ID != "cw" || r.Items[1].Recording.ID != "ack" {
		t.Fatalf("want content warning then acknowledgement, got %+v", r.Items)
	}
	var cnbLeft bool
	for _, l := range r.LeftOut {
		cnbLeft = cnbLeft || (l.Title == "cnb" && l.Reason == ReasonOwnBreak)
	}
	if !cnbLeft {
		t.Fatalf("CNB should be reported as playing in a break of its own: %+v", r.LeftOut)
	}
	// Default length: the openers and the sponsor (notices play on their own).
	if r.DefaultMS != 20_000+12_000+40_000 {
		t.Fatalf("default length %d", r.DefaultMS)
	}
}

func TestOrderAndPromos(t *testing.T) {
	recs := []*model.Recording{
		rec("a", "A", model.KindSponsorship, 40_000), rec("b", "B", model.KindSponsorship, 40_000),
		rec("c", "C", model.KindSponsorship, 40_000),
		rec("cnb", "CNB", model.KindCommunity, 60_000), rec("own", "", model.KindProgrammeID, 10_000),
		rec("p1", "", model.KindProgrammePromo, 30_000), rec("p2", "", model.KindProgrammePromo, 25_000),
		rec("p3", "", model.KindProgrammePromo, 45_000),
	}
	st := station(t, []*model.Deal{deal("A", model.Target, "hw"), deal("B", model.Target, "hw"), deal("C", model.Target, "")},
		recs, []*model.DueRule{{ID: "n", Item: "CNB", Strength: model.Notice}})
	start := clock.At(day, 9*60+20)
	due := Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{})
	_ = due // the CNB plays on its own (see TestNoticePlaysAlone)
	req := Request{St: st, Start: start, Day: day, LengthMS: 240_000, Mode: model.Automatic,
		OwnIDs:     []*model.Recording{st.Recording("own")},
		Promos:     []*model.Recording{st.Recording("p1"), st.Recording("p2"), st.Recording("p3")},
		LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start), leftToPlay(st, "b1", "B", start), leftToPlay(st, "c1", "C", start)}}
	r := Build(req)
	var groups []Group
	var spDeals []string
	for _, it := range r.Items {
		groups = append(groups, it.Group)
		if it.Group == GSponsor {
			spDeals = append(spDeals, it.Deal)
		}
	}
	for i := 1; i < len(groups); i++ {
		if groups[i] < groups[i-1] {
			t.Fatalf("items out of on-air order: %v", groups)
		}
	}
	if len(spDeals) != 3 || spDeals[1] != "C" {
		t.Fatalf("competitors A and B should be separated by C, got %v", spDeals)
	}
	if r.TotalMS > 240_000 {
		t.Fatalf("break %d ms longer than chosen 240 s", r.TotalMS)
	}
	// 120 s of sponsors, the hour's promo p1 (30) and the own ID (10) = 160 s;
	// then p2 (25) and p3 (45) fill to 230 s, and nothing longer fits the last 10 s.
	if r.TotalMS != 230_000 {
		t.Fatalf("want 230 s, got %d: %+v", r.TotalMS, r.Items)
	}
	// Manual: no IDs, and only the hour's required promo (one by default).
	req.Mode = model.Manual
	r = Build(req)
	promos := 0
	for _, it := range r.Items {
		if it.Group == GOwnID || it.Group == GStationID {
			t.Fatalf("manual mode must not add IDs: %+v", it)
		}
		if it.Group == GPromo {
			promos++
		}
	}
	if promos != 1 {
		t.Fatalf("manual mode should still play the hour's one required promo, got %d", promos)
	}
	// Once a promo has aired this hour (say from a button), manual adds none.
	req.PromosThisHour = 1
	for _, it := range Build(req).Items {
		if it.Group == GPromo {
			t.Fatal("the hour's promo has already aired; manual mode adds no more")
		}
	}
}

// TestRequiredPromoBeforeIDs: when the break is short, the hour's required
// promo gets in before the station and show IDs.
func TestRequiredPromoBeforeIDs(t *testing.T) {
	recs := []*model.Recording{
		rec("a", "A", model.KindSponsorship, 40_000), rec("own", "", model.KindProgrammeID, 8_000),
		rec("sid", "", model.KindStationID, 6_000), rec("p1", "", model.KindProgrammePromo, 30_000),
	}
	st := station(t, []*model.Deal{deal("A", model.Target, "")}, recs, nil)
	start := clock.At(day, 9*60+20)
	req := Request{St: st, Start: start, Day: day, LengthMS: 75_000, Mode: model.Automatic,
		OwnIDs: []*model.Recording{st.Recording("own")}, StationIDs: []*model.Recording{st.Recording("sid")},
		Promos: []*model.Recording{st.Recording("p1")}, LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start)}}
	var ids []string
	for _, it := range Build(req).Items {
		ids = append(ids, it.Recording.ID)
	}
	// 75 s: sponsor 40 + promo 30 = 70; the 6 s station ID and 8 s own ID don't fit.
	if got := fmt.Sprint(ids); got != "[a p1]" {
		t.Fatalf("want the sponsor and the required promo; got %s", got)
	}
}

// TestIDsBracketTheBreak: in Automatic, a station ID opens the break (after
// openers) and the show's own ID closes it, in every break; both get in
// before promos when the length is short.
func TestIDsBracketTheBreak(t *testing.T) {
	recs := []*model.Recording{
		rec("a", "A", model.KindSponsorship, 40_000),
		rec("ack", "ACK", model.KindStationID, 11_000), rec("own", "", model.KindProgrammeID, 8_000),
		rec("sid", "", model.KindStationID, 6_000), rec("p1", "", model.KindProgrammePromo, 30_000),
	}
	st := station(t, []*model.Deal{deal("A", model.Target, "")}, recs,
		[]*model.DueRule{{ID: "o", Item: "ack", Strength: model.Opener}})
	start := clock.At(day, 9*60+20)
	due := Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{})
	req := Request{St: st, Start: start, Day: day, LengthMS: 120_000, Mode: model.Automatic, Due: due, FirstBreak: true,
		OwnIDs: []*model.Recording{st.Recording("own")}, StationIDs: []*model.Recording{st.Recording("sid")},
		Promos: []*model.Recording{st.Recording("p1")}, LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start)}}
	order := func(r Result) (ids []string) {
		for _, it := range r.Items {
			ids = append(ids, it.Recording.ID)
		}
		return ids
	}
	if got := fmt.Sprint(order(Build(req))); got != "[ack sid a p1 own]" {
		t.Fatalf("want opener, station ID, sponsor, promo, own ID; got %s", got)
	}
	// A later break in the same hour still opens and closes with IDs.
	req.FirstBreak, req.Start = false, start.Add(20*time.Minute)
	if got := fmt.Sprint(order(Build(req))); got != "[sid a p1 own]" {
		t.Fatalf("later break: got %s", got)
	}
	// Short break: the IDs get in before the promo does.
	req.LengthMS = 54_000
	if got := fmt.Sprint(order(Build(req))); got != "[sid a own]" {
		t.Fatalf("short break: got %s", got)
	}
}

// TestStationIDPool: only ticked, approved, uncounted station IDs of 20 s or
// less open breaks, least played first.
func TestStationIDPool(t *testing.T) {
	mk := func(id string, ms int, tick bool) *model.Recording {
		r := rec(id, "", model.KindStationID, ms)
		r.BreakID = tick
		return r
	}
	long := mk("long", 91_000, true)
	draft := mk("draft", 5_000, true)
	draft.Status = "draft"
	st := station(t, nil, []*model.Recording{mk("x", 6_000, true), mk("y", 8_000, true), mk("unticked", 5_000, false), long, draft}, nil)
	got := StationIDs(st, day, map[string]int{"x": 3, "y": 1})
	if len(got) != 2 || got[0].ID != "y" || got[1].ID != "x" {
		t.Fatalf("want [y x] (least played first), got %v", got)
	}
}

func TestSuggestBreakIDs(t *testing.T) {
	mk := func(id, title string, ms int) *model.Recording {
		r := rec(id, "", model.KindStationID, ms)
		r.Title = title
		return r
	}
	st := station(t, nil, []*model.Recording{
		mk("1", "You're Listening To RBM 1", 7_800), mk("2", "Quick Eighty Nine Point One RBM", 2_600),
		mk("3", "Merry Christmas from RBM", 10_900), mk("4", "Breakfast with Brad", 3_600),
		mk("5", "Join RBM Promo Oct 2026", 91_400), mk("6", "RBM Acknowledges Darug & Gundungurra Peoples", 11_400),
	}, []*model.DueRule{{ID: "r", Item: "6", Strength: model.Opener}})
	if n := st.SuggestBreakIDs(); n != 2 || !st.Recording("1").BreakID || !st.Recording("2").BreakID {
		t.Fatalf("should tick only the two plain station IDs, ticked %d", n)
	}
	st.Recording("2").BreakID = false
	if n := st.SuggestBreakIDs(); n != 0 || st.Recording("2").BreakID {
		t.Fatal("must not change management's choices once any ID is ticked")
	}
}

// TestRandomInvariants checks, over many random breaks, that no clock hour
// ever goes over the working target because of a break, that the 300 s legal
// limit is never exceeded, that no allotment is used twice, and that the break
// never runs past the chosen length except for mandatory items.
func TestRandomInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	withCounted, dropped, crossing := 0, 0, 0
	for n := 0; n < 3000; n++ {
		var deals []*model.Deal
		var recs []*model.Recording
		for i := 0; i < 1+rng.Intn(12); i++ {
			id := fmt.Sprintf("D%d", i)
			ob := []model.Obligation{model.Contracted, model.Target, model.Filler}[rng.Intn(3)]
			d := deal(id, ob, []string{"", "", "x", "y"}[rng.Intn(4)])
			d.Counts = rng.Intn(10) > 0
			deals = append(deals, d)
			for v := 0; v < 1+rng.Intn(2); v++ {
				recs = append(recs, rec(fmt.Sprintf("%s-%d", id, v), id, model.KindSponsorship, 15_000+rng.Intn(50_000)))
			}
		}
		for i := 0; i < rng.Intn(6); i++ {
			recs = append(recs, rec(fmt.Sprintf("promo%d", i), "", model.KindProgrammePromo, 10_000+rng.Intn(50_000)))
		}
		st := station(t, deals, recs, nil)
		st.Settings.TargetCapMS = 200_000 + rng.Intn(100_001)
		secs := rng.Intn(3600)
		if rng.Intn(2) == 0 {
			secs = 3600 - 1 - rng.Intn(240) // half the breaks start in the hour's last 4 minutes
		}
		start := clock.At(day, 9*60).Add(time.Duration(secs) * time.Second)
		h := clock.HourStart(start)
		counted := map[time.Time]int{h: rng.Intn(320_000), clock.NextHour(h): rng.Intn(320_000)}
		var ow []LeftToPlay
		for i := 0; i < rng.Intn(15); i++ {
			d := deals[rng.Intn(len(deals))]
			ow = append(ow, leftToPlay(st, fmt.Sprintf("a%d", i), d.ID, start.Add(-time.Duration(rng.Intn(100))*time.Hour)))
		}
		var promos []*model.Recording
		for _, r := range recs {
			if r.Kind == model.KindProgrammePromo {
				promos = append(promos, r)
			}
		}
		req := Request{St: st, Start: start, Day: day, LengthMS: rng.Intn(700_000), LeftToPlay: ow, CountedMS: counted,
			Mode: []model.PromoMode{model.Automatic, model.Manual}[rng.Intn(2)], Promos: promos}
		r := Build(req)
		added := map[time.Time]bool{}
		used := map[string]bool{}
		for _, it := range r.Items {
			if it.Allotment != "" {
				if used[it.Allotment] {
					t.Fatalf("case %d: allotment %s used twice", n, it.Allotment)
				}
				used[it.Allotment] = true
			}
			if it.Counted {
				p := model.Play{Counted: true, OnAir: true, Started: start.Add(time.Duration(it.OffsetMS) * time.Millisecond), PlayedMS: it.Recording.DurationMS}
				for hh := range p.CountedByHour() {
					added[hh] = true
				}
			}
		}
		for hh := range added {
			if r.HourCounted[hh] > st.Settings.TargetCapMS || r.HourCounted[hh] > model.HardCapMS {
				t.Fatalf("case %d: hour %v counted %d over target %d", n, hh, r.HourCounted[hh], st.Settings.TargetCapMS)
			}
		}
		if r.TotalMS > r.LengthMS {
			t.Fatalf("case %d: break %d ms longer than chosen %d ms", n, r.TotalMS, r.LengthMS)
		}
		if r.CountedMS > 0 {
			withCounted++
		}
		if len(added) > 1 {
			crossing++
		}
		for _, l := range r.LeftOut {
			if l.Reason == ReasonLimit {
				dropped++
				break
			}
		}
	}
	t.Logf("breaks with sponsorship %d, crossing the hour %d, limited by the cap %d", withCounted, crossing, dropped)
	if withCounted < 1000 || crossing < 50 || dropped < 500 {
		t.Fatalf("random cases don't exercise the rules enough")
	}
}

// A show that has ended is never promoted, even by a featured promo, which
// otherwise plays without the show airing soon.
func TestNoPromosForEndedShows(t *testing.T) {
	live, gone := rec("LIVE", "", model.KindProgrammePromo, 30_000), rec("GONE", "", model.KindProgrammePromo, 30_000)
	live.Programme, live.Featured = "P2", 1
	gone.Programme, gone.Featured = "P3", 1
	st := station(t, nil, []*model.Recording{live, gone}, nil)
	st.Programmes = append(st.Programmes,
		&model.Programme{ID: "P2", Name: "Monthly Show", Weekday: "Friday", Start: "20:00", End: "22:00"},
		&model.Programme{ID: "P3", Name: "Ended Show", Weekday: "Tuesday", Start: "20:00", End: "22:00", ActiveTo: day.AddDays(-1)})
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	got := ChoosePromos(st, st.Programme("P1"), clock.At(day, 10*60), PromoHistory{})
	if len(got) != 1 || got[0].ID != "LIVE" {
		t.Fatalf("only the running show's featured promo should be offered, got %v", got)
	}
}

// The suggested length shares the hour's sponsorship between the breaks still
// to come (one every 15 minutes), so presenters are nudged toward several short
// breaks; late in the hour it suggests everything left.
func TestSuggestedLengthSpreadsTheHour(t *testing.T) {
	var deals []*model.Deal
	var recs []*model.Recording
	for _, id := range []string{"A", "B", "C", "D", "E", "F", "G", "H"} {
		deals = append(deals, deal(id, model.Target, ""))
		recs = append(recs, rec(id, id, model.KindSponsorship, 30_000))
	}
	st := station(t, deals, recs, nil)
	build := func(min int) Result {
		start := clock.At(day, 9*60+min)
		var left []LeftToPlay
		for _, d := range deals {
			left = append(left, leftToPlay(st, d.ID+"1", d.ID, clock.HourStart(start)))
		}
		return Build(Request{St: st, Start: start, Day: day, Mode: model.Manual, LeftToPlay: left})
	}
	for _, c := range []struct{ min, want int }{{0, 60_000}, {20, 90_000}, {40, 120_000}, {50, 240_000}} {
		if r := build(c.min); r.DefaultMS != c.want || r.TotalMS != c.want {
			t.Errorf("at 9:%02d suggest %d s, got default %d total %d", c.min, c.want/1000, r.DefaultMS, r.TotalMS)
		}
	}
	st.Settings.BreakEveryMin = 60
	if r := build(0); r.DefaultMS != 240_000 {
		t.Errorf("one break an hour should suggest everything, got %d", r.DefaultMS)
	}
}

// A shorter suggested break still opens with a station ID and closes with the
// show's own ID in Automatic mode.
func TestSuggestedBreakKeepsItsIDs(t *testing.T) {
	var deals []*model.Deal
	var recs []*model.Recording
	for _, id := range []string{"A", "B", "C", "D", "E", "F", "G", "H"} {
		deals = append(deals, deal(id, model.Target, ""))
		recs = append(recs, rec(id, id, model.KindSponsorship, 30_000))
	}
	own, sid := rec("own", "", model.KindProgrammeID, 8_000), rec("sid", "", model.KindStationID, 6_000)
	promos := []*model.Recording{rec("p1", "", model.KindProgrammePromo, 20_000), rec("p2", "", model.KindProgrammePromo, 25_000)}
	st := station(t, deals, append(append(recs, own, sid), promos...), nil)
	start := clock.At(day, 9*60)
	var left []LeftToPlay
	for _, d := range deals {
		left = append(left, leftToPlay(st, d.ID+"1", d.ID, start))
	}
	r := Build(Request{St: st, Start: start, Day: day, Mode: model.Automatic, LeftToPlay: left,
		OwnIDs: []*model.Recording{own}, StationIDs: []*model.Recording{sid}, Promos: promos})
	groups := map[Group]int{}
	for _, it := range r.Items {
		groups[it.Group]++
	}
	if groups[GOwnID] != 1 || groups[GStationID] != 1 || groups[GSponsor] == 0 || groups[GSponsor] == 8 {
		t.Fatalf("want a short break with both IDs, got %v (%d s)", groups, r.TotalMS/1000)
	}
}

// A due notice (CNB, BMCC) plays in a break on its own, with nothing before
// or after it, once the show's openers have played (decided 19 Dec 2026).
func TestNoticePlaysAlone(t *testing.T) {
	recs := []*model.Recording{
		rec("ack", "ACK", model.KindStationID, 12_000), rec("cnb", "CNB", model.KindCommunity, 125_000),
		rec("a", "A", model.KindSponsorship, 40_000), rec("own", "", model.KindProgrammeID, 10_000),
		rec("p1", "", model.KindProgrammePromo, 30_000),
	}
	rules := []*model.DueRule{{ID: "r2", Item: "ACK", Strength: model.Opener}, {ID: "r3", Item: "CNB", Strength: model.Notice, Hour: 1}}
	st := station(t, []*model.Deal{deal("A", model.Target, "")}, recs, rules)
	start := clock.At(day, 9*60+5)
	req := Request{St: st, Start: start, Day: day, Mode: model.Automatic, FirstBreak: true,
		Due:    Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{}),
		OwnIDs: []*model.Recording{st.Recording("own")}, Promos: []*model.Recording{st.Recording("p1")},
		LeftToPlay: []LeftToPlay{leftToPlay(st, "a1", "A", start)}}
	// First break: the Acknowledgement opens the show; the CNB waits.
	if r := Build(req); r.NoticeOnly {
		t.Fatalf("the openers come first: %+v", r.Items)
	}
	// Openers played: the next break is the CNB alone, whatever length was asked for.
	req.FirstBreak = false
	req.Due = Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{"ACK": true})
	req.LengthMS = 300_000
	r := Build(req)
	if !r.NoticeOnly || len(r.Items) != 1 || r.Items[0].Recording.ID != "cnb" || r.TotalMS != 125_000 || r.MinMS != 125_000 || r.DefaultMS != 125_000 {
		t.Fatalf("want the CNB alone at its own length: %+v", r)
	}
	if len(r.LeftOut) != 1 || r.LeftOut[0].Reason != ReasonNoticeAlone {
		t.Fatalf("the sponsor should wait for the next break: %+v", r.LeftOut)
	}
	// CNB played: back to ordinary breaks, with no notice in them.
	req.Due = Pending(st, RulesFor(st, st.Programme("P1"), nil), 1, day, map[string]bool{"ACK": true, "CNB": true})
	if r := Build(req); r.NoticeOnly || len(r.Items) == 0 {
		t.Fatalf("an ordinary break should follow: %+v", r)
	}
}
