package desk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadTheBridge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/state" {
			t.Fatalf("only GET /api/state may be used, got %s %s", r.Method, r.URL.Path)
		}
		w.Write([]byte(`{"connected":true,"channels":[{"n":4,"name":"Anchor","raw":52,"on":false,"onAir":false},
			{"n":5,"name":"PC","raw":50,"on":true,"cue":false,"onAir":true}],
			"meters":[{"group":"Cue / Control","level":30},{"group":"Program","level":14},{"group":"Program","level":17}]}`))
	}))
	defer srv.Close()
	s := Read(context.Background(), Config{URL: srv.URL}.Defaults(), time.Now())
	if !s.OK || !s.On || !s.OnAir || s.Raw != 50 || s.Meter != 17 {
		t.Fatalf("got %+v", s)
	}
	if d := DB(50); d > -0.8 || d < -1 {
		t.Fatalf("raw 50 should be about -0.9 dB, got %.2f", d)
	}
}

func TestJudge(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	mk := func(pattern string) []Sample {
		var out []Sample
		for i, c := range pattern {
			s := Sample{At: t0.Add(time.Duration(i*2) * time.Second), OK: true, On: true, OnAir: true, Raw: 50}
			switch c {
			case 'o':
				s.On = false
			case 'd':
				s.Raw = 20 // about -27 dB
			case '-':
				s.OK = false
			}
			out = append(out, s)
		}
		return out
	}
	end := t0.Add(30 * time.Second)
	if c := Judge(mk("ddUUUUUUUUUUUUUU"), t0, end, -20); c.Problem != "" || c.Bad != 2 {
		t.Fatalf("fader up late shouldn't be flagged: %+v", c)
	}
	if c := Judge(mk("oooooooooUUUUUU"), t0, end, -20); c.Problem != "PC channel off" {
		t.Fatalf("want channel off: %+v", c)
	}
	if c := Judge(mk("dddddddddddddddd"), t0, end, -20); c.Problem != "PC fader down (-27 dB)" {
		t.Fatalf("want fader down: %+v", c)
	}
	if c := Judge(mk("----------------"), t0, end, -20); c.Checked() {
		t.Fatalf("no readings means not checked: %+v", c)
	}
}
