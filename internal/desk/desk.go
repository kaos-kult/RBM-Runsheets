// Package desk reads a studio console's state from the Forum IP control
// bridge (GET /api/state, read only) so the reports can show sponsor reads
// that went out with the PC channel off or faded down (added 20 Dec 2026).
package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
)

// Config says which bridge to read, for which studio player and channel.
type Config struct {
	URL      string  `json:"url"`      // e.g. http://127.0.0.1:8080; empty turns the check off
	Player   string  `json:"player"`   // the studio player whose plays it checks, e.g. studio-A
	Channel  string  `json:"channel"`  // the console channel the studio PC is on, e.g. PC
	MinDB    float64 `json:"minDb"`    // fader below this counts as faded down; default -20
	EverySec int     `json:"everySec"` // default 2
}

// Defaults fills in unset values.
func (c Config) Defaults() Config {
	if c.Channel == "" {
		c.Channel = "PC"
	}
	if c.MinDB == 0 {
		c.MinDB = -20
	}
	if c.EverySec <= 0 {
		c.EverySec = 2
	}
	return c
}

// Sample is the channel's state at one moment.
type Sample struct {
	At    time.Time `json:"at"`
	OK    bool      `json:"ok"` // bridge answered and the console was connected
	On    bool      `json:"on"`
	OnAir bool      `json:"onAir"` // routed to program
	Raw   int       `json:"raw"`   // fader position, 0–63
	Meter int       `json:"meter"` // loudest Program meter, 0–meterMax
	Err   string    `json:"err,omitempty"`
}

// DB is the fader position in dB, as the bridge's own page shows it.
func DB(raw int) float64 {
	switch {
	case raw <= 0:
		return math.Inf(-1)
	case raw == 1:
		return -60
	case raw <= 0x10:
		return -50 + float64(raw-2)*10/7
	case raw <= 0x3A:
		return float64(raw-0x33) * 6 / 7
	}
	return 6 + float64(raw-0x3A)*1.2
}

type state struct {
	Connected bool   `json:"connected"`
	Error     string `json:"error"`
	Channels  []struct {
		Name  string `json:"name"`
		Raw   int    `json:"raw"`
		On    *bool  `json:"on"`
		OnAir bool   `json:"onAir"`
	} `json:"channels"`
	Meters []struct {
		Group string `json:"group"`
		Level int    `json:"level"`
	} `json:"meters"`
}

// Read takes one sample from the bridge.
func Read(ctx context.Context, c Config, now time.Time) Sample {
	s := Sample{At: now}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/api/state", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.Err = "bridge not answering"
		return s
	}
	defer resp.Body.Close()
	var st state
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil || resp.StatusCode != 200 {
		s.Err = fmt.Sprintf("bridge answered %d", resp.StatusCode)
		return s
	}
	if !st.Connected {
		s.Err = "bridge not connected to the console"
		if st.Error != "" {
			s.Err += ": " + st.Error
		}
		return s
	}
	for _, ch := range st.Channels {
		if strings.EqualFold(ch.Name, c.Channel) {
			s.OK, s.Raw, s.OnAir = true, ch.Raw, ch.OnAir
			s.On = ch.On != nil && *ch.On
		}
	}
	if !s.OK {
		s.Err = "no channel named " + c.Channel + " on the console"
	}
	for _, m := range st.Meters {
		if m.Group == "Program" && m.Level > s.Meter {
			s.Meter = m.Level
		}
	}
	return s
}

// Check is the verdict on one play.
type Check struct {
	Samples   int     `json:"samples"`   // readings during the play
	Bad       int     `json:"bad"`       // readings with the PC off or down
	Problem   string  `json:"problem"`   // empty when the desk was fine
	FaderDB   float64 `json:"faderDb"`   // typical fader level during the play
	PeakMeter int     `json:"peakMeter"` // loudest Program meter reading
}

// Checked says whether the desk was read during the play at all.
func (c Check) Checked() bool { return c.Samples > 0 }

// Judge decides whether a play went out with the PC channel off, not sent
// to program, or faded below minDB for at least half of it. A presenter
// bringing the fader up a second late is not flagged.
func Judge(samples []Sample, from, to time.Time, minDB float64) Check {
	var c Check
	why := map[string]int{}
	var raws []int
	for _, s := range samples {
		if !s.OK || s.At.Before(from) || s.At.After(to) {
			continue
		}
		c.Samples++
		raws = append(raws, s.Raw)
		c.PeakMeter = max(c.PeakMeter, s.Meter)
		switch {
		case !s.On:
			why["PC channel off"]++
		case !s.OnAir:
			why["PC channel not sent to program"]++
		case DB(s.Raw) < minDB:
			why["PC fader down"]++
		default:
			continue
		}
		c.Bad++
	}
	if c.Samples == 0 {
		return c
	}
	// The middle reading, so one nudge doesn't decide it.
	for i := range raws {
		for j := i + 1; j < len(raws); j++ {
			if raws[j] < raws[i] {
				raws[i], raws[j] = raws[j], raws[i]
			}
		}
	}
	c.FaderDB = DB(raws[len(raws)/2])
	if math.IsInf(c.FaderDB, -1) {
		c.FaderDB = -99
	}
	if c.Bad*2 >= c.Samples {
		best := 0
		for k, n := range why {
			if n > best || (n == best && k < c.Problem) {
				c.Problem, best = k, n
			}
		}
		if c.Problem == "PC fader down" {
			c.Problem = fmt.Sprintf("PC fader down (%.0f dB)", c.FaderDB)
		}
	}
	return c
}
