package player

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"rbm/internal/breaks"
	"rbm/internal/clock"
	"rbm/internal/model"
)

//go:embed studio.html
var studioHTML []byte

// ItemView is one item as the screen shows it.
type ItemView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	MS    int    `json:"ms"`
	Kind  string `json:"kind"` // sponsor / ID / promo / notice / opener / show start / button
}

// State is everything the studio screen shows (design 6.2).
type State struct {
	Now          time.Time  `json:"now"`
	Studio       string     `json:"studio"`
	TestMode     bool       `json:"testMode"`
	NoPlan       bool       `json:"noPlan"`
	OnAir        bool       `json:"onAir"`
	Programme    string     `json:"programme"`
	HourLabel    string     `json:"hourLabel"`
	Sponsorship  bool       `json:"sponsorship"`
	PromoMode    string     `json:"promoMode"`
	CountedMS    int        `json:"countedMs"`
	TargetMS     int        `json:"targetMs"`
	LeftCount    int        `json:"leftCount"`
	LeftMS       int        `json:"leftMs"`
	LeftLate     bool       `json:"leftLate"`
	Notices      []ItemView `json:"notices"`
	NoticeLate   bool       `json:"noticeLate"`
	ShowStart    []ItemView `json:"showStart"`
	ShowStartDue bool       `json:"showStartDue"` // not played 5 minutes in
	Card         *CardView  `json:"card"`
	SliderMin    int        `json:"sliderMin"`
	SliderMax    int        `json:"sliderMax"`
	SliderDef    int        `json:"sliderDefault"`
	NoticeOnly   bool       `json:"noticeOnly"` // the next break is a notice on its own, at a fixed length
	Playing      *PlayView  `json:"playing"`
	Own          []ItemView `json:"own"`
	Station      []ItemView `json:"station"`
	Promos       []ItemView `json:"promos"`
	Safety       []ItemView `json:"safety"`
	AudioOK      bool       `json:"audioOk"`
	SyncedAt     time.Time  `json:"syncedAt"`
	NotSynced    bool       `json:"notSynced"`
	Error        string     `json:"error"`
	ProblemSent  bool       `json:"problemSent"`
	VolumeWarn   string     `json:"volumeWarn"`
}

// CardView is the start-of-show card (R4e, R4h).
type CardView struct {
	Programme string     `json:"programme"`
	Mode      string     `json:"mode"`
	ShowStart []ItemView `json:"showStart"`
	Openers   []ItemView `json:"openers"`
}

// PlayView is the break on air (R5a).
type PlayView struct {
	Kind        string     `json:"kind"`
	Items       []ItemView `json:"items"`
	Index       int        `json:"index"`
	ItemLeftMS  int        `json:"itemLeftMs"`
	TotalLeftMS int        `json:"totalLeftMs"`
	Stopping    bool       `json:"stopping"` // Emergency stop: ending after this item
}

func kindLabel(g string, r *model.Recording) string {
	switch g {
	case "sponsor":
		return "sponsor"
	case "own ID":
		return "your ID"
	case "station ID":
		return "station ID"
	case "promo":
		return "promo"
	case "notice":
		return "notice"
	case "opener":
		return "opener"
	case "show start", "show_start":
		return "show start"
	}
	if r != nil && r.Kind == model.KindSafety {
		return "safety"
	}
	return "button"
}

func itemView(r *model.Recording, kind string) ItemView {
	return ItemView{ID: r.ID, Title: titleOf(r), MS: r.DurationMS, Kind: kind}
}

var labelWords = strings.NewReplacer("(original version)", "", "RBM ", "", "Program ", "", "Programme ", "", " Today", "",
	"Total Fire Ban", "Fire ban", " Female", " F", " Male", " M", "Content Warning", "Content warning",
	"(Language or Material)", "(language)", "Song Language Warning", "Song language warning")

// buttonLabel shortens a title for a button, keeping what tells buttons apart
// (e.g. "Total Fire Ban Today Female" becomes "Fire ban F").
func buttonLabel(r *model.Recording) string {
	return strings.Join(strings.Fields(labelWords.Replace(titleOf(r))), " ")
}

// PreviewView turns a built break into screen items.
func PreviewView(res breaks.Result) []ItemView {
	out := make([]ItemView, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, itemView(it.Recording, kindLabel(it.Group.String(), it.Recording)))
	}
	return out
}

// State builds the screen state.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := State{Now: e.now(), Studio: e.cfg.Studio, AudioOK: e.cfg.Out.OK(), SyncedAt: e.syncedAt,
		ProblemSent: !e.problem.IsZero() && e.cfg.Now().Sub(e.problem) < time.Minute}
	if !e.errAt.IsZero() && e.cfg.Now().Sub(e.errAt) < 30*time.Second {
		s.Error = e.lastErr
	}
	s.VolumeWarn = e.volWarn
	s.NotSynced = e.syncedAt.IsZero() || e.cfg.Now().Sub(e.syncedAt) > 3*time.Minute
	if e.stream != nil {
		p := e.stream.Progress(e.cfg.Out.LatencyMS())
		pv := &PlayView{Kind: e.playing, Index: p.Index, ItemLeftMS: p.ItemLeftMS, TotalLeftMS: p.TotalLeftMS, Stopping: e.stream.Stopping()}
		for _, c := range p.Clips {
			pv.Items = append(pv.Items, itemView(c.Rec, kindLabel(c.Group, c.Rec)))
		}
		s.Playing = pv
	}
	v, err := e.view()
	if err != nil {
		s.NoPlan = true
		return s
	}
	s.TestMode = e.testMode()
	st := v.st
	set := st.Settings
	s.TargetMS = set.TargetCapMS
	s.CountedMS = v.counted[v.hour]
	for _, r := range st.Recordings {
		if r.Status != "approved" || r.SHA256 == "" || !r.Usable(clock.BroadcastDay(v.now)) {
			continue
		}
		switch {
		case r.Kind == model.KindSafety:
			v := itemView(r, "safety")
			v.Title = buttonLabel(r)
			s.Safety = append(s.Safety, v)
		case r.Kind == model.KindStationID && r.Group == "":
			if t := strings.ToLower(r.Title); !strings.Contains(t, "codes of practice") {
				s.Station = append(s.Station, itemView(r, "station ID"))
			}
		}
	}
	sort.Slice(s.Safety, func(i, j int) bool { return s.Safety[i].Title < s.Safety[j].Title })
	if len(s.Station) > 6 {
		s.Station = s.Station[:6]
	}
	if !v.onAir {
		return s
	}
	s.OnAir = true
	s.Programme = v.occ.Programme.Name
	s.HourLabel = clock.Label(v.hour)
	s.Sponsorship = v.occ.Sponsorship
	s.PromoMode = string(v.mode)
	for _, r := range e.ownIDs(v) {
		s.Own = append(s.Own, itemView(r, "your ID"))
	}
	for i, r := range e.promos(v) {
		if i >= 8 {
			break
		}
		s.Promos = append(s.Promos, itemView(r, "promo"))
	}
	req := e.request(v, 0)
	def := breaks.Build(req)
	s.SliderMin, s.SliderMax, s.SliderDef = def.MinMS, set.SliderMaxMS, def.DefaultMS
	if def.NoticeOnly {
		s.SliderMax, s.NoticeOnly = def.MinMS, true
	}
	// What's left to play this hour, as the presenter sees it.
	for _, o := range v.leftToPlay {
		s.LeftCount++
		best := 0
		for _, r := range st.Group(o.Deal.ID) {
			if r.Usable(v.occ.Day) && r.DurationMS > best {
				best = r.DurationMS
			}
		}
		s.LeftMS += best
	}
	s.LeftLate = s.LeftCount > 0 && v.now.Sub(v.hour) > 45*time.Minute
	tookBreak := !v.firstBreak
	for _, d := range v.due {
		if d.Recording == nil {
			continue
		}
		switch d.Rule.Strength {
		case model.Notice:
			if tookBreak {
				s.Notices = append(s.Notices, itemView(d.Recording, "notice"))
			}
		case model.ShowStart:
			s.ShowStart = append(s.ShowStart, itemView(d.Recording, "show start"))
		}
	}
	s.NoticeLate = len(s.Notices) > 0 && v.occ.End.Sub(v.now) < 20*time.Minute
	s.ShowStartDue = len(s.ShowStart) > 0 && v.now.Sub(v.occ.Start) > 5*time.Minute
	if !v.acked && !e.dismiss[v.occKey] && e.playing == "" {
		card := &CardView{Programme: v.occ.Programme.Name, Mode: string(v.mode), ShowStart: s.ShowStart}
		for _, d := range v.due {
			if d.Recording != nil && d.Rule.Strength == model.Opener && v.firstBreak {
				card.Openers = append(card.Openers, itemView(d.Recording, "opener"))
			}
		}
		s.Card = card
	}
	return s
}

// ---------------------------------------------------------------- HTTP

// Handler serves the studio screen on 127.0.0.1 only (design 14). POSTs must
// carry a custom header, which a page on another site can't send without
// permission, so nothing outside the screen can start audio.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(studioHTML)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, e.State()) })
	post := func(path string, h func(r *http.Request) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-RBM-Studio") != "1" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			out, err := h(r)
			if err != nil {
				w.WriteHeader(http.StatusConflict)
				writeJSON(w, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, out)
		})
	}
	type reqBody struct {
		LengthMS int    `json:"lengthMs"`
		ID       string `json:"id"`
		Mode     string `json:"mode"`
		Play     bool   `json:"play"`
		Openers  bool   `json:"openers"`
		Kind     string `json:"kind"`
		Note     string `json:"note"`
		Show     string `json:"show"`
		Regular  bool   `json:"regular"`
		Now      bool   `json:"now"` // Emergency stop pressed again: cut at once
	}
	// Each request decodes into its own value; nothing is shared between requests.
	read := func(r *http.Request) (reqBody, error) {
		var b reqBody
		err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(&b)
		return b, err
	}
	post("/preview", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		res, err := e.Preview(body.LengthMS)
		if err != nil {
			return nil, err
		}
		leftOut := []string{}
		for _, l := range res.LeftOut {
			if l.Title != "" {
				leftOut = append(leftOut, l.Title+": "+l.Reason)
			}
		}
		return map[string]any{"items": PreviewView(res), "totalMs": res.TotalMS, "countedMs": res.CountedMS, "leftOut": leftOut, "noticeOnly": res.NoticeOnly}, nil
	})
	post("/start", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		return nil, e.StartBreak(body.LengthMS)
	})
	post("/instant", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		return nil, e.Instant(body.ID)
	})
	post("/stop", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		e.Stop(body.Now)
		return nil, nil
	})
	post("/mode", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		return nil, e.SetPromoMode(model.PromoMode(body.Mode))
	})
	post("/ack", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		return nil, e.Acknowledge(body.Play, body.Openers)
	})
	post("/problem", func(r *http.Request) (any, error) {
		body, err := read(r)
		if err != nil {
			return nil, err
		}
		note := strings.TrimSpace(body.Note)
		if len(note) > 1000 {
			note = note[:1000]
		}
		if body.Kind == "Wrong programme shown" {
			show := strings.TrimSpace(body.Show)
			if show == "" {
				return nil, errors.New("say which show you're presenting")
			}
			e.WrongProgramme(show, body.Regular, note)
			return nil, nil
		}
		if body.Kind == "Something else" && note == "" {
			return nil, errors.New("write what went wrong")
		}
		e.Problem(body.Kind, note)
		return nil, nil
	})
	mux.HandleFunc("GET /programmes", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, e.ProgrammeNames()) })
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
