package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"rbm/internal/desk"
	"rbm/internal/model"
)

// dealtWith starts the log note that marks a studio report as handled.
const dealtWith = "Dealt with"

// studioReport is a problem reported from a studio screen, for the dashboard.
type studioReport struct {
	Player string
	Seq    int64
	At     time.Time
	Studio string
	What   string
	Detail string
	Advice string
}

// studioReports lists problems from the studios in the last 14 days that
// nobody has marked as dealt with, newest first.
func (a *App) studioReports(now time.Time) []studioReport {
	recs, err := a.S.DB.Records("event", now.Add(-14*24*time.Hour), now.Add(time.Minute))
	if err != nil {
		return nil
	}
	notes, _ := a.S.DB.Notes()
	var out []studioReport
	for _, r := range recs {
		if r.Event == nil || (r.Event.Kind != "fault" && r.Event.Kind != "wrong_programme") {
			continue
		}
		done := false
		for _, n := range notes[fmt.Sprintf("%s|%d", r.Player, r.Seq)] {
			if strings.HasPrefix(n, dealtWith) {
				done = true
			}
		}
		if done {
			continue
		}
		rep := studioReport{Player: r.Player, Seq: r.Seq, At: r.At, Studio: studioName(r.Player), What: r.Event.Value, Detail: r.Event.Note}
		if r.Event.Kind == "wrong_programme" {
			rep.What = "Wrong programme on screen"
			if strings.Contains(r.Event.Note, "regular weekly slot") {
				rep.Advice = "Correct the show's day or time in the website's program guide (it updates here within the hour), or on Programmes if it isn't on the website. Check which studio it's set to as well."
			} else {
				rep.Advice = "A one-off: nothing to change in the schedule. If the scheduled show didn't air, record it under Programmes → One-off changes."
			}
		} else if rep.What == "" {
			rep.What = "Problem reported"
		}
		out = append(out, rep)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (a *App) reportDone(w http.ResponseWriter, r *http.Request, u User) {
	seq, _ := strconv.ParseInt(r.FormValue("seq"), 10, 64)
	player := r.FormValue("player")
	if seq == 0 || player == "" {
		back(w, r, "/", "That report wasn't found.")
		return
	}
	note := dealtWith
	if extra := strings.TrimSpace(r.FormValue("note")); extra != "" {
		note += ": " + extra
	}
	if err := a.S.DB.AddNote(player, seq, note, u.Name); err != nil {
		a.fail(w, err)
		return
	}
	back(w, r, "/", "Marked as dealt with. It stays in the log with your note.")
}

// earlyStop is one programme's breaks stopped early with Emergency stop.
type earlyStop struct {
	Programme string
	Count     int
	Last      time.Time
	LastNote  string
}

// earlyStops counts breaks stopped early, per programme, between from and to
// (decided 19 Dec 2026). Emergency stop is for emergencies; a programme
// that stops breaks often is a presenter to have a word with.
func (a *App) earlyStops(st *model.Station, from, to time.Time) []earlyStop {
	recs, err := a.S.DB.Records("event", from, to)
	if err != nil {
		return nil
	}
	by := map[string]*earlyStop{}
	for _, r := range recs {
		if r.Event == nil || r.Event.Kind != "break_stopped" {
			continue
		}
		name := r.Event.Programme
		if p := st.Programme(name); p != nil {
			name = p.Name
		}
		if name == "" {
			name = "(no programme)"
		}
		e := by[name]
		if e == nil {
			e = &earlyStop{Programme: name}
			by[name] = e
		}
		e.Count++
		if r.At.After(e.Last) {
			e.Last, e.LastNote = r.At, r.Event.Note
		}
	}
	var out []earlyStop
	for _, e := range by {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Programme < out[j].Programme
	})
	return out
}

// deskProblem is a sponsor read or notice that went out with the studio
// desk's PC channel off or faded down (Forum IP bridge, added 20 Dec 2026).
type deskProblem struct {
	When      time.Time
	Studio    string
	Programme string
	Title     string
	Problem   string
}

// deskSummary is how many plays were checked against the desk, and the
// ones that went out with the PC channel down.
type deskSummary struct {
	On        bool // the desk check is set up
	Checked   int
	Unchecked int // plays while the bridge or console couldn't be read
	Problems  []deskProblem
}

// deskProblems lists counted plays and notices between from and to that
// the desk check found off or faded down.
func (a *App) deskProblems(st *model.Station, from, to time.Time) deskSummary {
	cfg, _ := a.S.DeskNow()
	out := deskSummary{On: cfg.URL != ""}
	if !out.On {
		return out
	}
	checks, err := a.S.DB.DeskChecks(from, to)
	if err != nil || len(checks) == 0 {
		return out
	}
	recs, err := a.S.DB.Records("play", from, to)
	if err != nil {
		return out
	}
	for _, r := range recs {
		p := r.Play
		b, ok := checks[fmt.Sprintf("%s/%d", r.Player, r.Seq)]
		if p == nil || !ok || !(p.Counted || p.Kind == model.KindCommunity) {
			continue
		}
		var c desk.Check
		if json.Unmarshal(b, &c) != nil {
			continue
		}
		if !c.Checked() {
			out.Unchecked++
			continue
		}
		out.Checked++
		if c.Problem == "" {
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
		out.Problems = append(out.Problems, deskProblem{p.Started, p.Studio, pn, title, c.Problem})
	}
	return out
}

// deskNow describes the studio desk as last read, for the dashboard.
func (a *App) deskNow() string {
	cfg, smp := a.S.DeskNow()
	switch {
	case cfg.URL == "":
		return ""
	case smp.At.IsZero():
		return "not read yet"
	case smp.Err != "":
		return smp.Err
	case !smp.On:
		return cfg.Channel + " channel off"
	}
	s := fmt.Sprintf("%s channel on, fader %.0f dB", cfg.Channel, desk.DB(smp.Raw))
	if !smp.OnAir {
		s += ", not sent to program"
	}
	return s
}
