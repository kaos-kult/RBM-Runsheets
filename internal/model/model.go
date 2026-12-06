// Package model holds the shared data types. They mirror the design's data
// model (section 3) and load from JSON, which is also the plan-bundle format.
package model

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"rbm/internal/clock"
	"rbm/internal/textfile"
)

// HardCapMS is the legal limit on counted sponsorship per clock hour (R10, R29).
// It is a constant, never a setting.
const HardCapMS = 300_000

type Kind string

const (
	KindSponsorship    Kind = "sponsorship"
	KindStationID      Kind = "station_id"
	KindProgrammeID    Kind = "programme_id"
	KindProgrammePromo Kind = "programme_promo"
	KindCommunity      Kind = "community"
	KindSafety         Kind = "safety"
)

type Obligation string

const (
	Contracted Obligation = "contracted"
	Target     Obligation = "target"
	Filler     Obligation = "filler"
)

// Rank orders obligations: Contracted first.
func (o Obligation) Rank() int {
	switch o {
	case Contracted:
		return 0
	case Filler:
		return 2
	}
	return 1
}

type PromoMode string

const (
	Automatic PromoMode = "auto"
	Manual    PromoMode = "manual"
)

type Strength string

const (
	ShowStart Strength = "show_start"
	Opener    Strength = "opener"
	Notice    Strength = "notice"
)

// Settings are the management settings the rules need (R28).
type Settings struct {
	TargetCapMS       int `json:"targetCapMs"`
	RecoveryHours     int `json:"recoveryHours"`
	PromoRepeatGapMin int `json:"promoRepeatGapMin"`
	PromoLookaheadDay int `json:"promoLookaheadDays"`
	// PromoMinPerHour is how many promos for other programmes must air each
	// clock hour, in both modes (decided 1 Dec 2026). Promos played from the
	// buttons count toward it.
	PromoMinPerHour int `json:"promoMinPerHour"`
	SliderMinMS     int `json:"sliderMinMs"`
	SliderMaxMS     int `json:"sliderMaxMs"`
	// BreakEveryMin is how often presenters are encouraged to take a break.
	// The suggested length shares what's left this hour between the breaks
	// still to come, so the hour gets several short breaks rather than one
	// long one that sends listeners to another station.
	BreakEveryMin int `json:"breakEveryMin"`
	HorizonDays     int `json:"horizonDays"`
	// TargetLUFS is the loudness every recording is brought to on playback.
	// Its starting value is the imported library's median (design 9).
	TargetLUFS float64 `json:"targetLufs"`
}

// Defaults fills unset settings with the agreed starting values.
func (s *Settings) Defaults() {
	if s.TargetCapMS == 0 {
		s.TargetCapMS = 270_000
	}
	if s.TargetCapMS > HardCapMS {
		s.TargetCapMS = HardCapMS
	}
	if s.RecoveryHours == 0 {
		s.RecoveryHours = 48
	}
	if s.PromoRepeatGapMin == 0 {
		s.PromoRepeatGapMin = 60
	}
	if s.PromoLookaheadDay == 0 {
		s.PromoLookaheadDay = 2
	}
	if s.PromoMinPerHour == 0 {
		s.PromoMinPerHour = 1
	}
	if s.SliderMinMS == 0 {
		s.SliderMinMS = 30_000
	}
	if s.SliderMaxMS == 0 {
		s.SliderMaxMS = 600_000
	}
	if s.BreakEveryMin == 0 {
		s.BreakEveryMin = 15
	}
	if s.HorizonDays == 0 {
		s.HorizonDays = 14
	}
}

type Programme struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Weekday     string     `json:"weekday"`
	Start       string     `json:"start"` // "18:30"
	End         string     `json:"end"`   // may pass midnight, "25:00"
	Studio      string     `json:"studio"`
	ActiveFrom  clock.Date `json:"activeFrom"`
	ActiveTo    clock.Date `json:"activeTo"`
	Sponsorship bool       `json:"sponsorship"`
	PromoMode   PromoMode  `json:"promoMode"`
	PromoSetAt  time.Time  `json:"promoSetAt"`
	PromoSetBy  string     `json:"promoSetBy"`
	// GuideID is the programme's ID in the website's program guide (MetaRadio).
	// When set, name, day and times come from the website (design 4.7).
	GuideID string `json:"guideId,omitempty"`
	// GuideMissing is the first day the website guide stopped listing it.
	GuideMissing clock.Date `json:"guideMissing"`

	StartMin, EndMin int          `json:"-"`
	Day              time.Weekday `json:"-"`
}

type Deal struct {
	ID                 string       `json:"id"`
	Sponsor            string       `json:"sponsor"`
	CompetitorGroup    string       `json:"competitorGroup"`
	Obligation         Obligation   `json:"obligation"`
	Priority           int          `json:"priority"`
	QuotaKind          string       `json:"quotaKind"` // "week" or "total"
	Quota              int          `json:"quota"`
	Start              clock.Date   `json:"start"`
	End                clock.Date   `json:"end"`
	Status             string       `json:"status"`
	MaxPerHour         int          `json:"maxPerHour"`
	MaxPerProgramme    int          `json:"maxPerProgramme"`
	AllowedProgrammes  []string     `json:"allowedProgrammes"`
	ExcludedProgrammes []string     `json:"excludedProgrammes"`
	AllowedHours       string       `json:"allowedHours"` // "18-24"
	RequiredProgrammes []string     `json:"requiredProgrammes"`
	EventDates         []clock.Date `json:"eventDates"`
	LeadDays           int          `json:"leadDays"`
	Counts             bool         `json:"counts"`

	hours [][2]int
}

type Recording struct {
	ID         string     `json:"id"`
	SHA256     string     `json:"sha256"` // the audio file's hash, also its name on disk
	SourceFile string     `json:"sourceFile,omitempty"`
	Group      string     `json:"group"` // deal ID, or CNB / BMCC / ACK ... for groups
	Kind       Kind       `json:"kind"`
	Counts     bool       `json:"counts"`
	Programme  string     `json:"programme"` // for programme IDs and promos
	Title      string     `json:"title"`
	DurationMS int        `json:"durationMs"`
	Voice      string     `json:"voice"`
	Variant    string     `json:"variant"` // "", event_week, day_before, event_day
	ValidFrom  clock.Date `json:"validFrom"`
	ValidTo    clock.Date `json:"validTo"`
	Status     string     `json:"status"`
	Weight     float64    `json:"weight"`
	Featured   float64    `json:"featured"`
	// BreakID: a station ID management has chosen to open automatic breaks.
	// Seasonal, event and other shows' IDs are left unticked.
	BreakID bool    `json:"breakId,omitempty"`
	LUFS    float64 `json:"lufs"`
	PeakDB  float64 `json:"peakDb"`
	GainDB  float64 `json:"gainDb"` // applied at playback; the file is never changed (R32)
}

// SuggestBreakIDs ticks "use in breaks" on the station IDs that look like
// plain, all-year station IDs, as a starting point for management to check.
// It does nothing if any recording is already ticked, so a choice management
// has made is never overwritten. It returns how many it ticked.
func (st *Station) SuggestBreakIDs() int {
	for _, r := range st.Recordings {
		if r.BreakID {
			return 0
		}
	}
	due := map[string]bool{}
	for _, d := range st.DueRules {
		due[d.Item] = true
	}
	// Words that mark an ID as seasonal, for an event, or for one show.
	skip := []string{"christmas", "easter", "new year", "bbq", "breakfast", "show", "monday", "tuesday", "wednesday",
		"thursday", "friday", "saturday", "sunday", "website", "promo", "meditation", "codes of practice", "acknowledg", "welcome"}
	n := 0
	for _, r := range st.Recordings {
		t := strings.ToLower(r.Title)
		if r.Kind != KindStationID || r.Group != "" || due[r.ID] || r.DurationMS > 20_000 {
			continue
		}
		if !(strings.Contains(t, "rbm") || strings.Contains(t, "89") || strings.Contains(t, "eighty nine")) {
			continue
		}
		ok := true
		for _, w := range skip {
			if strings.Contains(t, w) {
				ok = false
				break
			}
		}
		if ok {
			r.BreakID = true
			n++
		}
	}
	return n
}

// Resolve finds the recording a due rule's item refers to on broadcast day d:
// the recording itself, or the newest usable recording of a group (e.g. this
// week's CNB). It returns nil if none is valid.
func (st *Station) Resolve(item string, d clock.Date) *Recording {
	if r := st.Recording(item); r != nil {
		if r.Usable(d) {
			return r
		}
		return nil
	}
	var best *Recording
	for _, r := range st.Group(item) {
		if !r.Usable(d) {
			continue
		}
		if best == nil || best.ValidFrom.Before(r.ValidFrom) || (best.ValidFrom == r.ValidFrom && r.ID > best.ID) {
			best = r
		}
	}
	return best
}

// Applies reports whether a due rule applies to programme p.
func (r *DueRule) Applies(p *Programme) bool {
	if len(r.Programmes) == 0 {
		return true
	}
	for _, id := range r.Programmes {
		if id == p.ID {
			return true
		}
	}
	return false
}

// Usable reports whether the recording may play on broadcast day d.
func (r *Recording) Usable(d clock.Date) bool {
	return r.Status == "approved" && d.Within(r.ValidFrom, r.ValidTo)
}

type DueRule struct {
	ID           string   `json:"id"`
	Item         string   `json:"item"` // recording ID or group code
	Programmes   []string `json:"programmes"`
	Hour         int      `json:"hour"`
	Strength     Strength `json:"strength"`
	CarryForward bool     `json:"carryForward"`
}

type ProgrammeChange struct {
	Date      clock.Date `json:"date"`
	Programme string     `json:"programme"`
	Kind      string     `json:"kind"` // cancelled, special
	// Source is "website" when the guide sync made it (a show missing from
	// the website for that date), so the sync can undo it if the show returns.
	Source string `json:"source,omitempty"`
}

// Station is everything the planner and builder need to know.
type Station struct {
	Settings   Settings          `json:"settings"`
	Programmes []*Programme      `json:"programmes"`
	Deals      []*Deal           `json:"deals"`
	Recordings []*Recording      `json:"recordings"`
	DueRules   []*DueRule        `json:"dueRules"`
	Changes    []ProgrammeChange `json:"changes"`

	progByID map[string]*Programme
	dealByID map[string]*Deal
	recByID  map[string]*Recording
	byGroup  map[string][]*Recording
}

// Load reads a station from a JSON file and prepares it.
func Load(path string) (*Station, error) {
	b, err := textfile.Read(path)
	if err != nil {
		return nil, err
	}
	var st Station
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &st, st.Prepare()
}

var hoursRx = regexp.MustCompile(`^\s*(\d{1,2})\s*-\s*(\d{1,2})\s*$`)

// Prepare validates and indexes a station after loading or editing.
func (st *Station) Prepare() error {
	st.Settings.Defaults()
	st.progByID = map[string]*Programme{}
	st.dealByID = map[string]*Deal{}
	st.recByID = map[string]*Recording{}
	st.byGroup = map[string][]*Recording{}
	days := map[string]time.Weekday{}
	for i := time.Sunday; i <= time.Saturday; i++ {
		days[strings.ToLower(i.String())] = i
	}
	for _, p := range st.Programmes {
		var err error
		if p.StartMin, err = clock.ParseHM(p.Start); err != nil {
			return fmt.Errorf("programme %s: %w", p.ID, err)
		}
		if p.EndMin, err = clock.ParseHM(p.End); err != nil {
			return fmt.Errorf("programme %s: %w", p.ID, err)
		}
		if p.EndMin <= p.StartMin {
			return fmt.Errorf("programme %s: end %s is not after start %s", p.ID, p.End, p.Start)
		}
		wd, ok := days[strings.ToLower(p.Weekday)]
		if !ok {
			return fmt.Errorf("programme %s: weekday %q", p.ID, p.Weekday)
		}
		p.Day = wd
		if p.Studio == "" {
			p.Studio = "A"
		}
		if p.PromoMode == "" {
			p.PromoMode = Automatic
		}
		st.progByID[p.ID] = p
	}
	for _, d := range st.Deals {
		if d.MaxPerHour == 0 {
			d.MaxPerHour = 1
		}
		if d.QuotaKind == "" {
			d.QuotaKind = "week"
		}
		if d.Obligation == "" {
			d.Obligation = Target
		}
		if d.LeadDays == 0 && len(d.EventDates) > 0 {
			d.LeadDays = 6
		}
		d.hours = nil
		for _, part := range strings.Split(d.AllowedHours, ";") {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			m := hoursRx.FindStringSubmatch(part)
			if m == nil {
				return fmt.Errorf("deal %s: allowed hours %q", d.ID, part)
			}
			var a, b int
			fmt.Sscan(m[1], &a)
			fmt.Sscan(m[2], &b)
			d.hours = append(d.hours, [2]int{a, b})
		}
		st.dealByID[d.ID] = d
	}
	for _, r := range st.Recordings {
		if r.Weight == 0 {
			r.Weight = 1
		}
		if _, dup := st.recByID[r.ID]; dup {
			return fmt.Errorf("duplicate recording %s", r.ID)
		}
		st.recByID[r.ID] = r
		if r.Group != "" {
			st.byGroup[r.Group] = append(st.byGroup[r.Group], r)
		}
	}
	for g := range st.byGroup {
		sort.Slice(st.byGroup[g], func(i, j int) bool { return st.byGroup[g][i].ID < st.byGroup[g][j].ID })
	}
	return nil
}

func (st *Station) Programme(id string) *Programme { return st.progByID[id] }
func (st *Station) Deal(id string) *Deal           { return st.dealByID[id] }
func (st *Station) Recording(id string) *Recording { return st.recByID[id] }
func (st *Station) Group(g string) []*Recording    { return st.byGroup[g] }

// HourAllowed reports whether a local clock hour is inside the deal's allowed hours.
func (d *Deal) HourAllowed(h int) bool {
	if len(d.hours) == 0 {
		return true
	}
	for _, r := range d.hours {
		if h >= r[0] && h < r[1] {
			return true
		}
	}
	return false
}

// Active reports whether the deal can run on broadcast day day.
func (d *Deal) Active(day clock.Date) bool {
	if d.Status != "active" || !day.Within(d.Start, d.End) {
		return false
	}
	if len(d.EventDates) == 0 {
		return true
	}
	for _, e := range d.EventDates {
		n := day.DaysUntil(e)
		if n >= 0 && n <= d.LeadDays {
			return true
		}
	}
	return false
}

var normRx = regexp.MustCompile(`[^a-z0-9]`)

func norm(s string) string { return normRx.ReplaceAllString(strings.ToLower(s), "") }

// MatchesProgramme reports whether a programme name or ID list includes p.
func MatchesProgramme(p *Programme, names []string) bool {
	pn := norm(p.Name)
	for _, n := range names {
		nn := norm(n)
		if nn == "" {
			continue
		}
		if strings.EqualFold(n, p.ID) || nn == pn || strings.Contains(pn, nn) || strings.Contains(nn, pn) {
			return true
		}
	}
	return false
}

// Allotment is one planned play of a deal in one programme clock-hour (design 2).
type Allotment struct {
	ID           string     `json:"id"`
	Deal         string     `json:"deal"`
	Programme    string     `json:"programme"`
	SlotStart    time.Time  `json:"slotStart"`
	WaitingSince time.Time  `json:"waitingSince"`
	Week         clock.Date `json:"week"`     // broadcast week the play belongs to
	Origin       string     `json:"origin"`   // planned / recovered
	Parent       string     `json:"parent"`   // the missed allotment a recovery replaces
	Deadline     time.Time  `json:"deadline"` // recoveries must play before this
	State        string     `json:"state"`    // open / played / missed
	Reason       string     `json:"reason"`   // why missed
	Recovered    bool       `json:"recovered"`
}

// Play is one item that went to air (or was attempted), as logged by a player.
type Play struct {
	Seq        int64     `json:"seq"`
	Studio     string    `json:"studio"`
	Programme  string    `json:"programme"`
	Recording  string    `json:"recording"`
	Kind       Kind      `json:"kind"`
	Deal       string    `json:"deal"`
	Allotment  string    `json:"allotment"`
	Counted    bool      `json:"counted"`
	OnAir      bool      `json:"onAir"`
	Source     string    `json:"source"` // break / button / show_start
	Started    time.Time `json:"started"`
	PlayedMS   int       `json:"playedMs"`
	DurationMS int       `json:"durationMs"`
	Completed  bool      `json:"completed"`
}

// Ended is when the play stopped.
func (p Play) Ended() time.Time { return p.Started.Add(time.Duration(p.PlayedMS) * time.Millisecond) }

// CountedByHour splits a counted on-air play's aired seconds across clock hours (R53).
func (p Play) CountedByHour() map[time.Time]int {
	out := map[time.Time]int{}
	if !p.Counted || !p.OnAir || p.PlayedMS <= 0 {
		return out
	}
	t, end := p.Started, p.Ended()
	for t.Before(end) {
		h := clock.HourStart(t)
		next := clock.NextHour(h)
		seg := end
		if next.Before(end) {
			seg = next
		}
		out[h] += int(seg.Sub(t) / time.Millisecond)
		t = seg
	}
	return out
}
