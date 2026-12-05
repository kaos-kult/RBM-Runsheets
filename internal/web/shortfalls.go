package web

import (
	"fmt"
	"sort"
	"strings"

	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/plan"
)

// shortfallRow is one "couldn't be planned" line on the dashboard, with the
// sponsor's name and what management could do about it.
type shortfallRow struct {
	plan.Shortfall
	Sponsor    string
	DealID     string // empty if the deal no longer exists
	Obligation string
	WeekOf     string // "Mon 30 Nov"
	Advice     string
	FixHref    string
	FixLabel   string
}

// stationFull is the dashboard note when shortfalls come from the whole
// station being full for the rest of the week, not from anything on the deals.
type stationFull struct {
	HoursLeft, Short, Deals int
}

// shortfallRows builds the table. hoursLeft is the sponsored hours left in
// the current week (from now), to tell "the station is full" from "this deal
// is boxed in".
func shortfallRows(st *model.Station, in []plan.Shortfall, today, week clock.Date, hoursLeft int) ([]shortfallRow, *stationFull) {
	var full stationFull
	var current []*model.Programme
	for _, p := range st.Programmes {
		if p.ActiveTo.IsZero() || !p.ActiveTo.Before(today) {
			current = append(current, p)
		}
	}
	var out []shortfallRow
	for _, sf := range in {
		r := shortfallRow{Shortfall: sf, Sponsor: sf.Deal, WeekOf: clock.At(sf.Week, 12*60).Format("Mon 2 Jan")}
		d := st.Deal(sf.Deal)
		if d == nil {
			r.Advice = "This deal no longer exists; the line goes at the next plan."
			out = append(out, r)
			continue
		}
		r.Sponsor, r.DealID, r.Obligation = d.Sponsor, d.ID, string(d.Obligation)
		r.FixHref, r.FixLabel = "/deals/"+d.ID, "Open the deal"
		r.Advice = advice(st, d, sf, current)
		// Limited to N per hour with only a few hours left in the week.
		if sf.Why == plan.WhyLimits && sf.Stage == "plan" && sf.Week == week && sf.Hours > 0 && sf.Hours >= hoursLeft-1 && d.Obligation != model.Contracted {
			r.Advice = fmt.Sprintf("Only %d sponsored hours are left this week and it plays at most %d an hour. Nothing to change unless it's this far short early in a week too; then raise “Most plays in one hour” or lower its plays.", hoursLeft, d.MaxPerHour)
		}
		// It could use (nearly) every hour left and they're all full: the
		// deal is fine, the week is just out of room.
		if sf.Why == plan.WhyFull && sf.Stage == "plan" && sf.Week == week && sf.Hours > 0 && sf.Hours >= hoursLeft-1 {
			full.Short += sf.Count
			full.Deals++
			switch d.Obligation {
			case model.Filler:
				r.Advice = "Nothing to do: filler only takes spare room."
			case model.Contracted:
				r.Advice = "The station is full (see above). If these plays can't be made up next week, tell the sponsor."
			default:
				r.Advice = "The station is full (see above). Nothing to change on the deal."
			}
		}
		if g := goneNames(d, current); g != "" {
			r.Advice = g + " matches no current programme (renamed or ended?): replace it on the deal. " + r.Advice
		}
		out = append(out, r)
	}
	rank := func(o string) int { return model.Obligation(o).Rank() }
	sort.SliceStable(out, func(i, j int) bool {
		if rank(out[i].Obligation) != rank(out[j].Obligation) {
			return rank(out[i].Obligation) < rank(out[j].Obligation)
		}
		return out[i].Count > out[j].Count
	})
	if full.Deals < 2 {
		return out, nil
	}
	full.HoursLeft = hoursLeft
	return out, &full
}

func advice(st *model.Station, d *model.Deal, sf plan.Shortfall, current []*model.Programme) string {
	filler := d.Obligation == model.Filler
	switch sf.Why {
	case plan.WhyDates:
		if len(d.EventDates) > 0 {
			return "Check its event dates and “days before each event”. If they're right, nothing to do: it plays in the run-up to each event."
		}
		return "Check its start and end dates. If the deal has finished, set its status to ended."
	case plan.WhyRecording:
		drafts := 0
		for _, rec := range st.Group(d.ID) {
			if rec.Status == "draft" {
				drafts++
			}
		}
		if drafts > 0 {
			return fmt.Sprintf("It has %d draft recording%s: listen and confirm on the deal's page. Only confirmed recordings are scheduled.", drafts, plural(drafts))
		}
		return "Upload its recording on the Recordings page (or check the recording's own dates)."
	case plan.WhyProgrammes:
		a := "Add programmes to “Only on these programmes”, or take some off “Never on these programmes”."
		if d.AllowedHours != "" {
			a += " Its hours (" + d.AllowedHours + ") also limit it."
		}
		return a
	case plan.WhyHours:
		return "Widen “Only between these hours” (now " + d.AllowedHours + "), or clear it."
	case plan.WhyLimits:
		return fmt.Sprintf("Raise “Most plays in one hour” (now %d) or “Most plays in one programme”, allow more programmes, or lower its plays to what fits.", d.MaxPerHour)
	case plan.WhyFull:
		switch {
		case filler:
			return "Nothing to do: filler only takes spare room, and there is none left."
		case d.Obligation == model.Contracted:
			return "These hours are oversold. Allow it more programmes or hours, or move a Target deal out of the same programmes; otherwise tell the sponsor before the week ends."
		}
		return "Allow it more programmes or hours, make it Contracted or raise its priority so it goes before others, or accept fewer plays this week."
	case plan.WhyRecovery:
		return fmt.Sprintf("These spots were missed on air and there was no room to make them up within %d hours. See Compliance for the skipped breaks; a longer Recovery period in Settings gives more room.", st.Settings.RecoveryHours)
	}
	if filler {
		return "Filler only takes spare room; usually nothing to do."
	}
	return "Open the deal and check its dates, programmes, hours and recordings."
}

// goneNames lists the deal's programme names that match no current programme.
func goneNames(d *model.Deal, current []*model.Programme) string {
	var gone []string
	lists := append(append(append([]string{}, d.AllowedProgrammes...), d.ExcludedProgrammes...), d.RequiredProgrammes...)
	for _, n := range lists {
		found := false
		for _, p := range current {
			if model.MatchesProgramme(p, []string{n}) {
				found = true
				break
			}
		}
		if !found {
			gone = append(gone, "“"+n+"”")
		}
	}
	return strings.Join(gone, ", ")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
