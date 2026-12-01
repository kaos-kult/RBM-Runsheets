// Package supervise keeps a worker process and the kiosk browser running
// (design 6.1): if either exits, it is started again within two seconds.
package supervise

import (
	"context"
	"log"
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
		go keep("kiosk browser", o.Kiosk, 3*time.Second, false) // let the screen server start first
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
					if n := restoreMinimised(o.KeepRestored); n > 0 {
						o.Log.Printf("studio screen was minimised; restored it")
					}
				}
			}
		}()
	}
	wg.Wait()
	return nil
}
