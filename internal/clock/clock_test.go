package clock

import (
	"testing"
	"time"
)

func TestBroadcastDayAndWeek(t *testing.T) {
	at := func(y int, m time.Month, d, h, mi int) time.Time { return time.Date(y, m, d, h, mi, 0, 0, Sydney) }
	if got := BroadcastDay(at(2026, 12, 1, 4, 59)); got != D(2026, 11, 30) {
		t.Fatalf("04:59 belongs to the previous broadcast day, got %v", got)
	}
	if got := BroadcastDay(at(2026, 12, 1, 5, 0)); got != D(2026, 12, 1) {
		t.Fatalf("05:00 starts a new broadcast day, got %v", got)
	}
	if got := WeekOf(D(2026, 12, 6)); got != D(2026, 11, 30) {
		t.Fatalf("Sunday 6 Dec is in the week of Monday 30 Nov, got %v", got)
	}
}

func TestDaylightSaving(t *testing.T) {
	// Sydney skips 02:00-03:00 on Sunday 4 October 2026.
	h := HourStart(time.Date(2026, 10, 4, 1, 30, 0, 0, Sydney))
	n := NextHour(h)
	if n.In(Sydney).Hour() != 3 || n.Sub(h) != time.Hour {
		t.Fatalf("after 01:00 comes 03:00, one real hour later; got %v", n.In(Sydney))
	}
	// Sydney repeats 02:00-03:00 on Sunday 5 April 2026: two distinct clock hours.
	h = HourStart(time.Date(2026, 4, 5, 1, 30, 0, 0, Sydney))
	a := NextHour(h)
	b := NextHour(a)
	if b.Sub(a) != time.Hour || a.Sub(h) != time.Hour {
		t.Fatalf("each clock hour is one real hour across the change: %v %v %v", h, a, b)
	}
	// A programme 23:00-25:00 ends at 01:00 the next day.
	if got := At(D(2026, 11, 27), 25*60).In(Sydney); got.Day() != 28 || got.Hour() != 1 {
		t.Fatalf("25:00 should be 01:00 next day, got %v", got)
	}
}

func TestLabel(t *testing.T) {
	if l := Label(time.Date(2026, 11, 28, 18, 30, 0, 0, Sydney)); l != "6:30pm" {
		t.Fatal(l)
	}
	if l := Label(time.Date(2026, 11, 28, 0, 0, 0, 0, Sydney)); l != "12am" {
		t.Fatal(l)
	}
}
