package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// logOut is where every logger writes: the console, plus a daily file in
// logs/ next to rbm.json once setupLogging has run (design 15.1).
var logOut io.Writer = os.Stderr

// dailyFile writes to logs/<role>-YYYY-MM-DD.log, starting a new file each
// day and deleting files older than 30 days.
type dailyFile struct {
	mu   sync.Mutex
	dir  string
	role string
	day  string
	f    *os.File
}

func (d *dailyFile) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	day := time.Now().Format("2006-01-02")
	if day != d.day || d.f == nil {
		if d.f != nil {
			d.f.Close()
		}
		f, err := os.OpenFile(filepath.Join(d.dir, d.role+"-"+day+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return len(p), nil // never let logging stop the program
		}
		d.f, d.day = f, day
		d.prune()
	}
	d.f.Write(p)
	return len(p), nil
}

func (d *dailyFile) prune() {
	entries, _ := os.ReadDir(d.dir)
	cut := time.Now().AddDate(0, 0, -30)
	for _, e := range entries {
		n := e.Name()
		if !strings.HasPrefix(n, d.role+"-") || !strings.HasSuffix(n, ".log") {
			continue
		}
		if t, err := time.Parse("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(n, d.role+"-"), ".log")); err == nil && t.Before(cut) {
			os.Remove(filepath.Join(d.dir, n))
		}
	}
}

// setupLogging sends logs to the console and to logs/<role>-<date>.log.
func setupLogging(c *Config, role string) {
	dir := filepath.Join(filepath.Dir(c.path), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	// The file first, and the console best-effort: a hidden or closed console
	// must never stop the log file being written.
	logOut = io.MultiWriter(&dailyFile{dir: dir, role: role}, bestEffort{os.Stderr})
}

// bestEffort writes where it can and never reports a failure.
type bestEffort struct{ w io.Writer }

func (b bestEffort) Write(p []byte) (int, error) {
	b.w.Write(p)
	return len(p), nil
}
