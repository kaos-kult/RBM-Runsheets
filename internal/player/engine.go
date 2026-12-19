package player

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"rbm/internal/breaks"
	"rbm/internal/clock"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/plan"
	"rbm/internal/store"
)

// Config wires the engine to the rest of the player.
type Config struct {
	ID, Studio, Version string
	Store               *store.Player
	AudioDir            string
	Out                 Output
	Now                 func() time.Time // the PC's own clock
	Log                 *log.Logger
}

// Engine is the studio player's state and actions (design 5 and 6).
type Engine struct {
	cfg Config

	mu       sync.Mutex
	bundle   *link.Bundle
	pending  *link.Bundle // applied when the break ends (R44)
	relay    *link.Relay
	peer     *link.PeerSummary
	peerAt   time.Time
	offset   time.Duration // server clock minus this PC's clock (design 13)
	syncedAt time.Time
	records  []model.LogRecord // this player's log, last ~36 h
	override map[string]promoOverride
	dismiss  map[string]bool // start-of-show cards closed with "Later"

	stream  *Stream
	playing string // "" / break / button / show_start
	starts  map[int]time.Time
	clips   map[string]*Clip
	lastErr string
	errAt   time.Time
	problem time.Time
	device  string // default output's name, from the Windows check
	volWarn string // set while Windows volume is below 100% or muted
}

type promoOverride struct {
	Mode model.PromoMode
	At   time.Time
}

// New starts an engine from what the player has stored.
func New(cfg Config) (*Engine, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = log.New(os.Stderr, "rbm player ", log.LstdFlags)
	}
	e := &Engine{cfg: cfg, override: map[string]promoOverride{}, dismiss: map[string]bool{}, clips: map[string]*Clip{}}
	if raw, ver := cfg.Store.Bundle(); ver != "" {
		var b link.Bundle
		if err := json.Unmarshal(raw, &b); err == nil && b.Station != nil && b.Station.Prepare() == nil {
			e.bundle = &b
		}
	}
	if raw := cfg.Store.Relay(); len(raw) > 0 {
		var r link.Relay
		if json.Unmarshal(raw, &r) == nil {
			e.relay = &r
		}
	}
	if v := cfg.Store.Meta("clock_offset_ms"); v != "" {
		ms, _ := strconv.ParseInt(v, 10, 64)
		e.offset = time.Duration(ms) * time.Millisecond
	}
	json.Unmarshal([]byte(cfg.Store.Meta("promo_overrides")), &e.override)
	recs, err := cfg.Store.Since(cfg.Now().Add(-36 * time.Hour))
	if err != nil {
		return nil, err
	}
	e.records = recs
	e.recoverUnfinished()
	e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "restart", Value: cfg.Version}})
	return e, nil
}

// now is the corrected station time (design 13).
func (e *Engine) now() time.Time { return e.cfg.Now().Add(e.offset) }

// Now is exported for the screen.
func (e *Engine) Now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now()
}

func (e *Engine) testMode() bool { return e.bundle != nil && e.bundle.Player.Mode == "test" }

// append writes a record to the log (flushed before returning) and keeps it.
func (e *Engine) append(r model.LogRecord) model.LogRecord {
	if r.At.IsZero() {
		r.At = e.now()
	}
	r, err := e.cfg.Store.Append(r)
	if err != nil {
		e.cfg.Log.Printf("LOG WRITE FAILED: %v", err)
		e.setErr("Couldn't write the play log: tell the station")
		return r
	}
	e.records = append(e.records, r)
	return r
}

func (e *Engine) setErr(msg string) { e.lastErr, e.errAt = msg, e.cfg.Now() }

// recoverUnfinished logs, as not completed, any item that started but never
// ended because the player stopped mid-item (design 6.1). Its seconds are
// counted in full toward the limit, to stay on the safe side.
func (e *Engine) recoverUnfinished() {
	ended := map[string]bool{}
	for _, r := range e.records {
		if r.Play != nil {
			ended[r.Play.Recording+"|"+strconv.FormatInt(r.Play.Started.UnixMilli(), 10)] = true
		}
	}
	for _, r := range e.records {
		if r.Event == nil || r.Event.Kind != "play_start" {
			continue
		}
		var p model.Play
		if json.Unmarshal([]byte(r.Event.Note), &p) != nil {
			continue
		}
		if ended[p.Recording+"|"+strconv.FormatInt(p.Started.UnixMilli(), 10)] {
			continue
		}
		p.PlayedMS, p.Completed = p.DurationMS, false
		e.append(model.LogRecord{Type: "play", At: p.Started, Play: &p})
	}
}

// ---------------------------------------------------------------- sync hooks

// OnBundle takes a new plan; it applies between breaks only (R44).
func (e *Engine) OnBundle(b *link.Bundle) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.playing != "" {
		e.pending = b
		return
	}
	e.bundle = b
	e.syncedAt = e.cfg.Now()
}

// OnRelay takes the server's relay and its clock (design 7.2 step 8, 13).
func (e *Engine) OnRelay(r *link.Relay) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.relay = r
	e.syncedAt = e.cfg.Now()
	if !r.Made.IsZero() {
		e.offset = r.Made.Sub(e.cfg.Now())
		if e.offset > -time.Second && e.offset < time.Second {
			e.offset = 0 // within network noise
		}
		e.cfg.Store.SetMeta("clock_offset_ms", strconv.FormatInt(e.offset.Milliseconds(), 10))
	}
}

// OnPeer takes the other studio's summary (design 7.4).
func (e *Engine) OnPeer(s *link.PeerSummary) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.peer, e.peerAt = s, e.cfg.Now()
}

// PeerSummary is what this studio tells the other one.
func (e *Engine) PeerSummary() *link.PeerSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	from := clock.HourStart(now).Add(-time.Hour)
	s := &link.PeerSummary{From: e.cfg.Studio, Made: now}
	for _, r := range e.records {
		switch {
		case r.Play != nil && (!r.Play.Started.Before(from) || r.Play.Kind == model.KindProgrammePromo):
			s.Plays = append(s.Plays, *r.Play)
		case r.Event != nil && r.Event.Kind == "show_ack" && clock.BroadcastDay(r.At) == clock.BroadcastDay(now):
			s.Acks = append(s.Acks, r)
		}
	}
	return s
}

// ---------------------------------------------------------------- context

// view is everything known about "now" for building breaks and the screen.
type view struct {
	st         *model.Station
	now        time.Time
	occ        plan.Occurrence
	onAir      bool
	hour       time.Time
	hourIdx    int
	rules      []*model.DueRule
	played     map[string]bool
	plays      []model.Play // own and other studio, recent
	acked      bool
	firstBreak bool
	mode       model.PromoMode
	counted    map[time.Time]int
	leftToPlay []breaks.LeftToPlay
	due        []breaks.Due
	occKey     string
}

func playKey(p model.Play) string {
	return p.Studio + "|" + p.Recording + "|" + strconv.FormatInt(p.Started.UnixMilli(), 10)
}

// allPlays merges this studio's log with the other studio's plays from the
// relay and the direct exchange, without counting anything twice.
func (e *Engine) allPlays() ([]model.Play, []model.LogRecord) {
	seen := map[string]bool{}
	var plays []model.Play
	var acks []model.LogRecord
	add := func(p model.Play) {
		k := playKey(p)
		if !seen[k] {
			seen[k] = true
			plays = append(plays, p)
		}
	}
	for _, r := range e.records {
		if r.Play != nil {
			add(*r.Play)
		}
		if r.Event != nil && r.Event.Kind == "show_ack" {
			acks = append(acks, r)
		}
	}
	if e.relay != nil {
		for _, p := range append(append([]model.Play(nil), e.relay.Plays...), e.relay.PromosPlayed...) {
			add(p)
		}
		acks = append(acks, e.relay.Acks...)
	}
	if e.peer != nil && e.cfg.Now().Sub(e.peerAt) < 10*time.Minute {
		for _, p := range e.peer.Plays {
			add(p)
		}
		acks = append(acks, e.peer.Acks...)
	}
	return plays, acks
}

func (e *Engine) view() (*view, error) {
	if e.bundle == nil {
		return nil, errors.New("no plan yet: waiting for the station's server")
	}
	st := e.bundle.Station
	v := &view{st: st, now: e.now(), played: map[string]bool{}, counted: map[time.Time]int{}}
	v.hour = clock.HourStart(v.now)
	v.plays, _ = e.allPlays()
	_, acks := e.allPlays()
	for _, p := range v.plays {
		for h, ms := range p.CountedByHour() {
			v.counted[h] += ms
		}
	}
	occ, ok := plan.OccurrenceAt(st, v.now, e.cfg.Studio)
	if !ok {
		return v, nil
	}
	v.occ, v.onAir = occ, true
	v.occKey = occ.Programme.ID + "|" + occ.Start.Format(time.RFC3339)
	v.hourIdx = 1
	for h := clock.HourStart(occ.Start); h.Before(v.hour); h = clock.NextHour(h) {
		v.hourIdx++
	}
	inOcc := func(p model.Play) bool {
		return p.Programme == occ.Programme.ID && !p.Started.Before(occ.Start.Add(-5*time.Minute)) && p.Started.Before(occ.End.Add(15*time.Minute))
	}
	filled := map[string]bool{}
	v.firstBreak = true
	for _, p := range v.plays {
		if p.Allotment != "" && p.OnAir && p.Completed {
			filled[p.Allotment] = true
		}
		if !inOcc(p) {
			continue
		}
		if p.Completed {
			v.played[p.Recording] = true
			if r := st.Recording(p.Recording); r != nil && r.Group != "" {
				v.played[r.Group] = true
			}
		}
		if p.Source == "break" {
			v.firstBreak = false
		}
	}
	for _, a := range acks {
		if a.Event.Programme == occ.Programme.ID && clock.BroadcastDay(a.At) == occ.Day {
			v.acked = true
		}
	}
	v.rules = breaks.RulesFor(st, occ.Programme, e.carried(st, occ, v.plays, acks))
	v.due = breaks.Pending(st, v.rules, v.hourIdx, occ.Day, v.played)
	v.mode = occ.Programme.PromoMode
	if o, ok := e.override[occ.Programme.ID]; ok && o.At.After(occ.Programme.PromoSetAt) {
		v.mode = o.Mode
	}
	if occ.Sponsorship {
		for _, a := range e.bundle.Allotments {
			if a.State == "open" && a.Programme == occ.Programme.ID && a.SlotStart.Equal(v.hour) && !filled[a.ID] {
				if d := st.Deal(a.Deal); d != nil {
					v.leftToPlay = append(v.leftToPlay, breaks.LeftToPlay{Allotment: a, Deal: d})
				}
			}
		}
	}
	return v, nil
}

// carried returns opener rules carried forward into occ from earlier
// programmes today that were cancelled or missed (design 5.1a).
func (e *Engine) carried(st *model.Station, occ plan.Occurrence, plays []model.Play, acks []model.LogRecord) []*model.DueRule {
	var carried []*model.DueRule
	for _, o := range plan.Occurrences(st, occ.Day, occ.Day) {
		if !o.Start.Before(occ.Start) || o.Programme.ID == occ.Programme.ID {
			continue
		}
		used := false
		for _, p := range plays {
			if p.Programme == o.Programme.ID && !p.Started.Before(o.Start.Add(-5*time.Minute)) && p.Started.Before(o.End.Add(15*time.Minute)) {
				used = true
			}
		}
		for _, a := range acks {
			if a.Event.Programme == o.Programme.ID && clock.BroadcastDay(a.At) == o.Day {
				used = true
			}
		}
		if used {
			carried = nil // that programme aired: anything carried was its to play
			continue
		}
		for _, r := range breaks.RulesFor(st, o.Programme, nil) {
			if r.CarryForward {
				carried = append(carried, r)
			}
		}
	}
	return carried
}

// promos returns the promo candidates for a break now (R4f).
func (e *Engine) promos(v *view) []*model.Recording {
	h := breaks.PromoHistory{LastPlayed: map[string]time.Time{}, PlaysWeek: map[string]int{}, NextAiring: map[string]time.Time{}}
	week := clock.WeekOf(clock.BroadcastDay(v.now))
	for _, p := range v.plays {
		if p.Kind != model.KindProgrammePromo {
			continue
		}
		if p.Started.After(h.LastPlayed[p.Recording]) {
			h.LastPlayed[p.Recording] = p.Started
		}
		if clock.WeekOf(clock.BroadcastDay(p.Started)) == week {
			h.PlaysWeek[p.Recording]++
		}
	}
	day := clock.BroadcastDay(v.now)
	for _, o := range plan.Occurrences(v.st, day, day.AddDays(v.st.Settings.PromoLookaheadDay+1)) {
		if o.Start.After(v.now) {
			if t, ok := h.NextAiring[o.Programme.ID]; !ok || o.Start.Before(t) {
				h.NextAiring[o.Programme.ID] = o.Start
			}
		}
	}
	return breaks.ChoosePromos(v.st, v.occ.Programme, v.now, h)
}

func (e *Engine) ownIDs(v *view) []*model.Recording {
	uses := map[string]int{}
	for _, p := range v.plays {
		uses[p.Recording]++
	}
	var out []*model.Recording
	for _, r := range v.st.Recordings {
		if r.Kind == model.KindProgrammeID && r.Programme == v.occ.Programme.ID && r.Usable(v.occ.Day) && r.SHA256 != "" {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return uses[out[i].ID] < uses[out[j].ID] })
	return out
}

// stationIDs are the break station IDs whose audio this player holds, least played first.
func (e *Engine) stationIDs(v *view) []*model.Recording {
	uses := map[string]int{}
	for _, p := range v.plays {
		uses[p.Recording]++
	}
	var out []*model.Recording
	for _, r := range breaks.StationIDs(v.st, v.occ.Day, uses) {
		if r.SHA256 != "" {
			out = append(out, r)
		}
	}
	return out
}

func (e *Engine) request(v *view, lengthMS int) breaks.Request {
	uses := map[string]int{}
	for _, p := range v.plays {
		uses[p.Recording]++
	}
	return breaks.Request{St: v.st, Start: v.now, LengthMS: lengthMS, Mode: v.mode, Day: v.occ.Day, LeftToPlay: v.leftToPlay,
		Uses: uses, CountedMS: v.counted, Due: v.due, FirstBreak: v.firstBreak, OwnIDs: e.ownIDs(v),
		StationIDs: e.stationIDs(v), Promos: e.promos(v), PromosThisHour: e.promosThisHour(v)}
}

// promosThisHour counts promos for other programmes that have aired this
// clock hour in either studio, from breaks or buttons, toward the hour's
// minimum. A studio in test mode also counts its own test plays, so its
// breaks behave as they would on air.
func (e *Engine) promosThisHour(v *view) int {
	n := 0
	for _, p := range v.plays {
		if p.Kind == model.KindProgrammePromo && p.Completed && clock.HourStart(p.Started).Equal(v.hour) &&
			(p.OnAir || (e.testMode() && p.Studio == e.cfg.Studio)) {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------- audio

func (e *Engine) clip(rec *model.Recording) (*Clip, error) {
	if c, ok := e.clips[rec.SHA256]; ok {
		cc := *c
		cc.Rec = rec
		return &cc, nil
	}
	if rec.SHA256 == "" {
		return nil, fmt.Errorf("%s has no audio", rec.Title)
	}
	data, err := os.ReadFile(link.AudioPath(e.cfg.AudioDir, rec.SHA256))
	if err != nil {
		return nil, fmt.Errorf("%s: audio file missing", rec.Title)
	}
	c, err := NewClip(rec, data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", rec.Title, err)
	}
	if len(e.clips) > 40 {
		e.clips = map[string]*Clip{} // keep memory bounded (~10 MB a minute of audio)
	}
	e.clips[rec.SHA256] = c
	cc := *c
	return &cc, nil
}

// play starts a stream and logs its items as they start and end.
func (e *Engine) play(kind string, clips []*Clip, programme string) error {
	if !e.cfg.Out.OK() {
		e.fault("no sound output", "the player couldn't open the sound output")
		return errors.New("No sound output – tell the station")
	}
	s, events := NewStream(clips)
	if err := e.cfg.Out.Play(s); err != nil {
		e.fault("no sound output", err.Error())
		return errors.New("No sound output – tell the station")
	}
	e.stream, e.playing = s, kind
	e.starts = map[int]time.Time{}
	onAir := !e.testMode()
	go func() {
		for ev := range events {
			e.mu.Lock()
			c := ev.Clip
			p := model.Play{Studio: e.cfg.Studio, Programme: programme, Recording: c.Rec.ID, Kind: c.Rec.Kind,
				Deal: c.Deal, Allotment: c.Allotment, Counted: c.Rec.Counts, OnAir: onAir, Source: c.Source,
				DurationMS: c.MS()}
			if ev.Started {
				// Written before the item is heard (design 6.1).
				p.Started = e.now()
				e.starts[ev.Index] = p.Started
				b, _ := json.Marshal(p)
				e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "play_start", Programme: programme,
					Value: c.Rec.ID, Note: string(b)}})
			} else {
				p.Started = e.starts[ev.Index]
				if p.Started.IsZero() {
					p.Started = e.now()
				}
				p.PlayedMS, p.Completed = ev.PlayedMS, ev.Completed
				if p.Completed {
					p.PlayedMS = p.DurationMS
				}
				e.append(model.LogRecord{Type: "play", At: p.Started, Play: &p})
			}
			e.mu.Unlock()
		}
		e.mu.Lock()
		if e.stream == s {
			e.stream, e.playing = nil, ""
			if e.pending != nil {
				e.bundle, e.pending = e.pending, nil
			}
		}
		e.mu.Unlock()
	}()
	return nil
}

func (e *Engine) fault(kind, note string) {
	e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "fault", Value: kind, Note: note}})
}

// ---------------------------------------------------------------- actions

// Preview builds the break the slider currently describes, without playing it.
func (e *Engine) Preview(lengthMS int) (breaks.Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.view()
	if err != nil {
		return breaks.Result{}, err
	}
	if !v.onAir {
		return breaks.Result{}, errors.New("No programme scheduled now")
	}
	return breaks.Build(e.request(v, lengthMS)), nil
}

// StartBreak builds and plays a break of about lengthMS (R2, R3).
func (e *Engine) StartBreak(lengthMS int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.playing != "" {
		return errors.New("Something is already playing")
	}
	v, err := e.view()
	if err != nil {
		return err
	}
	var res breaks.Result
	if v.onAir {
		res = breaks.Build(e.request(v, lengthMS))
	}
	var clips []*Clip
	for _, it := range res.Items {
		c, err := e.clip(it.Recording)
		if err != nil {
			// Left out; the next valid version is used next time (design 5.4).
			e.fault("audio missing", err.Error())
			continue
		}
		c.Allotment, c.Deal, c.Group, c.Source = it.Allotment, it.Deal, it.Group.String(), "break"
		clips = append(clips, c)
	}
	if len(clips) == 0 {
		return errors.New("Nothing to play in this break")
	}
	return e.play("break", clips, v.occ.Programme.ID)
}

// Instant plays one item from a button (R6). During a break only the safety
// buttons work, and they play straight after the current item (design 5.3).
func (e *Engine) Instant(recID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.bundle == nil {
		return errors.New("No plan yet")
	}
	rec := e.bundle.Station.Recording(recID)
	if rec == nil {
		return errors.New("Unknown recording")
	}
	c, err := e.clip(rec)
	if err != nil {
		e.fault("audio missing", err.Error())
		return err
	}
	c.Source, c.Group = "button", "button"
	if e.playing != "" {
		if rec.Kind != model.KindSafety {
			return errors.New("Wait for the break to finish")
		}
		e.stream.InsertNext(c)
		return nil
	}
	prog := ""
	if occ, ok := plan.OccurrenceAt(e.bundle.Station, e.now(), e.cfg.Studio); ok {
		prog = occ.Programme.ID
	}
	return e.play("button", []*Clip{c}, prog)
}

// Stop is Stop early, for emergencies only (decided 19 Dec 2026): the
// break was meant to play through at the length the presenter chose. The
// first press lets the current item finish, so a sponsor read is never cut
// off; a second press (now) fades out at once. Everything unplayed stays
// left to play (R5), and the stop is logged so management can see breaks
// stopped early. There is deliberately no skip: skipping a sponsor would use
// up limit seconds without delivering the play.
func (e *Engine) Stop(now bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stream == nil {
		return
	}
	p := e.stream.Progress(0)
	how := "after the current item"
	if now {
		e.stream.Stop()
		how = "cut immediately"
	} else {
		e.stream.StopAfterCurrent()
	}
	var left []string
	for i := p.Index + 1; i < len(p.Clips); i++ {
		left = append(left, p.Clips[i].Rec.Title)
	}
	prog := ""
	if occ, ok := plan.OccurrenceAt(e.bundle.Station, e.now(), e.cfg.Studio); ok {
		prog = occ.Programme.ID
	}
	note := fmt.Sprintf("Stopped early (%s) with %d s left; not played: %s", how, p.TotalLeftMS/1000, strings.Join(left, "; "))
	if len(left) == 0 {
		note = fmt.Sprintf("Stopped early (%s) with %d s left, in the last item", how, p.TotalLeftMS/1000)
	}
	e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "break_stopped", Programme: prog, Value: how, Note: note}})
}

// SetPromoMode is the presenter's mode switch, remembered per programme (R4a).
func (e *Engine) SetPromoMode(mode model.PromoMode) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if mode != model.Automatic && mode != model.Manual {
		return errors.New("unknown mode")
	}
	v, err := e.view()
	if err != nil || !v.onAir {
		return errors.New("No programme on air")
	}
	at := e.now()
	e.override[v.occ.Programme.ID] = promoOverride{Mode: mode, At: at}
	b, _ := json.Marshal(e.override)
	e.cfg.Store.SetMeta("promo_overrides", string(b))
	e.append(model.LogRecord{Type: "event", At: at, Event: &model.Event{Kind: "promo_mode", Programme: v.occ.Programme.ID, Value: string(mode)}})
	return nil
}

// Acknowledge closes the start-of-show card; it records that the programme
// is on air (design 5.1a). With play, it plays the show-start items now, and
// openers too if openers is set.
func (e *Engine) Acknowledge(play, openers bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.view()
	if err != nil || !v.onAir {
		return errors.New("No programme on air")
	}
	if !v.acked {
		e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "show_ack", Programme: v.occ.Programme.ID}})
	}
	e.dismiss[v.occKey] = true
	if !play || e.playing != "" {
		return nil
	}
	var clips []*Clip
	for _, d := range v.due {
		if d.Recording == nil {
			continue
		}
		if d.Rule.Strength == model.ShowStart || (openers && d.Rule.Strength == model.Opener && v.firstBreak) {
			c, err := e.clip(d.Recording)
			if err != nil {
				e.fault("audio missing", err.Error())
				continue
			}
			c.Source, c.Group = "show_start", string(d.Rule.Strength)
			clips = append(clips, c)
		}
	}
	if len(clips) == 0 {
		return nil
	}
	sort.SliceStable(clips, func(i, j int) bool { return clips[i].Group > clips[j].Group }) // show_start before opener
	return e.play("show_start", clips, v.occ.Programme.ID)
}

// Problem logs a fault report; the server alerts you (R46).
func (e *Engine) Problem(kind, note string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if kind == "" {
		kind = "problem reported"
	}
	e.fault(kind, note)
	e.problem = e.cfg.Now()
}

// WrongProgramme logs a presenter's report that the screen shows the wrong
// programme (or none) for their show; the server alerts you and lists it on
// the dashboard. regular says whether it's their usual weekly slot.
func (e *Engine) WrongProgramme(show string, regular bool, note string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	shown, progID := "Off air, no programme", ""
	if v, err := e.view(); err == nil && v.onAir {
		p := v.occ.Programme
		shown, progID = fmt.Sprintf("%s (%s %s–%s)", p.Name, p.Weekday, p.Start, p.End), p.ID
	}
	slot := "just this once"
	if regular {
		slot = "their regular weekly slot"
	}
	text := fmt.Sprintf("Screen showed: %s. Presenter's show: %s, %s.", shown, show, slot)
	if note != "" {
		text += " " + note
	}
	e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "wrong_programme", Programme: progID, Value: show, Note: text}})
	e.problem = e.cfg.Now()
}

// ProgrammeNames lists the current programmes' names, for the presenter to
// pick their show when reporting the wrong programme.
func (e *Engine) ProgrammeNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.bundle == nil {
		return []string{}
	}
	day := clock.BroadcastDay(e.now())
	seen := map[string]bool{}
	out := []string{}
	for _, p := range e.bundle.Station.Programmes {
		if (!p.ActiveTo.IsZero() && p.ActiveTo.Before(day)) || seen[p.Name] {
			continue
		}
		seen[p.Name] = true
		out = append(out, p.Name)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- status

// AudioOutput describes the output for the server's status check. On
// Windows it is the device's name, so the NUC notices if the default output
// changes, e.g. when a headset is plugged in (design 21).
func (e *Engine) AudioOutput() string {
	e.mu.Lock()
	name := e.device
	e.mu.Unlock()
	if name == "" {
		name = e.cfg.Out.Name()
	}
	if !e.cfg.Out.OK() {
		return name + " (unavailable)"
	}
	return name
}

// DeviceStatus is what the Windows check reports.
type DeviceStatus struct {
	Name   string
	Volume float32
	Muted  bool
}

// CheckDevice records the default output's name and checks the Windows
// volume is at 100% and unmuted (design 15.2a). A change is logged once, so
// the NUC alerts you, and the screen says so until it's put right.
func (e *Engine) CheckDevice(d DeviceStatus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.device = d.Name
	warn := ""
	switch {
	case d.Muted:
		warn = "Windows sound is muted"
	case d.Volume < 0.99:
		warn = fmt.Sprintf("Windows volume is at %.0f%%", d.Volume*100)
	}
	if warn != "" && warn != e.volWarn {
		e.append(model.LogRecord{Type: "event", Event: &model.Event{Kind: "volume",
			Note: warn + " on " + d.Name + ". It should be 100% and unmuted."}})
	}
	e.volWarn = warn
}

// BreakPlaying reports whether a break is on air.
func (e *Engine) BreakPlaying() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.playing != ""
}

// PruneRecords drops in-memory records older than 36 hours.
func (e *Engine) PruneRecords() {
	e.mu.Lock()
	defer e.mu.Unlock()
	cut := e.cfg.Now().Add(-36 * time.Hour)
	i := 0
	for i < len(e.records) && e.records[i].At.Before(cut) {
		i++
	}
	e.records = e.records[i:]
}

func titleOf(r *model.Recording) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Title)
}
