// Package importer brings today's station into the system once (design 18):
// station data prepared from the run sheets and register, plus the real
// audio from the promo library, measured and stored by hash.
package importer

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"

	"rbm/internal/audio"
	"rbm/internal/model"
	"rbm/internal/server"
	"rbm/internal/store"
)

// Options control an import.
type Options struct {
	Library  string // the promo library folder (read only)
	AudioDir string // the server's audio store
	// Draft imports deals and recordings as drafts for management to confirm
	// (design 18). Off only for testing and simulation.
	Draft bool
	Log   io.Writer
}

// Report summarises an import.
type Report struct {
	Recordings, Audio, Missing, Unsupported int
	BreakIDs                                int // station IDs ticked to open breaks
	TargetLUFS                              float64
	Problems                                []string
}

// Run imports st into db, reading each recording's SourceFile from the library.
func Run(db *store.Server, st *model.Station, o Options) (Report, error) {
	var rep Report
	logf := func(f string, a ...any) {
		if o.Log != nil {
			fmt.Fprintf(o.Log, f+"\n", a...)
		}
	}
	var kept []*model.Recording
	var levels []float64
	for _, r := range st.Recordings {
		rep.Recordings++
		if r.SourceFile == "" {
			kept = append(kept, r)
			continue
		}
		data, err := os.ReadFile(filepath.Join(o.Library, r.SourceFile))
		if err != nil {
			rep.Missing++
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: file missing (%s)", r.ID, r.SourceFile))
			r.Status = "draft"
			kept = append(kept, r)
			continue
		}
		f, err := audio.Inspect(data)
		if err != nil {
			rep.Unsupported++
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %s not imported: %v", r.ID, r.SourceFile, err))
			continue
		}
		sha, err := server.StoreAudio(o.AudioDir, data)
		if err != nil {
			return rep, err
		}
		r.SHA256, r.DurationMS, r.LUFS, r.PeakDB = sha, f.DurationMS, f.LUFS, f.PeakDB
		rep.Audio++
		levels = append(levels, f.LUFS)
		kept = append(kept, r)
		logf("  %-10s %5.1f s  %6.1f LUFS  %s", r.ID, float64(f.DurationMS)/1000, f.LUFS, r.SourceFile)
	}
	st.Recordings = kept

	// Start the loudness target at the library's median, so the overall level
	// on the desk doesn't change on day one (design 9).
	if st.Settings.TargetLUFS == 0 && len(levels) > 0 {
		sort.Float64s(levels)
		st.Settings.TargetLUFS = math.Round(levels[len(levels)/2]*10) / 10
	}
	rep.TargetLUFS = st.Settings.TargetLUFS
	for _, r := range st.Recordings {
		if r.SHA256 != "" {
			r.GainDB = audio.Gain(r.LUFS, r.PeakDB, st.Settings.TargetLUFS)
		}
		if o.Draft && r.Status == "approved" {
			r.Status = "draft"
		}
	}
	if o.Draft {
		for _, d := range st.Deals {
			if d.Status == "active" {
				d.Status = "draft"
			}
		}
	}
	if err := st.Prepare(); err != nil {
		return rep, err
	}
	rep.BreakIDs = st.SuggestBreakIDs()
	return rep, db.ImportStation(st, "import")
}
