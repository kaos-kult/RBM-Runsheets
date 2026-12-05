package plan

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// A Monday-to-Sunday grid: breakfast 7-9 and an evening show 18:30-22:00 daily,
// plus "Partner Show" 9-10 on Thursdays.
func testStation(t testing.TB) *model.Station {
	var progs []*model.Programme
	for _, d := range []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"} {
		progs = append(progs,
			&model.Programme{ID: "BF-" + d[:3], Name: d + " Breakfast", Weekday: d, Start: "07:00", End: "09:00", Sponsorship: true},
			&model.Programme{ID: "EV-" + d[:3], Name: d + " Evening", Weekday: d, Start: "18:30", End: "22:00", Sponsorship: true},
		)
	}
	progs = append(progs, &model.Programme{ID: "SWS", Name: "Partner Show", Weekday: "Thursday", Start: "09:00", End: "10:00", Sponsorship: true})
	var deals []*model.Deal
	var recs []*model.Recording
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("D%02d", i)
		deals = append(deals, &model.Deal{ID: id, Sponsor: id, Quota: 14, Status: "active", Counts: true})
		recs = append(recs, &model.Recording{ID: id + "-1", Group: id, Kind: model.KindSponsorship, DurationMS: 45_000, Status: "approved", Counts: true})
	}
	deals[0].RequiredProgrammes = []string{"Partner Show"}
	deals[1].AllowedHours = "18-24"
	deals[2].Obligation = model.Contracted
	st := &model.Station{Programmes: progs, Deals: deals, Recordings: recs}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	return st
}

var monday = clock.D(2026, time.November, 30)

func loads(st *model.Station, as []*model.Allotment) map[time.Time]int {
	out := map[time.Time]int{}
	for _, a := range as {
		if a.State != "missed" {
			out[a.SlotStart] += 45_000
		}
	}
	return out
}

func TestPlanRespectsTargetAndQuota(t *testing.T) {
	st := testStation(t)
	now := clock.At(monday, 5*60)
	res := Run(Input{Station: st, Now: now})
	for h, v := range loads(st, res.Allotments) {
		if v > st.Settings.TargetCapMS {
			t.Fatalf("hour %v planned at %d ms, over the target", h, v)
		}
	}
	per := map[string]int{}
	for _, a := range res.Allotments {
		if a.Week == monday {
			per[a.Deal]++
			if a.Deal == "D01" && clock.LocalHour(a.SlotStart) < 18 {
				t.Fatalf("D01 placed outside 18-24: %v", a.SlotStart)
			}
		}
	}
	for _, d := range st.Deals {
		if per[d.ID] != 14 {
			t.Fatalf("deal %s got %d of 14 this week; shortfalls %+v", d.ID, per[d.ID], res.Shortfalls)
		}
	}
	var onSWS bool
	for _, a := range res.Allotments {
		onSWS = onSWS || (a.Deal == "D00" && a.Programme == "SWS")
	}
	if !onSWS {
		t.Fatal("D00 must be placed on Partner Show")
	}
}

func TestPlanIsDeterministicAndStable(t *testing.T) {
	st := testStation(t)
	now := clock.At(monday.AddDays(1), 10*60)
	a := Run(Input{Station: st, Now: now})
	b := Run(Input{Station: st, Now: now})
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two runs on the same input differ")
	}
	// Re-running on its own output, a minute later, changes nothing.
	c := Run(Input{Station: st, Now: now.Add(time.Minute), Allotments: a.Allotments})
	if !reflect.DeepEqual(ids(a.Allotments), ids(c.Allotments)) {
		t.Fatal("re-plan on unchanged input moved allotments")
	}
}

func ids(as []*model.Allotment) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.ID+"/"+a.State)
	}
	return out
}

func TestCurrentHourIsFrozen(t *testing.T) {
	st := testStation(t)
	now := clock.At(monday, 7*60+15)
	a := Run(Input{Station: st, Now: now})
	var cur []string
	for _, x := range a.Allotments {
		if x.SlotStart.Equal(clock.HourStart(now)) {
			cur = append(cur, x.ID)
		}
	}
	st.Deals[3].Quota = 30 // a deal change mid-hour
	b := Run(Input{Station: st, Now: now.Add(10 * time.Minute), Allotments: a.Allotments})
	var cur2 []string
	for _, x := range b.Allotments {
		if x.SlotStart.Equal(clock.HourStart(now)) {
			cur2 = append(cur2, x.ID)
		}
	}
	if !reflect.DeepEqual(cur, cur2) {
		t.Fatalf("current hour changed under the presenter:\n%v\n%v", cur, cur2)
	}
}

func TestMissedSpotsAreRecovered(t *testing.T) {
	st := testStation(t)
	now := clock.At(monday, 5*60)
	res := Run(Input{Station: st, Now: now})
	// Nobody plays anything on Monday breakfast; replan at 9:30.
	later := clock.At(monday, 9*60+30)
	res2 := Run(Input{Station: st, Now: later, Allotments: res.Allotments,
		MissReason: func(*model.Allotment) string { return "programme missed" }})
	missed := map[string]*model.Allotment{}
	for _, a := range res2.Allotments {
		if a.State == "missed" {
			missed[a.ID] = a
		}
	}
	if len(missed) == 0 {
		t.Fatal("expected Monday breakfast allotments to be missed")
	}
	recovered := 0
	for _, a := range res2.Allotments {
		if a.Origin != "recovered" {
			continue
		}
		m := missed[a.Parent]
		if m == nil {
			t.Fatalf("recovery %s has no missed parent", a.ID)
		}
		if !a.WaitingSince.Equal(m.WaitingSince) || a.Week != m.Week {
			t.Fatalf("recovery %s should keep the original waiting-since time and week", a.ID)
		}
		if !a.SlotStart.Before(a.Deadline) || a.Deadline.After(clock.NextHour(m.SlotStart).Add(48*time.Hour)) {
			t.Fatalf("recovery %s outside its deadline", a.ID)
		}
		recovered++
	}
	if recovered != len(missed) {
		t.Fatalf("recovered %d of %d missed spots; shortfalls %+v", recovered, len(missed), res2.Shortfalls)
	}
	for h, v := range loads(st, res2.Allotments) {
		if v > st.Settings.TargetCapMS {
			t.Fatalf("hour %v at %d ms after recovery", h, v)
		}
	}
	// Played spots are not recovered, and the weekly total stays at the quota.
	week := 0
	for _, a := range res2.Allotments {
		if a.Week == monday && a.Deal == "D05" && a.State != "missed" {
			week++
		}
	}
	if week != 14 {
		t.Fatalf("D05 should still total 14 this week after recovery, got %d", week)
	}
}

func TestPastMidnightProgramme(t *testing.T) {
	st := &model.Station{Programmes: []*model.Programme{
		{ID: "LATE", Name: "Late", Weekday: "Friday", Start: "23:00", End: "25:00", Sponsorship: true}}}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	fri := monday.AddDays(4)
	s := Slots(st, fri, fri)
	if len(s) != 2 || s[1].Hour != 2 || clock.LocalHour(s[1].Start) != 0 || s[1].Day != fri {
		t.Fatalf("want two slots, the second at midnight on Friday's broadcast day: %+v", s)
	}
}

// A current hour that was never planned (deals confirmed mid-hour) is filled
// for the time it has left; one that was planned is never touched again; and
// with under LateMinutes left nothing is added.
func TestLatePlanningOfCurrentHour(t *testing.T) {
	st := testStation(t)
	count := func(as []*model.Allotment, h time.Time) (n int) {
		for _, a := range as {
			if a.SlotStart.Equal(h) {
				n++
			}
		}
		return n
	}
	hour := clock.At(monday, 19*60) // Monday Evening, 7-8 pm
	// 7:20 pm, nothing planned yet: 40 minutes left, so two thirds of the target.
	res := Run(Input{Station: st, Now: hour.Add(20 * time.Minute)})
	n := count(res.Allotments, hour)
	if n == 0 {
		t.Fatal("a never-planned current hour with 40 minutes left should get spots")
	}
	if ms := n * 45_000; ms > st.Settings.TargetCapMS*40/60 {
		t.Fatalf("late hour got %d ms, more than its share of the time left", ms)
	}
	// The next run, ten minutes later, leaves it exactly as planned.
	again := Run(Input{Station: st, Now: hour.Add(30 * time.Minute), Allotments: res.Allotments})
	if count(again.Allotments, hour) != n {
		t.Fatal("an hour already under way and planned must not change")
	}
	// Only 10 minutes left and never planned: leave it.
	late := Run(Input{Station: st, Now: hour.Add(50 * time.Minute)})
	if count(late.Allotments, hour) != 0 {
		t.Fatal("with under 15 minutes left the current hour stays empty")
	}
}

// Each shortfall says which kind of problem it is, so the pages can advise.
func TestShortfallReasons(t *testing.T) {
	st := testStation(t)
	st.Deal("D03").AllowedProgrammes = []string{"Show That Was Renamed"}
	st.Deal("D05").AllowedHours = "12-14"
	st.Deal("D06").Quota = 100 // more than one per hour across every hour
	var recs []*model.Recording
	for _, r := range st.Recordings {
		if r.Group != "D04" {
			recs = append(recs, r)
		}
	}
	st.Recordings = recs
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	res := Run(Input{Station: st, Now: clock.At(monday, 5*60)})
	got := map[string]string{}
	for _, sf := range res.Shortfalls {
		got[sf.Deal] = sf.Why
	}
	want := map[string]string{"D03": WhyProgrammes, "D04": WhyRecording, "D05": WhyHours, "D06": WhyLimits}
	for d, w := range want {
		if got[d] != w {
			t.Errorf("%s: why %q, want %q (all: %+v)", d, got[d], w, res.Shortfalls)
		}
	}
}
