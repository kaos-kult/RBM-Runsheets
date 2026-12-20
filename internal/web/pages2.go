package web

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"rbm/internal/audio"
	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/plan"
	"rbm/internal/store"
)

// ---------------------------------------------------------------- plan

func (a *App) planPage(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	week := weekParam(r, a.S.Now())
	from := clock.WeekStart(week)
	to := from.Add(7 * 24 * time.Hour)
	all, err := a.S.DB.AllotmentsBetween(from, to)
	if err != nil {
		a.fail(w, err)
		return
	}
	values := map[time.Time]int{}
	for _, al := range all {
		if al.State != "missed" {
			values[clock.HourStart(al.SlotStart)] += longest(st, al.Deal, clock.BroadcastDay(al.SlotStart))
		}
	}
	onAir := map[time.Time]bool{}
	for _, s := range plan.Slots(st, week, week.AddDays(6)) {
		if s.Sponsorship {
			onAir[s.Start] = true
		}
	}
	a.renderTitled(w, "plan", "Plan", map[string]any{"Week": week, "Prev": week.AddDays(-7), "Next": week.AddDays(7),
		"Rows": heat(week, values, onAir), "Days": days(week), "Target": st.Settings.TargetCapMS}, &u)
}

func days(w clock.Date) []string {
	out := make([]string, 7)
	for i := range out {
		out[i] = clock.At(w.AddDays(i), 12*60).Format("Mon 2")
	}
	return out
}

func (a *App) planHour(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	sec, _ := strconv.ParseInt(r.URL.Query().Get("t"), 10, 64)
	h := clock.HourStart(time.Unix(sec, 0))
	all, err := a.S.DB.AllotmentsBetween(h, clock.NextHour(h))
	if err != nil {
		a.fail(w, err)
		return
	}
	recs, _ := a.S.DB.Records("", h, clock.NextHour(h).Add(10*time.Minute))
	type row struct {
		A       *model.Allotment
		Sponsor string
		Prog    string
	}
	var rows []row
	for _, al := range all {
		name := al.Deal
		if d := st.Deal(al.Deal); d != nil {
			name = d.Sponsor
		}
		pn := al.Programme
		if p := st.Programme(al.Programme); p != nil {
			pn = p.Name
		}
		rows = append(rows, row{al, name, pn})
	}
	a.renderTitled(w, "planhour", "Hour", map[string]any{"Hour": h, "Rows": rows, "Records": recs, "St": st,
		"Week": clock.WeekOf(clock.BroadcastDay(h))}, &u)
}

// ---------------------------------------------------------------- log

type logRow struct {
	R     model.LogRecord
	Prog  string
	Title string
	Notes []string
}

func (a *App) logPage(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	day := clock.BroadcastDay(a.S.Now())
	if d, err := clock.ParseDate(r.URL.Query().Get("day")); err == nil && !d.IsZero() {
		day = d
	}
	from := clock.At(day, clock.DayStartHour*60)
	recs, err := a.S.DB.Records("", from, clock.At(day.AddDays(1), clock.DayStartHour*60))
	if err != nil {
		a.fail(w, err)
		return
	}
	notes, _ := a.S.DB.Notes()
	q := strings.ToLower(r.URL.Query().Get("q"))
	var rows []logRow
	for _, rec := range recs {
		if rec.Event != nil && rec.Event.Kind == "play_start" {
			continue // the player's internal marker; the play itself is the next record
		}
		row := logRow{R: rec, Notes: notes[fmt.Sprintf("%s|%d", rec.Player, rec.Seq)]}
		prog := ""
		if rec.Play != nil {
			prog = rec.Play.Programme
			if x := st.Recording(rec.Play.Recording); x != nil {
				row.Title = x.Title
			}
		} else if rec.Event != nil {
			prog = rec.Event.Programme
			row.Title = rec.Event.Kind + " " + rec.Event.Value + " " + rec.Event.Note
		}
		if p := st.Programme(prog); p != nil {
			row.Prog = p.Name
		}
		if q != "" && !strings.Contains(strings.ToLower(row.Title+" "+row.Prog), q) {
			continue
		}
		rows = append(rows, row)
	}
	players, _ := a.S.DB.Players()
	chains := map[string]int64{}
	for _, p := range players {
		chains[p.ID], _ = a.S.DB.VerifyChain(p.ID)
	}
	a.renderTitled(w, "log", "Log", map[string]any{"Day": day, "Prev": day.AddDays(-1), "Next": day.AddDays(1),
		"Rows": rows, "Q": r.URL.Query().Get("q"), "Chains": chains, "Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) logNote(w http.ResponseWriter, r *http.Request, u User) {
	seq, _ := strconv.ParseInt(r.FormValue("seq"), 10, 64)
	note := strings.TrimSpace(r.FormValue("note"))
	if note == "" || seq == 0 {
		back(w, r, "/log?day="+r.FormValue("day"), "Write a note first")
		return
	}
	if err := a.S.DB.AddNote(r.FormValue("player"), seq, note, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	back(w, r, "/log?day="+r.FormValue("day"), "Note added. The log entry itself is unchanged.")
}

// compliance shows counted seconds per clock hour, from what aired (R53).
func (a *App) compliance(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	week := weekParam(r, a.S.Now())
	from := clock.WeekStart(week)
	plays, err := a.S.DB.Plays(from.Add(-time.Hour), from.Add(7*24*time.Hour+time.Hour))
	if err != nil {
		a.fail(w, err)
		return
	}
	values := map[time.Time]int{}
	for _, p := range plays {
		for h, v := range p.CountedByHour() {
			values[h] += v
		}
	}
	onAir := map[time.Time]bool{}
	for _, s := range plan.Slots(st, week, week.AddDays(6)) {
		onAir[s.Start] = true
	}
	over, worst := 0, 0
	for t, v := range values {
		if t.Before(from) || !t.Before(from.Add(7*24*time.Hour)) {
			continue
		}
		if v > st.Settings.TargetCapMS {
			over++
		}
		if v > worst {
			worst = v
		}
	}
	a.renderTitled(w, "compliance", "Compliance", map[string]any{"Week": week, "Prev": week.AddDays(-7), "Next": week.AddDays(7),
		"Rows": heat(week, values, onAir), "Days": days(week), "Target": st.Settings.TargetCapMS, "Over": over, "Worst": worst}, &u)
}

// ---------------------------------------------------------------- reports

func (a *App) reports(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	now := a.S.Now()
	today := clock.BroadcastDay(now)
	first := clock.D(today.Y, today.M, 1)
	prevFirst := clock.D(today.Y, today.M-1, 1)
	deals := append([]*model.Deal(nil), st.Deals...)
	sort.Slice(deals, func(i, j int) bool { return deals[i].Sponsor < deals[j].Sponsor })
	a.renderTitled(w, "reports", "Reports", map[string]any{"Deals": deals, "From": prevFirst, "To": first.AddDays(-1),
		"Week": clock.WeekOf(today).AddDays(-7), "ThisWeek": clock.WeekOf(today)}, &u)
}

// sponsorReport lists every play of a deal in a date range (R52), as a
// printable page or CSV.
func (a *App) sponsorReport(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	d := st.Deal(q.Get("deal"))
	from, err1 := clock.ParseDate(q.Get("from"))
	to, err2 := clock.ParseDate(q.Get("to"))
	if d == nil || err1 != nil || err2 != nil || from.IsZero() || to.IsZero() {
		back(w, r, "/reports", "Choose a sponsor and both dates")
		return
	}
	recs, err := a.S.DB.Records("play", clock.At(from, clock.DayStartHour*60), clock.At(to.AddDays(1), clock.DayStartHour*60))
	if err != nil {
		a.fail(w, err)
		return
	}
	type row struct {
		When     time.Time
		Prog     string
		Title    string
		PlayedMS int
		Full     bool
	}
	var rows []row
	full := 0
	for _, rec := range recs {
		p := rec.Play
		if p == nil || p.Deal != d.ID || !p.OnAir {
			continue
		}
		pn := p.Programme
		if pr := st.Programme(p.Programme); pr != nil {
			pn = pr.Name
		}
		title := p.Recording
		if x := st.Recording(p.Recording); x != nil {
			title = x.Title
		}
		rows = append(rows, row{p.Started, pn, title, p.PlayedMS, p.Completed})
		if p.Completed {
			full++
		}
	}
	if q.Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="RBM %s %s to %s.csv"`, d.Sponsor, from, to))
		cw := csv.NewWriter(w)
		cw.Write([]string{"Date", "Time", "Programme", "Recording", "Seconds", "Played in full"})
		for _, x := range rows {
			l := x.When.In(clock.Sydney)
			cw.Write([]string{l.Format("2006-01-02"), l.Format("15:04:05"), x.Prog, x.Title,
				fmt.Sprintf("%.1f", float64(x.PlayedMS)/1000), map[bool]string{true: "yes", false: "no"}[x.Full]})
		}
		cw.Flush()
		return
	}
	weeks := 0
	for w := clock.WeekOf(from); !w.After(to); w = w.AddDays(7) {
		weeks++
	}
	a.renderTitled(w, "sponsorreport", "Sponsor report", map[string]any{"D": d, "From": from, "To": to, "Rows": rows,
		"Full": full, "Quota": d.Quota, "Weeks": weeks}, &u)
}

// weekReport is the weekly management report (R60).
func (a *App) weekReport(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	now := a.S.Now()
	week := weekParam(r, now)
	rows, reasons, err := a.weekDelivery(st, week)
	if err != nil {
		a.fail(w, err)
		return
	}
	notices, err := a.noticesNotPlayed(st, week, now)
	if err != nil {
		a.fail(w, err)
		return
	}
	need, played, madeUp, lost := 0, 0, 0, 0
	for _, x := range rows {
		need += x.Need
		played += x.Played
		madeUp += x.MadeUp
		lost += x.Lost
	}
	// Recordings due to expire in the next 14 days.
	today := clock.BroadcastDay(now)
	var expiring []*model.Recording
	for _, rec := range st.Recordings {
		if rec.Status == "approved" && !rec.ValidTo.IsZero() && !rec.ValidTo.Before(today) && rec.ValidTo.Before(today.AddDays(14)) {
			expiring = append(expiring, rec)
		}
	}
	// Capacity used, from what aired.
	from := clock.WeekStart(week)
	plays, _ := a.S.DB.Plays(from, from.Add(7*24*time.Hour))
	counted := 0
	for _, p := range plays {
		if p.Counted && p.OnAir {
			counted += p.PlayedMS
		}
	}
	hours := 0
	for _, s := range plan.Slots(st, week, week.AddDays(6)) {
		if s.Sponsorship {
			hours++
		}
	}
	a.renderTitled(w, "weekreport", "Weekly report", map[string]any{"Week": week, "Prev": week.AddDays(-7), "Next": week.AddDays(7),
		"Rows": rows, "Reasons": reasons, "ReasonKeys": sortedKeys(reasons), "Notices": notices, "Need": need,
		"Played": played, "MadeUp": madeUp, "Lost": lost, "Expiring": expiring, "Counted": counted,
		"Capacity": hours * st.Settings.TargetCapMS, "EarlyStops": a.earlyStops(st, from, from.Add(7*24*time.Hour)), "Desk": a.deskProblems(st, from, from.Add(7*24*time.Hour))}, &u)
}

// ---------------------------------------------------------------- settings

type settingField struct {
	Key, Label, Help, Unit string
	Value                  string
}

func settingFields(s model.Settings) []settingField {
	return []settingField{
		{"targetCap", "Working target per clock hour", "Counted sponsorship per hour the planner aims for. Never above the 300 s legal limit.", "seconds", strconv.Itoa(s.TargetCapMS / 1000)},
		{"recovery", "Recovery period", "How long a missed spot may be made up after its hour.", "hours", strconv.Itoa(s.RecoveryHours)},
		{"repeatGap", "Promo repeat gap", "Minimum time between plays of the same promo for another programme. 0 allows repeats.", "minutes", strconv.Itoa(s.PromoRepeatGapMin)},
		{"promoMin", "Promos for other programmes each hour", "At least this many play every clock hour, in Automatic and Manual. Breaks include them; promos played from the buttons count too.", "per hour", strconv.Itoa(s.PromoMinPerHour)},
		{"lookahead", "Promo look-ahead", "Promote programmes airing within this many days.", "days", strconv.Itoa(s.PromoLookaheadDay)},
		{"breakEvery", "Suggest a break every", "The studio screen's suggested break length is what's left this hour shared between the breaks still to come, so presenters are nudged toward several short breaks instead of one long one. Late in the hour it suggests everything left.", "minutes", strconv.Itoa(s.BreakEveryMin)},
		{"sliderMin", "Break slider minimum", "", "seconds", strconv.Itoa(s.SliderMinMS / 1000)},
		{"sliderMax", "Break slider maximum", "", "seconds", strconv.Itoa(s.SliderMaxMS / 1000)},
		{"targetLufs", "Loudness target", "Every recording is played at this loudness. Changing it re-calculates every recording's gain.", "LUFS", fmt.Sprintf("%.1f", s.TargetLUFS)},
	}
}

func (a *App) settingsPage(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	hist, _ := a.S.DB.History("settings", 20)
	a.renderTitled(w, "settings", "Settings", map[string]any{"Fields": settingFields(st.Settings), "History": hist,
		"Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) settingsSave(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	s := st.Settings
	s.TargetCapMS = formInt(r, "targetCap") * 1000
	if s.TargetCapMS <= 0 || s.TargetCapMS > model.HardCapMS {
		back(w, r, "/settings", "The working target must be between 1 and 300 seconds (the legal limit).")
		return
	}
	s.RecoveryHours = formInt(r, "recovery")
	s.PromoRepeatGapMin = formInt(r, "repeatGap")
	s.PromoLookaheadDay = formInt(r, "lookahead")
	s.PromoMinPerHour = formInt(r, "promoMin")
	s.SliderMinMS = formInt(r, "sliderMin") * 1000
	s.BreakEveryMin = formInt(r, "breakEvery")
	if s.BreakEveryMin < 5 || s.BreakEveryMin > 60 {
		back(w, r, "/settings", "Suggest a break every: between 5 and 60 minutes (60 means one break an hour).")
		return
	}
	s.SliderMaxMS = formInt(r, "sliderMax") * 1000
	lufs := formFloat(r, "targetLufs")
	if s.PromoMinPerHour < 1 || s.PromoMinPerHour > 6 {
		back(w, r, "/settings", "Promos for other programmes each hour must be between 1 and 6.")
		return
	}
	if s.RecoveryHours < 1 || s.SliderMinMS < 10_000 || s.SliderMaxMS <= s.SliderMinMS || lufs > -5 || lufs < -40 {
		back(w, r, "/settings", "Check the values: recovery at least 1 hour, slider minimum at least 10 s and below the maximum, loudness between -40 and -5 LUFS.")
		return
	}
	regain := lufs != s.TargetLUFS
	s.TargetLUFS = lufs
	if err := a.S.DB.PutEntity("settings", "station", s, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	if regain {
		for _, rec := range st.Recordings {
			if rec.SHA256 != "" {
				rec.GainDB = audio.Gain(rec.LUFS, rec.PeakDB, lufs)
				a.S.DB.PutEntity("recording", rec.ID, rec, u.Name)
			}
		}
	}
	a.S.Replan()
	back(w, r, "/settings", "Saved. Studios receive the change within a minute.")
}

// ---------------------------------------------------------------- players

func (a *App) playersPage(w http.ResponseWriter, r *http.Request, u User) {
	players, err := a.S.DB.Players()
	if err != nil {
		a.fail(w, err)
		return
	}
	a.renderTitled(w, "players", "Players", map[string]any{"Players": players, "Now": a.S.Now(), "Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) playerSave(w http.ResponseWriter, r *http.Request, u User) {
	players, err := a.S.DB.Players()
	if err != nil {
		a.fail(w, err)
		return
	}
	for _, p := range players {
		if p.ID != r.PathValue("id") {
			continue
		}
		if m := r.FormValue("mode"); m == "on_air" || m == "test" {
			p.Mode = m
		}
		if e := r.FormValue("expected"); e == "" || e == "always" || e == "never" {
			p.ExpectedOnline = e
		}
		if err := a.S.DB.PutPlayer(p); err != nil {
			a.fail(w, err)
			return
		}
		mode := map[string]string{"on_air": "ON AIR", "test": "TEST MODE"}[p.Mode]
		back(w, r, "/players", fmt.Sprintf("Studio %s is now in %s. It takes effect on the next sync, within a minute.", p.Studio, mode))
		return
	}
	http.NotFound(w, r)
}

// ---------------------------------------------------------------- users

func (a *App) usersPage(w http.ResponseWriter, r *http.Request, u User) {
	hist, _ := a.S.DB.History(kindUser, 50)
	names := map[string]bool{}
	var users []User
	for _, c := range hist {
		if names[c.ID] {
			continue
		}
		names[c.ID] = true
		var x User
		if found, _ := a.S.DB.GetEntity(kindUser, c.ID, &x); found {
			users = append(users, x)
		}
	}
	a.renderTitled(w, "users", "Users", map[string]any{"Users": users, "Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) userSave(w http.ResponseWriter, r *http.Request, u User) {
	err := SetUser(a.S.DB, strings.TrimSpace(r.FormValue("name")), r.FormValue("role"), r.FormValue("password"), u.Name)
	if err != nil {
		back(w, r, "/users", err.Error())
		return
	}
	back(w, r, "/users", "Saved.")
}

var _ = store.KindDeal
