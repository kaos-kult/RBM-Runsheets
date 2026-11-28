// Command rbm is the RBM sponsorship and break system. One program, several roles:
//
//	rbm server       the NUC service: planning, sync, alerts, backups
//	rbm player       a studio PC (stage 2: sync endpoint; audio and screen in stage 3)
//	rbm pair         register a studio player on the server
//	rbm user         add a management user or reset a password
//	rbm audio-check  show the default sound output (Windows studio PCs)
//	rbm import       one-off import of today's station and its audio
//	rbm import-json  load station data exported from the register (no audio)
//	rbm simulate     run whole weeks with modelled presenters (design section 19)
//	rbm version
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/sim"
)

var version = "0.1.0-dev"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "server":
		runServer(os.Args[2:])
	case "player":
		runPlayer(os.Args[2:])
	case "pair":
		runPair(os.Args[2:])
	case "audio-check":
		runAudioCheck(os.Args[2:])
	case "user":
		runUser(os.Args[2:])
	case "import":
		runImport(os.Args[2:])
	case "import-json":
		runImportJSON(os.Args[2:])
	case "simulate":
		simulate(os.Args[2:])
	case "version":
		fmt.Println("rbm", version)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: rbm server|player|pair|user|audio-check|import|import-json|simulate|version [flags]")
	os.Exit(2)
}

func simulate(args []string) {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	station := fs.String("station", "testdata/station-sample.json", "station data (JSON)")
	from := fs.String("from", "2026-11-30", "first Monday to simulate")
	weeks := fs.Int("weeks", 2, "weeks to simulate")
	seed := fs.Int64("seed", 1, "random seed")
	miss := fs.Float64("miss", 0.05, "share of programmes that don't use the system")
	stop := fs.Float64("stop", 0.05, "share of breaks stopped early")
	asJSON := fs.Bool("json", false, "print the full report as JSON")
	fs.Parse(args)

	st, err := model.Load(*station)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	st.SuggestBreakIDs() // as an import would, unless the file already chooses them
	d, err := clock.ParseDate(*from)
	if err != nil || d.Weekday() != time.Monday {
		fmt.Fprintln(os.Stderr, "--from must be a Monday, YYYY-MM-DD")
		os.Exit(2)
	}
	cfg := sim.Defaults(d)
	cfg.Weeks, cfg.Seed, cfg.MissProgramme, cfg.StopEarly = *weeks, *seed, *miss, *stop
	started := time.Now()
	rep := sim.Run(st, cfg)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", " ")
		enc.Encode(rep)
		return
	}
	print(rep, st, time.Since(started))
}

func print(r *sim.Report, st *model.Station, took time.Duration) {
	c := r.Config
	fmt.Printf("Simulated %d week(s) from %s (seed %d) in %v\n", c.Weeks, c.From, c.Seed, took.Round(time.Millisecond))
	fmt.Printf("Presenters: %.0f%% of programmes skip the system; %.0f%% of breaks stopped early; %.0f%% short and %.0f%% long sliders\n\n",
		c.MissProgramme*100, c.StopEarly*100, c.ShortBreak*100, c.LongBreak*100)
	fmt.Printf("Programmes %d (missed %d) · breaks %d · average break %s · part-played items %d\n",
		r.Programmes, r.Missed, r.Breaks, mmss(r.AvgBreakMS), r.PartialPlays)
	fmt.Printf("Clock hours with sponsorship %d · busiest %s · over %ds target %d · over 300 s limit %d\n\n",
		r.HoursWithSpons, mmss(r.MaxCountedMS), st.Settings.TargetCapMS/1000, r.OverTarget, r.OverHard)

	type tot struct{ need, got, lost, rec, short int }
	byOb := map[string]*tot{}
	fmt.Printf("%-42s %-10s %-10s %6s %6s %6s %6s %6s\n", "Deal", "Week", "Type", "Need", "Played", "Made-up", "Lost", "Unplan")
	for _, d := range r.Deals {
		fmt.Printf("%-42s %-10s %-10s %6d %6d %6d %6d %6d\n", trunc(d.Sponsor, 42), d.Week, d.ObligationLabel,
			d.Needed, d.Delivered, d.Recovered, d.Lost, d.PlanShort)
		t := byOb[d.ObligationLabel]
		if t == nil {
			t = &tot{}
			byOb[d.ObligationLabel] = t
		}
		t.need += d.Needed
		t.got += d.Delivered
		t.lost += d.Lost
		t.rec += d.Recovered
		t.short += d.PlanShort
	}
	fmt.Println()
	var obs []string
	for k := range byOb {
		obs = append(obs, k)
	}
	sort.Strings(obs)
	for _, k := range obs {
		t := byOb[k]
		fmt.Printf("%-10s delivered %4d of %4d (%.1f%%) · made up after a miss %d · lost %d · couldn't be planned %d\n",
			k, t.got, t.need, 100*float64(t.got)/float64(max(1, t.need)), t.rec, t.lost, t.short)
	}
	fmt.Println("\nWhy spots were missed (before recovery):")
	printMap(r.MissReasons)
	fmt.Printf("\nDue items: show-start items played at the start of the show %d\n", r.ShowStartAtOpen)
	fmt.Println("Due items not played:")
	printMap(r.DueMissed)
	if len(r.SampleBreaks) > 0 {
		fmt.Println("\nSample breaks:")
		for _, s := range r.SampleBreaks {
			fmt.Println("  " + s)
		}
	}
}

func printMap(m map[string]int) {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Slice(ks, func(i, j int) bool { return m[ks[i]] > m[ks[j]] })
	if len(ks) == 0 {
		fmt.Println("  none")
	}
	for _, k := range ks {
		fmt.Printf("  %5d  %s\n", m[k], k)
	}
}

func mmss(ms int) string { s := ms / 1000; return fmt.Sprintf("%d:%02d", s/60, s%60) }
func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n-1]) + "…"
}
