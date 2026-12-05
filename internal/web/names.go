package web

import (
	"strings"

	"rbm/internal/model"
)

func kindName(k model.Kind) string {
	switch k {
	case model.KindSponsorship:
		return "Sponsorship"
	case model.KindStationID:
		return "Station ID"
	case model.KindProgrammeID:
		return "Show's own ID or intro"
	case model.KindProgrammePromo:
		return "Promo for a show"
	case model.KindCommunity:
		return "Community notice"
	case model.KindSafety:
		return "Safety message"
	}
	return string(k)
}

// groupNames are the recording groups that aren't deals (a deal's group is its ID).
var groupNames = map[string]string{
	"CNB":       "Community Noticeboard",
	"BMCC":      "BMCC notices",
	"ACK":       "Acknowledgement of Country",
	"WELCOME":   "Welcome to Country",
	"ANGLICARE": "Anglicare Pantry",
}

func groupName(code string) string {
	if n, ok := groupNames[code]; ok {
		return n
	}
	return code
}

var strengthName = map[model.Strength]string{
	model.ShowStart: "At the start of the show",
	model.Opener:    "First in the first break",
	model.Notice:    "In a break",
}

var variantName = map[string]string{
	"":           "none",
	"event_week": "event is this week",
	"day_before": "event is tomorrow",
	"event_day":  "event is today",
}

func stateName(s string) string {
	switch s {
	case "open":
		return "still to play"
	case "played":
		return "played"
	case "missed":
		return "missed"
	}
	return s
}

// studioName turns a player ID ("studio-B") into "Studio B".
func studioName(id string) string {
	if rest, ok := strings.CutPrefix(id, "studio-"); ok {
		return "Studio " + rest
	}
	return id
}
