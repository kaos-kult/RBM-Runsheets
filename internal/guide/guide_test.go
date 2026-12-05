package guide

import (
	"strings"
	"testing"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
)

// Saturday 28 Nov 2026 to Friday 4 Dec, as the website lists it.
const sample = `{"generated":"Sat, 28 Nov 2026 03:59:05 GMT","guide":[
 {"programId":"96","name":"Sonic Sounds","startDateTime":"2026-11-28 14:00:00","endDateTime":"2026-11-28 16:00:00"},
 {"programId":"45","name":"Drum and Bass","startDateTime":"2026-11-28 18:30:00","endDateTime":"2026-11-28 22:00:00"},
 {"programId":"119","name":"Shiny Side Up","startDateTime":"2026-11-29 20:00:00","endDateTime":"2026-11-29 22:00:00"},
 {"programId":"1","name":"The Breakfast Show","startDateTime":"2026-11-30 07:00:00","endDateTime":"2026-11-30 09:00:00"},
 {"programId":"1","name":"The Breakfast Show","startDateTime":"2026-12-02 07:00:00","endDateTime":"2026-12-02 09:00:00"},
 {"programId":"28","name":"Good Morning Country CRN","startDateTime":"2026-12-01 05:00:00","endDateTime":"2026-12-01 07:00:00"},
 {"programId":"93","name":"Strangers In The Night","startDateTime":"2026-12-04 22:00:00","endDateTime":"2026-12-04 00:00:00"}]}`

var today = clock.D(2026, time.November, 28)

func prog(id, name, day, start, end string) *model.Programme {
	return &model.Programme{ID: id, Name: name, Weekday: day, Start: start, End: end, Studio: "A", Sponsorship: true}
}

func grid(t *testing.T, ps ...*model.Programme) *model.Station {
	st := &model.Station{Programmes: ps}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestParse(t *testing.T) {
	s, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 7 || s[0].Name != "Sonic Sounds" || s[0].Weekday != "Saturday" || s[0].Start != "14:00" {
		t.Fatalf("parsed %+v", s[0])
	}
	last := s[len(s)-1]
	if last.Name != "Strangers In The Night" || last.End != "24:00" || last.Weekday != "Friday" {
		t.Fatalf("a show ending at midnight (dated by MetaRadio with its start date) should end at 24:00 on its own day: %+v", last)
	}
	if _, err := Parse([]byte(`<html>Account Suspended</html>`)); err == nil {
		t.Fatal("a web page instead of the feed must be an error")
	}
}

func TestFirstSync(t *testing.T) {
	slots, _ := Parse([]byte(sample))
	sonic := prog("SAT-1400", "Sonic Sounds", "Saturday", "14:00", "16:00")
	sonic.PromoMode = model.Manual
	st := grid(t, sonic,
		prog("SAT-1830", "Drum N Bass", "Saturday", "18:30", "22:00"),
		prog("SUN-2000", "Shiny Side Up", "Sunday", "20:00", "22:00"),
		prog("MON-0700", "Monday Breakfast", "Monday", "07:00", "09:00"),
		prog("WED-0700", "Wednesday Breakfast", "Wednesday", "07:00", "09:00"),
		prog("MON-2100", "Le Noise", "Monday", "21:00", "23:00"),
		prog("FRI-2200", "Strangers In The Night", "Friday", "22:00", "24:00"))
	r := Plan(st, slots, today)
	if !r.FirstSync || !r.Big() {
		t.Fatal("the first sync must be held for a person to check")
	}
	byID := map[string]*model.Programme{}
	for _, p := range r.Programmes {
		byID[p.ID] = p
	}
	// Linked by day and time, keeping everything local.
	if p := byID["SAT-1400"]; p == nil || p.GuideID != "96" || p.PromoMode != model.Manual || !p.Sponsorship {
		t.Fatalf("Sonic Sounds should link and keep its settings: %+v", p)
	}
	// One website programme on two days links to two of ours, renamed.
	if byID["MON-0700"].GuideID != "1" || byID["WED-0700"].GuideID != "1" || byID["MON-0700"].Name != "The Breakfast Show" {
		t.Fatal("both breakfasts should link to website programme 1 and take its name")
	}
	// A spelling difference isn't reported as a rename.
	text := r.Summary()
	if strings.Contains(text, "Drum N Bass is now") {
		t.Fatalf("Drum N Bass / Drum and Bass is the same name:\n%s", text)
	}
	if !strings.Contains(text, "Monday Breakfast is now The Breakfast Show") {
		t.Fatalf("a real rename should be reported:\n%s", text)
	}
	// New on the website: no sponsorship until set up.
	var crn *model.Programme
	for _, p := range r.Programmes {
		if p.GuideID == "28" {
			crn = p
		}
	}
	if crn == nil || crn.Sponsorship || crn.ID != "TUE-0500" || crn.Weekday != "Tuesday" {
		t.Fatalf("Good Morning Country should be new, without sponsorship: %+v", crn)
	}
	// Missing from the website: cancelled for that date only, not ended.
	if len(r.Cancel) != 1 || r.Cancel[0].Programme != "MON-2100" || r.Cancel[0].Date != clock.D(2026, time.November, 30) {
		t.Fatalf("Le Noise should be cancelled for Monday 30 Nov only: %+v", r.Cancel)
	}
	if p := byID["MON-2100"]; p == nil || !p.ActiveTo.IsZero() || p.GuideMissing != today {
		t.Fatalf("Le Noise should be marked missing, not ended: %+v", p)
	}
	// The original station is untouched.
	if st.Programme("MON-0700").GuideID != "" {
		t.Fatal("Plan must not change the station it was given")
	}
}

func TestLaterSyncs(t *testing.T) {
	slots, _ := Parse([]byte(sample))
	sonic := prog("SAT-1400", "Sonic Sounds", "Saturday", "14:00", "16:00")
	sonic.GuideID = "96"
	gone := prog("MON-2100", "Le Noise", "Monday", "21:00", "23:00")
	gone.GuideMissing = today.AddDays(-MissingDaysToEnd)
	shiny := prog("SUN-2000", "Shiny Side Up", "Sunday", "20:00", "22:00")
	shiny.GuideID, shiny.GuideMissing = "119", today.AddDays(-7)
	st := grid(t, sonic, gone, shiny)
	st.Changes = []model.ProgrammeChange{{Date: clock.D(2026, time.November, 29), Programme: "SUN-2000", Kind: "cancelled", Source: "website"}}

	// The website moves Sonic Sounds an hour later.
	for i := range slots {
		if slots[i].GuideID == "96" {
			slots[i].Start, slots[i].End = "15:00", "17:00"
		}
	}
	r := Plan(st, slots, today)
	if r.FirstSync {
		t.Fatal("not a first sync once a programme is linked")
	}
	byID := map[string]*model.Programme{}
	for _, p := range r.Programmes {
		byID[p.ID] = p
	}
	if p := byID["SAT-1400"]; p == nil || p.Start != "15:00" || p.ID != "SAT-1400" {
		t.Fatalf("a moved show keeps its ID (and so its rules and spots): %+v", p)
	}
	if p := byID["MON-2100"]; p == nil || p.ActiveTo != today.AddDays(-1) {
		t.Fatalf("missing for 14 days should end it: %+v", p)
	}
	if p := byID["SUN-2000"]; p == nil || !p.GuideMissing.IsZero() || len(r.Uncancel) != 1 {
		t.Fatalf("a show back on the website loses its website cancellation: %+v %+v", p, r.Uncancel)
	}
}

func TestEmptyFeedChangesNothing(t *testing.T) {
	st := grid(t, prog("SAT-1400", "Sonic Sounds", "Saturday", "14:00", "16:00"))
	if r := Plan(st, nil, today); len(r.Programmes)+len(r.Cancel)+len(r.Changes) != 0 {
		t.Fatalf("an empty feed must change nothing: %+v", r)
	}
}

// A programme ended here stays ended while the website still lists it.
func TestEndedProgrammeStaysEnded(t *testing.T) {
	slots, _ := Parse([]byte(sample))
	sonic := prog("SAT-1400", "Sonic Sounds", "Saturday", "14:00", "16:00")
	sonic.GuideID, sonic.ActiveTo = "96", today.AddDays(-1)
	other := prog("SAT-1830", "Drum and Bass", "Saturday", "18:30", "22:00")
	other.GuideID = "45"
	st := grid(t, sonic, other)
	r := Plan(st, slots, today)
	for _, p := range r.Programmes {
		if p.GuideID == "96" {
			t.Fatalf("an ended programme must not come back as new: %+v", p)
		}
	}
}
