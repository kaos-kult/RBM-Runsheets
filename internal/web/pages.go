package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"rbm/internal/audio"
	"rbm/internal/clock"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/plan"
	"rbm/internal/store"
)

func (a *App) station(w http.ResponseWriter) (*model.Station, bool) {
	st, err := a.S.DB.Station()
	if err != nil {
		a.fail(w, err)
		return nil, false
	}
	return st, true
}

// ---------------------------------------------------------------- dashboard

func (a *App) dashboard(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	now := a.S.Now()
	week := clock.WeekOf(clock.BroadcastDay(now))
	rows, _, err := a.weekDelivery(st, week)
	if err != nil {
		a.fail(w, err)
		return
	}
	players, _ := a.S.DB.Players()
	var shortfalls []plan.Shortfall
	raw, _ := a.S.DB.Meta("shortfalls")
	json.Unmarshal([]byte(raw), &shortfalls)
	plannedAt, _ := a.S.DB.Meta("planned_at")
	if t, err := time.Parse(time.RFC3339, plannedAt); err == nil {
		plannedAt = fmtLocal(t)
	}
	draftDeals, draftRecs := 0, 0
	for _, d := range st.Deals {
		if d.Status == "draft" {
			draftDeals++
		}
	}
	for _, rec := range st.Recordings {
		if rec.Status == "draft" {
			draftRecs++
		}
	}
	// Next week's weekly recordings (R33).
	next := week.AddDays(7)
	weekly := map[string]string{}
	for _, g := range []string{"CNB", "BMCC"} {
		if rec := st.Resolve(g, next); rec != nil {
			weekly[g] = rec.Title
		} else {
			weekly[g] = ""
		}
	}
	// Capacity: committed seconds over the next 7 days against the target (R61).
	all, _ := a.S.DB.AllotmentsBetween(clock.HourStart(now), now.Add(7*24*time.Hour))
	committed := 0
	for _, al := range all {
		if al.State != "missed" {
			committed += longest(st, al.Deal, clock.BroadcastDay(al.SlotStart))
		}
	}
	hours := 0
	for _, s := range plan.Slots(st, clock.BroadcastDay(now), clock.BroadcastDay(now).AddDays(6)) {
		if s.Sponsorship && !s.Start.Before(clock.HourStart(now)) {
			hours++
		}
	}
	pending, _ := a.S.DB.PendingNotifications()
	need, played := 0, 0
	for _, r := range rows {
		need += r.Need
		played += r.Played
	}
	left := 0
	for _, s := range plan.Slots(st, clock.BroadcastDay(now), week.AddDays(6)) {
		if s.Sponsorship && !s.Start.Before(clock.HourStart(now)) {
			left++
		}
	}
	shortRows, stationFull := shortfallRows(st, shortfalls, clock.BroadcastDay(now), week, left)
	a.renderTitled(w, "dashboard", "This week", map[string]any{
		"Week": week, "Rows": rows, "Players": players, "Shortfalls": shortRows, "StationFull": stationFull, "Reports": a.studioReports(now), "EarlyStops": a.earlyStops(st, clock.WeekStart(week), now.Add(time.Minute)), "Desk": a.deskProblems(st, clock.WeekStart(week), now.Add(time.Minute)), "DeskNow": a.deskNow(), "PlannedAt": plannedAt,
		"DraftDeals": draftDeals, "DraftRecs": draftRecs, "Weekly": weekly, "NextWeek": next,
		"Committed": committed, "Capacity": hours * st.Settings.TargetCapMS, "Pending": len(pending),
		"Need": need, "Played": played, "Now": now, "Msg": r.URL.Query().Get("msg"),
	}, &u)
}

// ---------------------------------------------------------------- deals

func (a *App) deals(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	rows, _, err := a.weekDelivery(st, clock.WeekOf(clock.BroadcastDay(a.S.Now())))
	if err != nil {
		a.fail(w, err)
		return
	}
	byDeal := map[string]DealRow{}
	for _, row := range rows {
		byDeal[row.Deal.ID] = row
	}
	deals := append([]*model.Deal(nil), st.Deals...)
	rank := map[string]int{"draft": 0, "active": 1, "paused": 2, "ended": 3}
	sort.SliceStable(deals, func(i, j int) bool {
		if rank[deals[i].Status] != rank[deals[j].Status] {
			return rank[deals[i].Status] < rank[deals[j].Status]
		}
		return deals[i].Quota > deals[j].Quota
	})
	versions := map[string]int{}
	for _, rec := range st.Recordings {
		if rec.Kind == model.KindSponsorship && rec.Status == "approved" {
			versions[rec.Group]++
		}
	}
	a.renderTitled(w, "deals", "Deals", map[string]any{"Deals": deals, "Week": byDeal, "Versions": versions,
		"Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) dealForm(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	d := st.Deal(id)
	if id == "new" {
		d = &model.Deal{Obligation: model.Target, QuotaKind: "week", Status: "active", MaxPerHour: 1, Counts: true}
	}
	if d == nil {
		http.NotFound(w, r)
		return
	}
	history, _ := a.S.DB.History("deal", 200)
	var mine []store.Change
	for _, c := range history {
		if c.ID == d.ID && len(mine) < 10 {
			mine = append(mine, c)
		}
	}
	opts, lists := programmePicks(st, d, clock.BroadcastDay(a.S.Now()))
	a.renderTitled(w, "deal", "Deal", map[string]any{"D": d, "New": id == "new", "Recordings": st.Group(d.ID),
		"History": mine, "Msg": r.URL.Query().Get("msg"), "ProgOptions": opts, "ProgLists": lists}, &u)
}

// progOption is one programme a deal can be limited to: shows that share a
// name (a breakfast on several days) are one choice, as the planner matches by name.
type progOption struct{ Name, When string }

// progPick is a programme already on one of a deal's lists.
type progPick struct {
	Name    string
	Unknown bool // matches no current programme (renamed or ended)
}

// progList is one of a deal's programme lists, as the deal page shows it.
type progList struct {
	Field, Label, Help string
	Picks              []progPick
}

func programmePicks(st *model.Station, d *model.Deal, today clock.Date) ([]progOption, []progList) {
	days := map[string][]string{}
	var current []*model.Programme
	for _, p := range st.Programmes {
		if !p.ActiveTo.IsZero() && p.ActiveTo.Before(today) {
			continue
		}
		current = append(current, p)
		day := p.Weekday
		if len(day) > 3 {
			day = day[:3]
		}
		days[p.Name] = append(days[p.Name], day+" "+p.Start)
	}
	var opts []progOption
	for name, when := range days {
		opts = append(opts, progOption{name, strings.Join(when, ", ")})
	}
	sort.Slice(opts, func(i, j int) bool { return strings.ToLower(opts[i].Name) < strings.ToLower(opts[j].Name) })
	picks := func(names []string) []progPick {
		var out []progPick
		for _, n := range names {
			known := false
			for _, p := range current {
				if model.MatchesProgramme(p, []string{n}) {
					known = true
					break
				}
			}
			out = append(out, progPick{n, !known})
		}
		return out
	}
	return opts, []progList{
		{"allowed", "Only on these programmes", "Leave empty for any programme.", picks(d.AllowedProgrammes)},
		{"excluded", "Never on these programmes", "", picks(d.ExcludedProgrammes)},
		{"required", "Always on these programmes", "Placed in each airing of these first, while it has plays left.", picks(d.RequiredProgrammes)},
	}
}

var idRx = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (a *App) dealSave(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var d model.Deal
	if old := st.Deal(id); old != nil {
		d = *old
	} else if id == "new" {
		d.ID = "D" + strings.ToUpper(idRx.ReplaceAllString(r.FormValue("sponsor"), ""))
		if len(d.ID) > 14 {
			d.ID = d.ID[:14]
		}
		if st.Deal(d.ID) != nil {
			d.ID += time.Now().Format("0405")
		}
	} else {
		http.NotFound(w, r)
		return
	}
	d.Sponsor = strings.TrimSpace(r.FormValue("sponsor"))
	d.CompetitorGroup = strings.TrimSpace(r.FormValue("competitor"))
	d.Obligation = model.Obligation(r.FormValue("obligation"))
	d.Priority = formInt(r, "priority")
	d.QuotaKind = r.FormValue("quotaKind")
	d.Quota = formInt(r, "quota")
	d.Status = r.FormValue("status")
	d.MaxPerHour = formInt(r, "maxPerHour")
	d.MaxPerProgramme = formInt(r, "maxPerProgramme")
	d.AllowedProgrammes = formList(r, "allowed")
	d.ExcludedProgrammes = formList(r, "excluded")
	d.AllowedHours = strings.TrimSpace(r.FormValue("hours"))
	d.RequiredProgrammes = formList(r, "required")
	d.LeadDays = formInt(r, "leadDays")
	d.Counts = r.FormValue("counts") == "on"
	var err error
	if d.Start, err = formDate(r, "start"); err != nil {
		back(w, r, "/deals/"+id, "Start date: use YYYY-MM-DD")
		return
	}
	if d.End, err = formDate(r, "end"); err != nil {
		back(w, r, "/deals/"+id, "End date: use YYYY-MM-DD")
		return
	}
	d.EventDates = nil
	for _, s := range formList(r, "events") {
		e, err := clock.ParseDate(s)
		if err != nil {
			back(w, r, "/deals/"+id, "Event dates: use YYYY-MM-DD separated by ;")
			return
		}
		d.EventDates = append(d.EventDates, e)
	}
	if d.Sponsor == "" || d.Quota < 0 {
		back(w, r, "/deals/"+id, "A sponsor name and a quota are needed")
		return
	}
	// Check the deal is valid before saving it.
	trial := *st
	trial.Deals = append([]*model.Deal{&d}, without(st.Deals, d.ID)...)
	if err := trial.Prepare(); err != nil {
		back(w, r, "/deals/"+id, err.Error())
		return
	}
	if err := a.S.DB.PutEntity("deal", d.ID, d, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	// A deal's recordings count toward the limit exactly when the deal does (R13).
	for _, rec := range st.Group(d.ID) {
		if rec.Kind == model.KindSponsorship && rec.Counts != d.Counts {
			rec.Counts = d.Counts
			a.S.DB.PutEntity("recording", rec.ID, rec, u.Name)
		}
	}
	a.S.Replan()
	back(w, r, "/deals/"+d.ID, "Saved. The plan has been updated.")
}

func without(ds []*model.Deal, id string) []*model.Deal {
	var out []*model.Deal
	for _, d := range ds {
		if d.ID != id {
			out = append(out, d)
		}
	}
	return out
}

func (a *App) dealConfirm(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	d := st.Deal(r.PathValue("id"))
	if d == nil {
		http.NotFound(w, r)
		return
	}
	d.Status = "active"
	if err := a.S.DB.PutEntity("deal", d.ID, d, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/deals", d.Sponsor+" confirmed and now scheduled.")
}

// ---------------------------------------------------------------- recordings

var kinds = []model.Kind{model.KindSponsorship, model.KindStationID, model.KindProgrammeID, model.KindProgrammePromo,
	model.KindCommunity, model.KindSafety}

func (a *App) recordings(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind, status, search := q.Get("kind"), q.Get("status"), strings.ToLower(q.Get("q"))
	var list []*model.Recording
	for _, rec := range st.Recordings {
		if kind != "" && string(rec.Kind) != kind {
			continue
		}
		if status != "" && rec.Status != status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(rec.Title+" "+rec.Group+" "+rec.ID), search) {
			continue
		}
		list = append(list, rec)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		return list[i].Title < list[j].Title
	})
	names := map[string]string{}
	for _, d := range st.Deals {
		names[d.ID] = d.Sponsor
	}
	for _, p := range st.Programmes {
		names[p.ID] = p.Name
	}
	today := clock.BroadcastDay(a.S.Now())
	next := clock.WeekOf(today).AddDays(7)
	drafts := 0 // listed drafts that have audio, so can be confirmed
	for _, rec := range list {
		if rec.Status == "draft" && rec.SHA256 != "" {
			drafts++
		}
	}
	a.renderTitled(w, "recordings", "Recordings", map[string]any{"List": list, "Kinds": kinds, "Kind": kind, "Drafts": drafts,
		"Status": status, "Q": q.Get("q"), "Names": names, "Deals": st.Deals, "Programmes": st.Programmes,
		"NextMon": next, "NextSun": next.AddDays(6), "Target": st.Settings.TargetLUFS, "Today": today,
		"Msg": q.Get("msg")}, &u)
}

func (a *App) recordingUpload(w http.ResponseWriter, r *http.Request, u User) {
	if err := r.ParseMultipartForm(100 << 20); err != nil {
		back(w, r, "/recordings", "Upload failed: "+err.Error())
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		back(w, r, "/recordings", "Choose a file to upload")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 100<<20))
	if err != nil {
		a.fail(w, err)
		return
	}
	facts, err := audio.Inspect(data)
	if err != nil {
		back(w, r, "/recordings", hdr.Filename+": "+err.Error())
		return
	}
	st, ok := a.station(w)
	if !ok {
		return
	}
	sha, err := a.S.StoreAudio(data)
	if err != nil {
		a.fail(w, err)
		return
	}
	for _, rec := range st.Recordings {
		if rec.SHA256 == sha {
			back(w, r, "/recordings/"+rec.ID, "That audio is already here as "+rec.Title)
			return
		}
	}
	rec := &model.Recording{
		ID:         "R" + time.Now().Format("060102150405"),
		SHA256:     sha,
		SourceFile: hdr.Filename,
		Kind:       model.Kind(r.FormValue("kind")),
		Group:      strings.TrimSpace(r.FormValue("group")),
		Programme:  r.FormValue("programme"),
		Title:      strings.TrimSpace(r.FormValue("title")),
		Voice:      r.FormValue("voice"),
		Variant:    r.FormValue("variant"),
		DurationMS: facts.DurationMS, LUFS: facts.LUFS, PeakDB: facts.PeakDB,
		GainDB: audio.Gain(facts.LUFS, facts.PeakDB, st.Settings.TargetLUFS),
		Status: "draft", Weight: 1,
	}
	if rec.Title == "" {
		rec.Title = strings.TrimSuffix(hdr.Filename, ".mp3")
	}
	if rec.ValidFrom, err = formDate(r, "from"); err != nil {
		back(w, r, "/recordings", "Valid from: use YYYY-MM-DD")
		return
	}
	if rec.ValidTo, err = formDate(r, "to"); err != nil {
		back(w, r, "/recordings", "Valid to: use YYYY-MM-DD")
		return
	}
	if d := st.Deal(rec.Group); d != nil && rec.Kind == model.KindSponsorship {
		rec.Counts = d.Counts
	}
	if r.FormValue("approve") == "on" {
		rec.Status = "approved"
	}
	if err := a.S.DB.PutEntity("recording", rec.ID, rec, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/recordings/"+rec.ID, fmt.Sprintf("Uploaded: %s, %.1f s, %.1f LUFS (played at %+.1f dB).",
		rec.Title, float64(rec.DurationMS)/1000, rec.LUFS, rec.GainDB))
}

func (a *App) recordingForm(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	rec := st.Recording(r.PathValue("id"))
	if rec == nil {
		http.NotFound(w, r)
		return
	}
	a.renderTitled(w, "recording", "Recording", map[string]any{"R": rec, "Kinds": kinds, "Deals": st.Deals,
		"Groups": recordingGroups(st), "Programmes": st.Programmes, "Msg": r.URL.Query().Get("msg")}, &u)
}

func (a *App) recordingSave(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	rec := st.Recording(r.PathValue("id"))
	if rec == nil {
		http.NotFound(w, r)
		return
	}
	var err error
	rec.Title = strings.TrimSpace(r.FormValue("title"))
	rec.Kind = model.Kind(r.FormValue("kind"))
	rec.Group = strings.TrimSpace(r.FormValue("group"))
	rec.Programme = r.FormValue("programme")
	rec.Voice = r.FormValue("voice")
	rec.Variant = r.FormValue("variant")
	rec.Weight = formFloat(r, "weight")
	rec.Featured = formFloat(r, "featured")
	if rec.ValidFrom, err = formDate(r, "from"); err != nil {
		back(w, r, "/recordings/"+rec.ID, "Valid from: use YYYY-MM-DD")
		return
	}
	if rec.ValidTo, err = formDate(r, "to"); err != nil {
		back(w, r, "/recordings/"+rec.ID, "Valid to: use YYYY-MM-DD")
		return
	}
	switch rec.Kind {
	case model.KindSponsorship:
		if d := st.Deal(rec.Group); d != nil {
			rec.Counts = d.Counts
		}
	default:
		rec.Counts = r.FormValue("counts") == "on"
	}
	// Only uncounted station IDs can open a break.
	rec.BreakID = r.FormValue("breakId") == "on" && rec.Kind == model.KindStationID && !rec.Counts
	if err := a.S.DB.PutEntity("recording", rec.ID, rec, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/recordings/"+rec.ID, "Saved.")
}

func (a *App) recordingStatus(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	rec := st.Recording(r.PathValue("id"))
	s := r.FormValue("status")
	if rec == nil || (s != "approved" && s != "retired" && s != "draft") {
		http.NotFound(w, r)
		return
	}
	rec.Status = s
	if err := a.S.DB.PutEntity("recording", rec.ID, rec, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	to := r.FormValue("back")
	if !strings.HasPrefix(to, "/recordings") {
		to = "/recordings"
	}
	back(w, r, to, rec.Title+": "+s+".")
}

// recordingsConfirm approves every listed draft at once (after an import).
func (a *App) recordingsConfirm(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	r.ParseForm()
	n := 0
	for _, id := range r.Form["id"] {
		if rec := st.Recording(id); rec != nil && rec.Status == "draft" && rec.SHA256 != "" {
			rec.Status = "approved"
			if err := a.S.DB.PutEntity("recording", rec.ID, rec, u.Name); err != nil {
				a.fail(w, err)
				return
			}
			n++
		}
	}
	a.S.Replan()
	back(w, r, "/recordings?status=draft", fmt.Sprintf("%d recordings confirmed.", n))
}

var shaRx = regexp.MustCompile(`^[0-9a-f]{64}$`)

// audio serves a recording for the Listen button.
func (a *App) audio(w http.ResponseWriter, r *http.Request, u User) {
	sha := r.PathValue("sha")
	if !shaRx.MatchString(sha) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(link.AudioPath(a.S.AudioDir, sha))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, _ := f.Stat()
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, sha, fi.ModTime(), f)
}

// ---------------------------------------------------------------- programmes

func (a *App) programmes(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	order := map[string]int{"Monday": 0, "Tuesday": 1, "Wednesday": 2, "Thursday": 3, "Friday": 4, "Saturday": 5, "Sunday": 6}
	progs := append([]*model.Programme(nil), st.Programmes...)
	sort.SliceStable(progs, func(i, j int) bool {
		if order[progs[i].Weekday] != order[progs[j].Weekday] {
			return order[progs[i].Weekday] < order[progs[j].Weekday]
		}
		return progs[i].StartMin < progs[j].StartMin
	})
	today := clock.BroadcastDay(a.S.Now())
	var running, ended []*model.Programme
	for _, p := range progs {
		if !p.ActiveTo.IsZero() && p.ActiveTo.Before(today) {
			ended = append(ended, p)
		} else {
			running = append(running, p)
		}
	}
	progs = running
	var changes []model.ProgrammeChange
	for _, c := range st.Changes {
		if !c.Date.Before(today.AddDays(-7)) {
			changes = append(changes, c)
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Date.Before(changes[j].Date) })
	names := map[string]string{}
	for _, p := range st.Programmes {
		names[p.ID] = p.Name
	}
	ids := map[string]int{}
	for _, d := range st.DueRules {
		for _, p := range d.Programmes {
			ids[p]++
		}
	}
	a.renderTitled(w, "programmes", "Programmes", map[string]any{"Programmes": progs, "Changes": changes, "Names": names,
		"Rules": ids, "Today": today, "Msg": r.URL.Query().Get("msg"), "Guide": a.S.GuideState(), "Ended": ended}, &u)
}

// guideCheck reads the website's program guide now (design 4.7).
func (a *App) guideCheck(w http.ResponseWriter, r *http.Request, u User) {
	res, err := a.S.SyncGuide(r.Context(), false)
	switch {
	case err != nil:
		back(w, r, "/programmes", "Couldn't read the website's program guide: "+err.Error())
	case a.S.GuideState().Held != nil:
		back(w, r, "/programmes", "The website's guide was read. Its changes are waiting for you below.")
	case len(res.Changes) == 0:
		back(w, r, "/programmes", "The website's guide was read. Nothing has changed.")
	default:
		back(w, r, "/programmes", fmt.Sprintf("The website's guide was read and %d change(s) applied.", len(res.Changes)))
	}
}

func (a *App) guideApply(w http.ResponseWriter, r *http.Request, u User) {
	res, err := a.S.ApplyHeldGuide()
	if err != nil {
		back(w, r, "/programmes", err.Error())
		return
	}
	back(w, r, "/programmes", fmt.Sprintf("Applied %d change(s) from the website. The plan has been updated.", len(res.Changes)))
}

func (a *App) guideIgnore(w http.ResponseWriter, r *http.Request, u User) {
	a.S.IgnoreHeldGuide()
	back(w, r, "/programmes", "Ignored for now. The next hourly check looks again, so fix the website if it's wrong.")
}

func (a *App) programmeForm(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	p := st.Programme(id)
	if id == "new" {
		p = &model.Programme{Weekday: "Monday", Start: "09:00", End: "11:00", Studio: "A", Sponsorship: true, PromoMode: model.Automatic}
	}
	if p == nil {
		http.NotFound(w, r)
		return
	}
	var rules []*model.DueRule
	for _, d := range st.DueRules {
		if d.Applies(p) && len(d.Programmes) > 0 {
			rules = append(rules, d)
		}
	}
	titles := map[string]string{}
	for _, rec := range st.Recordings {
		titles[rec.ID] = rec.Title
	}
	var own []*model.Recording
	for _, rec := range st.Recordings {
		if rec.Programme == p.ID {
			own = append(own, rec)
		}
	}
	today := clock.BroadcastDay(a.S.Now())
	a.renderTitled(w, "programme", "Programme", map[string]any{"P": p, "New": id == "new", "Rules": rules, "Titles": titles,
		"Own": own, "Msg": r.URL.Query().Get("msg"), "Ended": p != nil && !p.ActiveTo.IsZero() && p.ActiveTo.Before(today)}, &u)
}

// programmeEnd ends a programme from today, or brings an ended one back.
// Nothing is deleted: its plays, reports and due rules still refer to it.
func (a *App) programmeEnd(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	old := st.Programme(r.PathValue("id"))
	if old == nil {
		http.NotFound(w, r)
		return
	}
	p := *old
	today := clock.BroadcastDay(a.S.Now())
	msg := ""
	if r.FormValue("back") == "1" {
		p.ActiveTo = clock.Date{}
		msg = p.Name + " is back in the grid."
	} else {
		p.ActiveTo = today.AddDays(-1)
		msg = p.Name + " has ended. It no longer airs from today, and its spots move to other programmes."
	}
	if err := a.S.DB.PutEntity("programme", p.ID, p, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	to := r.FormValue("to")
	if to != "/programmes" && to != "/programmes/"+p.ID {
		to = "/programmes" // only ever back to our own pages
	}
	back(w, r, to, msg)
}

func (a *App) programmeSave(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var p model.Programme
	if old := st.Programme(id); old != nil {
		p = *old
	} else if id == "new" {
		p.ID = strings.ToUpper(r.FormValue("weekday"))
		if len(p.ID) > 3 {
			p.ID = p.ID[:3]
		}
		p.ID += "-" + strings.ReplaceAll(r.FormValue("start"), ":", "")
		p.PromoMode = model.Automatic // R4c
		if st.Programme(p.ID) != nil {
			back(w, r, "/programmes/new", "A programme already starts then: "+p.ID)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	// A programme from the website guide takes its name, day and times from there.
	if p.GuideID == "" {
		p.Name = strings.TrimSpace(r.FormValue("name"))
		p.Weekday = r.FormValue("weekday")
		p.Start = strings.TrimSpace(r.FormValue("start"))
		p.End = strings.TrimSpace(r.FormValue("end"))
	}
	p.Studio = r.FormValue("studio")
	p.Sponsorship = r.FormValue("sponsorship") == "on"
	var err error
	if p.ActiveFrom, err = formDate(r, "activeFrom"); err != nil {
		back(w, r, "/programmes/"+id, "Active from: use YYYY-MM-DD")
		return
	}
	if p.ActiveTo, err = formDate(r, "activeTo"); err != nil {
		back(w, r, "/programmes/"+id, "Active to: use YYYY-MM-DD")
		return
	}
	trial := *st
	trial.Programmes = []*model.Programme{&p}
	if err := trial.Prepare(); err != nil || p.Name == "" {
		msg := "A name is needed"
		if err != nil {
			msg = err.Error()
		}
		back(w, r, "/programmes/"+id, msg)
		return
	}
	if err := a.S.DB.PutEntity("programme", p.ID, p, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/programmes/"+p.ID, "Saved. The plan has been updated.")
}

func (a *App) programmeResetMode(w http.ResponseWriter, r *http.Request, u User) {
	st, ok := a.station(w)
	if !ok {
		return
	}
	p := st.Programme(r.PathValue("id"))
	if p == nil {
		http.NotFound(w, r)
		return
	}
	p.PromoMode = model.PromoMode(r.FormValue("mode"))
	if p.PromoMode != model.Manual {
		p.PromoMode = model.Automatic
	}
	p.PromoSetAt = a.S.Now()
	p.PromoSetBy = u.Name
	if err := a.S.DB.PutEntity("programme", p.ID, p, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	back(w, r, "/programmes", fmt.Sprintf("%s set to %s. It reaches the studios within a minute.", p.Name, p.PromoMode))
}

func (a *App) changeAdd(w http.ResponseWriter, r *http.Request, u User) {
	d, err := formDate(r, "date")
	kind := r.FormValue("kind")
	prog := r.FormValue("programme")
	if err != nil || d.IsZero() || prog == "" || (kind != "cancelled" && kind != "special") {
		back(w, r, "/programmes", "Choose a date, a programme and a change")
		return
	}
	c := model.ProgrammeChange{Date: d, Programme: prog, Kind: kind}
	if err := a.S.DB.PutEntity("programme_change", d.String()+"|"+prog, c, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/programmes", "Change recorded. Spots left in those hours move to other hours.")
}

func (a *App) changeDelete(w http.ResponseWriter, r *http.Request, u User) {
	if err := a.S.DB.DeleteEntity("programme_change", r.FormValue("key"), u.Name); err != nil {
		a.fail(w, err)
		return
	}
	a.S.Replan()
	back(w, r, "/programmes", "Change removed.")
}

// recordingGroups lists the groups that aren't deals: the known ones and any
// other a recording already uses, so editing a recording never drops its group.
func recordingGroups(st *model.Station) []string {
	seen := map[string]bool{}
	var out []string
	for code := range groupNames {
		seen[code] = true
		out = append(out, code)
	}
	for _, rec := range st.Recordings {
		if rec.Group != "" && !seen[rec.Group] && st.Deal(rec.Group) == nil {
			seen[rec.Group] = true
			out = append(out, rec.Group)
		}
	}
	sort.Slice(out, func(i, j int) bool { return groupName(out[i]) < groupName(out[j]) })
	return out
}
