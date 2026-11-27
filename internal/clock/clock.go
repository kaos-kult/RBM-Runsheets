// Package clock holds the station's notion of time: Sydney wall-clock hours,
// broadcast days (05:00 to 05:00) and broadcast weeks (Monday 05:00 to Monday 05:00).
//
// All instants are time.Time. Calendar dates are clock.Date, a plain civil date
// with no time zone, so date arithmetic never drifts across daylight saving.
package clock

import (
	"fmt"
	"time"
	_ "time/tzdata" // Windows has no IANA zone database; embed it.
)

// Sydney is the station's time zone.
var Sydney = mustLoad("Australia/Sydney")

// DayStartHour is the local hour at which a broadcast day begins.
const DayStartHour = 5

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// Date is a civil calendar date.
type Date struct {
	Y int
	M time.Month
	D int
}

// D makes a Date.
func D(y int, m time.Month, d int) Date { return Date{y, m, d}.norm() }

func (d Date) norm() Date {
	t := time.Date(d.Y, d.M, d.D, 12, 0, 0, 0, time.UTC)
	return Date{t.Year(), t.Month(), t.Day()}
}

// ParseDate reads "2006-01-02". An empty string gives the zero Date.
func ParseDate(s string) (Date, error) {
	if s == "" {
		return Date{}, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return Date{}, err
	}
	return Date{t.Year(), t.Month(), t.Day()}, nil
}

func (d Date) IsZero() bool       { return d.Y == 0 }
func (d Date) String() string     { return fmt.Sprintf("%04d-%02d-%02d", d.Y, d.M, d.D) }
func (d Date) AddDays(n int) Date { return Date{d.Y, d.M, d.D + n}.norm() }
func (d Date) utcNoon() time.Time { return time.Date(d.Y, d.M, d.D, 12, 0, 0, 0, time.UTC) }
func (d Date) Weekday() time.Weekday {
	return d.utcNoon().Weekday()
}
func (d Date) Before(o Date) bool { return d.utcNoon().Before(o.utcNoon()) }
func (d Date) After(o Date) bool  { return o.Before(d) }

// DaysUntil returns the number of days from d to o (negative if o is earlier).
func (d Date) DaysUntil(o Date) int {
	return int(o.utcNoon().Sub(d.utcNoon()).Hours() / 24)
}

// Within reports whether d is in [from, to]; a zero bound is open.
func (d Date) Within(from, to Date) bool {
	if !from.IsZero() && d.Before(from) {
		return false
	}
	if !to.IsZero() && d.After(to) {
		return false
	}
	return true
}

func (d Date) MarshalText() ([]byte, error) {
	if d.IsZero() {
		return []byte(""), nil
	}
	return []byte(d.String()), nil
}

func (d *Date) UnmarshalText(b []byte) error {
	v, err := ParseDate(string(b))
	*d = v
	return err
}

// At returns the instant of the local wall time `minutes` after midnight on d.
// Minutes may exceed 1440 for programmes running past midnight.
func At(d Date, minutes int) time.Time {
	return time.Date(d.Y, d.M, d.D, 0, minutes, 0, 0, Sydney)
}

// HourStart returns the start of the local clock hour containing t.
//
// Sydney's UTC offset is always a whole number of hours (+10 or +11), so
// local clock hours line up with real hours. Truncating the instant is
// therefore exact, including the repeated hour when daylight saving ends,
// where rebuilding the hour from wall-clock fields would be ambiguous.
func HourStart(t time.Time) time.Time {
	return t.Truncate(time.Hour).In(Sydney)
}

// NextHour returns the start of the clock hour after the one starting at h.
func NextHour(h time.Time) time.Time {
	return HourStart(h).Add(time.Hour)
}

// LocalHour is the wall-clock hour (0-23) of t.
func LocalHour(t time.Time) int { return t.In(Sydney).Hour() }

// BroadcastDay is the broadcast day containing t (05:00 to 05:00 local).
func BroadcastDay(t time.Time) Date {
	l := t.In(Sydney)
	d := Date{l.Year(), l.Month(), l.Day()}
	if l.Hour() < DayStartHour {
		d = d.AddDays(-1)
	}
	return d
}

// WeekOf returns the Monday that starts the broadcast week containing day d.
func WeekOf(d Date) Date {
	wd := int(d.Weekday()) // Sunday = 0
	back := (wd + 6) % 7
	return d.AddDays(-back)
}

// WeekStart is the instant the broadcast week starting on Monday m begins.
func WeekStart(m Date) time.Time { return At(m, DayStartHour*60) }

// ParseHM reads "18:30" or "25:00" into minutes after midnight.
func ParseHM(s string) (int, error) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		return 0, fmt.Errorf("time %q: want HH:MM", s)
	}
	if h < 0 || h > 30 || m < 0 || m > 59 {
		return 0, fmt.Errorf("time %q out of range", s)
	}
	return h*60 + m, nil
}

// Label gives a presenter-friendly hour label such as "9am" or "6:30pm".
func Label(t time.Time) string {
	l := t.In(Sydney)
	h := l.Hour()
	suf := "am"
	if h >= 12 {
		suf = "pm"
	}
	h12 := h % 12
	if h12 == 0 {
		h12 = 12
	}
	if l.Minute() != 0 {
		return fmt.Sprintf("%d:%02d%s", h12, l.Minute(), suf)
	}
	return fmt.Sprintf("%d%s", h12, suf)
}
