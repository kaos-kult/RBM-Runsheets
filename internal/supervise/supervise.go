// Package supervise keeps a worker process and the kiosk browser running
// (design 6.1): if either exits, it is started again within two seconds.
package supervise

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Options describe what to keep running.
type Options struct {
	Worker []string // program and arguments
	Kiosk  []string // browser and arguments; empty = no browser
	Log    *log.Logger
	// Background starts the worker without a console window and without
	// passing on standard output (the supervisor has no console then).
	Background bool
	// KeepRestored is the start of the studio screen's window title. While
	// set, a window with that title that gets minimised is restored within
	// two seconds (Windows only), so the screen can't be left minimised.
	KeepRestored string
	// Maximise keeps that window maximised too (the "window" screen mode),
	// rather than only un-minimised; a kiosk window is full screen already.
	Maximise bool
	// ReadyURL, if set, must answer before the browser is opened, so the
	// window never starts on an error page.
	ReadyURL string
}

// Run keeps the worker (and browser) running until ctx ends.
func Run(ctx context.Context, o Options) error {
	if o.Log == nil {
		o.Log = log.New(os.Stderr, "rbm supervisor ", log.LstdFlags)
	}
	var wg sync.WaitGroup
	keep := func(name string, argv []string, delay time.Duration, worker bool) {
		defer wg.Done()
		time.Sleep(delay)
		restarts := 0
		for ctx.Err() == nil {
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			// The worker writes its own log file; keep the console for whoever is watching.
			if o.Background {
				if worker {
					noWindow(cmd)
				}
			} else {
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			}
			start := time.Now()
			err := cmd.Run()
			if ctx.Err() != nil {
				return
			}
			restarts++
			o.Log.Printf("%s stopped after %v (%v); restarting (%d)", name, time.Since(start).Round(time.Second), err, restarts)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
	wg.Add(1)
	go keep("player", o.Worker, 0, true)
	if len(o.Kiosk) > 0 {
		wg.Add(1)
		if windowWatch && o.KeepRestored != "" {
			go func() { defer wg.Done(); keepWindow(ctx, o) }()
		} else {
			go keep("kiosk browser", o.Kiosk, 3*time.Second, false) // let the screen server start first
		}
	}
	if o.KeepRestored != "" {
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if n := restoreMinimised(o.KeepRestored, o.Maximise); n > 0 {
						if o.Maximise {
							o.Log.Printf("studio screen wasn't maximised; maximised it")
						} else {
							o.Log.Printf("studio screen was minimised; restored it")
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	return nil
}

// keepWindow keeps the studio screen open by its window rather than by the
// browser process (Windows). A Chromium browser started on a profile that is
// already open hands the page to the running copy and exits at once, so
// watching the process would open a new window every few seconds. Instead:
// if no window titled KeepRestored exists, open one, and give it time to
// appear before looking again.
func keepWindow(ctx context.Context, o Options) {
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	if !wait(3 * time.Second) { // let the screen server start first
		return
	}
	opened := 0
	for {
		// An error page (title "127.0.0.1…") still counts as our window.
		if windowOpen(o.KeepRestored) || windowOpen("127.0.0.1") {
			if !wait(2 * time.Second) {
				return
			}
			continue
		}
		for o.ReadyURL != "" && !answers(o.ReadyURL) {
			if !wait(time.Second) {
				return
			}
		}
		cmd := exec.CommandContext(ctx, o.Kiosk[0], o.Kiosk[1:]...)
		if err := cmd.Start(); err != nil {
			o.Log.Printf("studio screen: can't start the browser: %v", err)
		} else {
			opened++
			if opened > 1 {
				o.Log.Printf("studio screen window was closed; opened it again (%d)", opened-1)
			}
			go cmd.Wait() // reap it; a hand-off to a running copy exits at once
		}
		if !wait(15 * time.Second) { // a browser can take a while to show its window
			return
		}
	}
}

func answers(url string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(url)
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == http.StatusOK
}
