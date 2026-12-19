// Package player is the studio role: it builds breaks from the local plan,
// plays them gaplessly, logs every item and serves the studio screen
// (design sections 5 and 6).
package player

import (
	"encoding/binary"
	"io"
	"math"
	"sync"

	"rbm/internal/audio"
	"rbm/internal/model"
)

// Rate is the output sample rate: nearly all the library is 44.1 kHz (design 6.3).
const Rate = 44100

// Clip is one decoded, level-adjusted recording ready to play.
type Clip struct {
	Rec       *model.Recording
	Allotment string
	Deal      string
	Group     string // break group name, or "button" / "show_start"
	Source    string // break / button / show_start
	pcm       []float32
}

// Frames is the clip's length in stereo frames.
func (c *Clip) Frames() int { return len(c.pcm) / 2 }

// MS is the clip's length in milliseconds.
func (c *Clip) MS() int { return c.Frames() * 1000 / Rate }

// NewClip decodes audio, resamples it to Rate and applies the recording's gain.
func NewClip(rec *model.Recording, data []byte) (*Clip, error) {
	p, err := audio.Decode(data)
	if err != nil {
		return nil, err
	}
	pcm := p.Samples
	if p.Rate != Rate {
		pcm = resample(pcm, p.Rate, Rate)
	}
	g := float32(math.Pow(10, rec.GainDB/20))
	out := make([]float32, len(pcm))
	for i, v := range pcm {
		v *= g
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		out[i] = v
	}
	return &Clip{Rec: rec, pcm: out}, nil
}

// resample converts interleaved stereo by linear interpolation. Spots are
// speech and music beds; this is transparent at these ratios.
func resample(in []float32, from, to int) []float32 {
	frames := len(in) / 2
	n := int(int64(frames) * int64(to) / int64(from))
	out := make([]float32, n*2)
	step := float64(from) / float64(to)
	for i := 0; i < n; i++ {
		pos := float64(i) * step
		j := int(pos)
		f := float32(pos - float64(j))
		for c := 0; c < 2; c++ {
			a := in[2*j+c]
			b := a
			if j+1 < frames {
				b = in[2*(j+1)+c]
			}
			out[2*i+c] = a + (b-a)*f
		}
	}
	return out
}

// ItemEvent reports an item starting or ending in a stream.
type ItemEvent struct {
	Index     int
	Clip      *Clip
	Started   bool // false = ended
	PlayedMS  int
	Completed bool
}

// Stream plays a list of clips back to back as one gapless audio stream. It
// is an io.Reader of 32-bit float little-endian stereo for the audio output.
type Stream struct {
	mu       sync.Mutex
	clips    []*Clip
	idx      int // current clip
	off      int // frames read of the current clip
	consumed int // frames read in total
	fade     int // frames left in a stop fade; -1 = not stopping
	after    bool // stop when the current item ends (Stop early, first press)
	done     bool
	events   chan ItemEvent
}

const fadeFrames = Rate * 50 / 1000 // 50 ms (design 6.2)

// NearlyDoneFrames: an item cut with no more than this left (and at least
// 90% heard) still went to air, so it counts as played (decided 19 Dec 2026,
// after a sponsor read was stopped in its last second and owed again).
const NearlyDoneFrames = Rate * 3

func nearlyDone(c *Clip, off int) bool {
	left := c.Frames() - off
	return left <= NearlyDoneFrames && left*10 <= c.Frames()
}

// NewStream makes a stream; events are delivered on the returned channel,
// which is closed when the stream ends.
func NewStream(clips []*Clip) (*Stream, <-chan ItemEvent) {
	s := &Stream{clips: clips, fade: -1, events: make(chan ItemEvent, 64)}
	if len(clips) == 0 {
		s.done = true
		close(s.events)
	}
	return s, s.events
}

func (s *Stream) emitStart() {
	if s.idx < len(s.clips) && s.off == 0 {
		s.events <- ItemEvent{Index: s.idx, Clip: s.clips[s.idx], Started: true}
	}
}

func (s *Stream) endCurrent(completed bool) {
	c := s.clips[s.idx]
	s.events <- ItemEvent{Index: s.idx, Clip: c, PlayedMS: s.off * 1000 / Rate, Completed: completed}
	s.idx++
	s.off = 0
}

func (s *Stream) finish() {
	if !s.done {
		s.done = true
		close(s.events)
	}
}

// Read fills p with audio. It never blocks.
func (s *Stream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return 0, io.EOF
	}
	n := 0
	for n+8 <= len(p) {
		if s.idx >= len(s.clips) {
			s.finish()
			break
		}
		if s.off == 0 {
			s.emitStart()
		}
		c := s.clips[s.idx]
		if s.off >= c.Frames() {
			s.endCurrent(true)
			if s.after {
				// Stop early: the item finished; nothing else plays.
				s.clips = s.clips[:s.idx]
				s.finish()
				break
			}
			continue
		}
		l, r := c.pcm[2*s.off], c.pcm[2*s.off+1]
		if s.fade >= 0 {
			g := float32(s.fade) / fadeFrames
			l, r = l*g, r*g
			if s.fade == 0 {
				// Stop: the current item ends here, unfinished; nothing else plays.
				s.endCurrent(nearlyDone(c, s.off))
				s.clips = s.clips[:s.idx]
				s.finish()
				break
			}
			s.fade--
		}
		binary.LittleEndian.PutUint32(p[n:], math.Float32bits(l))
		binary.LittleEndian.PutUint32(p[n+4:], math.Float32bits(r))
		n += 8
		s.off++
		s.consumed++
	}
	if n == 0 && s.done {
		return 0, io.EOF
	}
	return n, nil
}

// StopAfterCurrent ends the stream when the current item finishes, so a
// sponsor read is never cut off by Stop early.
func (s *Stream) StopAfterCurrent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.done {
		s.after = true
	}
}

// Stopping reports whether a stop is under way (after the current item, or fading).
func (s *Stream) Stopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.after || s.fade >= 0
}

// Stop fades out over 50 ms and ends the stream (design 6.2).
func (s *Stream) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.done && s.fade < 0 {
		s.fade = fadeFrames
	}
}

// InsertNext puts a clip straight after the current item: a safety button
// pressed during a break (design 5.3).
func (s *Stream) InsertNext(c *Clip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	at := s.idx + 1
	if s.idx >= len(s.clips) {
		at = len(s.clips)
	}
	s.clips = append(s.clips[:at], append([]*Clip{c}, s.clips[at:]...)...)
}

// Progress is where the stream is: the current item and time left.
type Progress struct {
	Index       int
	Count       int
	ItemLeftMS  int
	TotalLeftMS int
	Done        bool
	Clips       []*Clip
}

// Progress reports position, adjusted by latency ms still buffered in the output.
func (s *Stream) Progress(latencyMS int) Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Progress{Index: s.idx, Count: len(s.clips), Done: s.done, Clips: append([]*Clip(nil), s.clips...)}
	if s.idx < len(s.clips) {
		p.ItemLeftMS = (s.clips[s.idx].Frames()-s.off)*1000/Rate + latencyMS
		left := s.clips[s.idx].Frames() - s.off
		for _, c := range s.clips[s.idx+1:] {
			left += c.Frames()
		}
		p.TotalLeftMS = left*1000/Rate + latencyMS
	}
	if s.after && s.idx < len(s.clips) {
		p.TotalLeftMS = p.ItemLeftMS
	}
	if s.fade >= 0 {
		p.TotalLeftMS = s.fade*1000/Rate + latencyMS
	}
	return p
}
