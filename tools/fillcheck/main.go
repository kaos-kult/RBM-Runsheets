// fillcheck compares the library's "Fill" files with the imported recordings
// by loudness contour, and groups fills that are the same audio. One-off tool.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"rbm/internal/audio"
	"rbm/internal/model"
)

type fp struct {
	Name  string
	Title string
	ID    string
	Kind  string
	Dur   float64
	Env   []float64
}

func envelope(path string) ([]float64, float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	p, err := audio.Decode(data)
	if err != nil {
		return nil, 0, err
	}
	frames := len(p.Samples) / 2
	step := p.Rate / 50
	var env []float64
	for i := 0; i+step <= frames; i += step {
		var s float64
		for j := i; j < i+step; j++ {
			m := float64(p.Samples[2*j]+p.Samples[2*j+1]) / 2
			s += m * m
		}
		env = append(env, math.Log10(math.Sqrt(s/float64(step))+1e-4))
	}
	// z-score so level differences don't matter
	var mean, sd float64
	for _, v := range env {
		mean += v
	}
	mean /= float64(len(env))
	for _, v := range env {
		sd += (v - mean) * (v - mean)
	}
	sd = math.Sqrt(sd / float64(len(env)))
	for i := range env {
		env[i] = (env[i] - mean) / (sd + 1e-9)
	}
	return env, float64(frames) / float64(p.Rate), nil
}

// sim is the best Pearson correlation over lags of ±0.6 s, on the overlap.
func sim(a, b []float64) float64 {
	best := -1.0
	for lag := -30; lag <= 30; lag++ {
		var sab, saa, sbb float64
		n := 0
		for i := range a {
			j := i + lag
			if j < 0 || j >= len(b) {
				continue
			}
			sab += a[i] * b[j]
			saa += a[i] * a[i]
			sbb += b[j] * b[j]
			n++
		}
		if n < 50 {
			continue
		}
		if c := sab / math.Sqrt(saa*sbb+1e-12); c > best {
			best = c
		}
	}
	return best
}

func main() {
	lib, stationPath := os.Args[1], os.Args[2]
	st, err := model.Load(stationPath)
	if err != nil {
		panic(err)
	}
	var known, fills []*fp
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan bool, 8)
	add := func(list *[]*fp, f *fp, path string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- true
			defer func() { <-sem }()
			env, dur, err := envelope(path)
			if err != nil {
				fmt.Fprintln(os.Stderr, "skip", path, err)
				return
			}
			f.Env, f.Dur = env, dur
			mu.Lock()
			*list = append(*list, f)
			mu.Unlock()
		}()
	}
	for _, r := range st.Recordings {
		if r.SourceFile == "" {
			continue
		}
		add(&known, &fp{Name: r.SourceFile, Title: r.Title, ID: r.ID, Kind: string(r.Kind)}, filepath.Join(lib, r.SourceFile))
	}
	ents, _ := os.ReadDir(lib)
	for _, e := range ents {
		if strings.Contains(strings.ToLower(e.Name()), "fill") {
			add(&fills, &fp{Name: e.Name()}, filepath.Join(lib, e.Name()))
		}
	}
	wg.Wait()
	sort.Slice(fills, func(i, j int) bool { return fills[i].Name < fills[j].Name })
	type match struct {
		File, Title, ID, Kind string
		Score                 float64
	}
	type row struct {
		File    string
		Dur     float64
		Best    *match
		Group   int
		GroupOf string
	}
	var rows []row
	for _, f := range fills {
		r := row{File: f.Name, Dur: math.Round(f.Dur*10) / 10}
		for _, k := range known {
			if math.Abs(k.Dur-f.Dur) > 1.5 {
				continue
			}
			if s := sim(f.Env, k.Env); r.Best == nil || s > r.Best.Score {
				r.Best = &match{k.Name, k.Title, k.ID, k.Kind, math.Round(s*1000) / 1000}
			}
		}
		rows = append(rows, r)
	}
	// group fills among themselves
	group := make([]int, len(fills))
	for i := range group {
		group[i] = -1
	}
	g := 0
	for i := range fills {
		if group[i] >= 0 {
			continue
		}
		group[i] = g
		for j := i + 1; j < len(fills); j++ {
			if group[j] < 0 && math.Abs(fills[i].Dur-fills[j].Dur) <= 1.0 && sim(fills[i].Env, fills[j].Env) >= 0.9 {
				group[j] = g
			}
		}
		g++
	}
	for i := range rows {
		rows[i].Group = group[i]
	}
	json.NewEncoder(os.Stdout).Encode(rows)
}
