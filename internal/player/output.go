package player

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
)

// Output plays a stream to the PC's default sound output (design 6.3).
type Output interface {
	// Play starts reading src; it returns at once.
	Play(src io.Reader) error
	// Stop abandons the current playback.
	Stop()
	// LatencyMS is how much audio is buffered ahead of what's audible.
	LatencyMS() int
	// Name describes the output for the status report.
	Name() string
	// OK reports whether the output can play.
	OK() bool
}

// otoOutput uses the default device through oto (WASAPI on Windows, Core
// Audio on macOS, PulseAudio/ALSA on Linux).
type otoOutput struct {
	mu  sync.Mutex
	ctx *oto.Context
	p   *oto.Player
	err error
}

// OpenDefault opens the default output. If it can't, the returned output
// reports not OK and the screen shows "No sound output" (design 5.4).
func OpenDefault() Output {
	o := &otoOutput{}
	o.open()
	return o
}

func (o *otoOutput) open() {
	ctx, ready, err := oto.NewContext(&oto.NewContextOptions{SampleRate: Rate, ChannelCount: 2,
		Format: oto.FormatFloat32LE, BufferSize: 80 * time.Millisecond})
	if err != nil {
		o.err = err
		return
	}
	<-ready
	o.ctx, o.err = ctx, ctx.Err()
}

func (o *otoOutput) Play(src io.Reader) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ctx == nil {
		return errors.New("no sound output")
	}
	if err := o.ctx.Err(); err != nil {
		o.err = err
		return err
	}
	if o.p != nil {
		o.p.Close()
	}
	o.p = o.ctx.NewPlayer(src)
	o.p.SetBufferSize(Rate * 8 / 10) // ~100 ms of float stereo
	o.p.Play()
	return nil
}

func (o *otoOutput) Stop() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.p != nil {
		o.p.Pause()
		o.p.Close()
		o.p = nil
	}
}

func (o *otoOutput) LatencyMS() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.p == nil {
		return 0
	}
	return o.p.BufferedSize() / 8 * 1000 / Rate
}

func (o *otoOutput) Name() string { return "default output" }

func (o *otoOutput) OK() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.ctx != nil && o.ctx.Err() == nil
}

// FakeOutput consumes audio at a controllable speed, for tests and the
// simulator. Speed 0 means "as fast as possible".
type FakeOutput struct {
	mu     sync.Mutex
	src    io.Reader
	Speed  float64
	Broken bool
	stop   chan struct{}
}

func (f *FakeOutput) Play(src io.Reader) error {
	if f.Broken {
		return errors.New("no sound output")
	}
	f.Stop()
	f.mu.Lock()
	f.src = src
	f.stop = make(chan struct{})
	stop, speed := f.stop, f.Speed
	f.mu.Unlock()
	go func() {
		buf := make([]byte, 8*Rate/100) // 10 ms
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := src.Read(buf); err != nil {
				return
			}
			if speed > 0 {
				time.Sleep(time.Duration(float64(10*time.Millisecond) / speed))
			}
		}
	}()
	return nil
}

func (f *FakeOutput) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop != nil {
		close(f.stop)
		f.stop = nil
	}
}

func (f *FakeOutput) LatencyMS() int { return 0 }
func (f *FakeOutput) Name() string   { return "test output" }
func (f *FakeOutput) OK() bool       { return !f.Broken }
