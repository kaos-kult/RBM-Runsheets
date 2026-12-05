package web

import (
	"strings"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/plan"
)

func TestStationFullIsOneNoteNotPerDealAdvice(t *testing.T) {
	st := &model.Station{
		Programmes: []*model.Programme{{ID: "SAT-1800", Name: "Saturday Night", Weekday: "Saturday", Start: "18:00", End: "20:00", Sponsorship: true}},
		Deals: []*model.Deal{
			{ID: "C01", Sponsor: "Katoomba Kites", Obligation: model.Target, Status: "active"},
			{ID: "C02", Sponsor: "Leura Lamps", Obligation: model.Contracted, Status: "active"},
			{ID: "C03", Sponsor: "Wentworth Wool", Obligation: model.Target, Status: "active", AllowedProgrammes: []string{"Saturday Night"}},
		},
	}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	week := clock.D(2026, time.November, 30)
	in := []plan.Shortfall{
		{Deal: "C01", Week: week, Count: 5, Stage: "plan", Why: plan.WhyFull, Hours: 17},
		{Deal: "C02", Week: week, Count: 2, Stage: "plan", Why: plan.WhyFull, Hours: 17},
		{Deal: "C03", Week: week, Count: 1, Stage: "plan", Why: plan.WhyFull, Hours: 2}, // boxed in by its own programmes
	}
	rows, full := shortfallRows(st, in, week.AddDays(5), week, 17)
	if full == nil || full.Deals != 2 || full.Short != 7 || full.HoursLeft != 17 {
		t.Fatalf("station-full note: %+v", full)
	}
	if rows[0].Sponsor != "Leura Lamps" || !strings.Contains(rows[0].Advice, "tell the sponsor") {
		t.Fatalf("contracted goes first and is told to warn the sponsor: %+v", rows[0])
	}
	for _, r := range rows {
		if r.DealID == "C03" && !strings.Contains(r.Advice, "more programmes") {
			t.Fatalf("a deal boxed in by its own limits gets deal advice: %q", r.Advice)
		}
		if r.DealID == "C01" && !strings.Contains(r.Advice, "Nothing to change") {
			t.Fatalf("an unrestricted deal in a full week needs no change: %q", r.Advice)
		}
	}
}

// Editing a recording keeps its group even if it isn't one of the usual ones.
func TestRecordingGroupsIncludeEveryGroupInUse(t *testing.T) {
	st := &model.Station{
		Deals:      []*model.Deal{{ID: "C01", Sponsor: "Katoomba Kites", Status: "active"}},
		Recordings: []*model.Recording{{ID: "R1", Group: "PANTRY2"}, {ID: "R2", Group: "C01"}},
	}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(recordingGroups(st), ",")
	if !strings.Contains(got, "PANTRY2") || !strings.Contains(got, "ANGLICARE") || strings.Contains(got, "C01") {
		t.Fatalf("groups: %s", got)
	}
}
