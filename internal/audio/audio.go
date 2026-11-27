// Package audio decodes recordings and measures what the system needs to
// know about them: duration, integrated loudness and peak (design section 9).
// MP3 is decoded by a pure-Go decoder; WAV by the reader below.
package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/hajimehoshi/go-mp3"
)

// PCM is decoded audio: interleaved stereo samples in [-1, 1].
type PCM struct {
	Rate    int
	Samples []float32 // L, R, L, R ...
	Mono    bool      // the source had one channel (copied to both sides)
}

// Frames is the number of stereo frames.
func (p *PCM) Frames() int { return len(p.Samples) / 2 }

// DurationMS is the decoded length in milliseconds.
func (p *PCM) DurationMS() int {
	if p.Rate == 0 {
		return 0
	}
	return int(int64(p.Frames()) * 1000 / int64(p.Rate))
}

// ErrFormat means the file isn't MP3 or WAV.
var ErrFormat = errors.New("please export as MP3 or WAV")

// Decode reads MP3 or WAV, sniffing the content rather than trusting the name.
func Decode(data []byte) (*PCM, error) {
	switch {
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE":
		return decodeWAV(data)
	case len(data) >= 3 && (string(data[:3]) == "ID3" || (data[0] == 0xFF && data[1]&0xE0 == 0xE0)):
		return decodeMP3(data)
	}
	return nil, ErrFormat
}

func decodeMP3(data []byte) (*PCM, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mp3: %w", err)
	}
	raw, err := io.ReadAll(d)
	if err != nil && len(raw) == 0 {
		return nil, fmt.Errorf("mp3: %w", err)
	}
	// go-mp3 always gives 16-bit little-endian stereo.
	n := len(raw) / 2
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = float32(int16(binary.LittleEndian.Uint16(raw[2*i:]))) / 32768
	}
	return &PCM{Rate: d.SampleRate(), Samples: out[:n/2*2]}, nil
}

func decodeWAV(data []byte) (*PCM, error) {
	var format, channels, bits uint16
	var rate uint32
	var body []byte
	for p := 12; p+8 <= len(data); {
		id := string(data[p : p+4])
		size := int(binary.LittleEndian.Uint32(data[p+4:]))
		start := p + 8
		end := start + size
		if end > len(data) {
			end = len(data)
		}
		switch id {
		case "fmt ":
			if end-start < 16 {
				return nil, fmt.Errorf("wav: short fmt chunk")
			}
			format = binary.LittleEndian.Uint16(data[start:])
			channels = binary.LittleEndian.Uint16(data[start+2:])
			rate = binary.LittleEndian.Uint32(data[start+4:])
			bits = binary.LittleEndian.Uint16(data[start+14:])
			if format == 0xFFFE && end-start >= 26 { // WAVE_FORMAT_EXTENSIBLE: real format in the sub-format GUID
				format = binary.LittleEndian.Uint16(data[start+24:])
			}
		case "data":
			body = data[start:end]
		}
		p = start + size + size%2
	}
	if body == nil || channels == 0 || rate == 0 {
		return nil, fmt.Errorf("wav: missing fmt or data")
	}
	if channels > 2 {
		return nil, fmt.Errorf("wav: %d channels; please export mono or stereo", channels)
	}
	bps := int(bits / 8)
	read := func(b []byte) (float32, error) {
		switch {
		case format == 1 && bits == 16:
			return float32(int16(binary.LittleEndian.Uint16(b))) / 32768, nil
		case format == 1 && bits == 24:
			v := int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8
			return float32(v) / 8388608, nil
		case format == 1 && bits == 32:
			return float32(int32(binary.LittleEndian.Uint32(b))) / 2147483648, nil
		case format == 3 && bits == 32:
			return math.Float32frombits(binary.LittleEndian.Uint32(b)), nil
		}
		return 0, fmt.Errorf("wav: format %d with %d bits not supported", format, bits)
	}
	frame := bps * int(channels)
	frames := len(body) / frame
	out := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		l, err := read(body[i*frame:])
		if err != nil {
			return nil, err
		}
		r := l
		if channels == 2 {
			if r, err = read(body[i*frame+bps:]); err != nil {
				return nil, err
			}
		}
		out[2*i], out[2*i+1] = l, r
	}
	return &PCM{Rate: int(rate), Samples: out, Mono: channels == 1}, nil
}

// biquad is one second-order filter section.
type biquad struct{ b0, b1, b2, a1, a2 float64 }

// kWeighting returns the two ITU-R BS.1770-4 filters for a sample rate
// (the coefficients are derived for any rate, as in libebur128).
func kWeighting(rate float64) [2]biquad {
	f0, G, Q := 1681.974450955533, 3.999843853973347, 0.7071752369554196
	K := math.Tan(math.Pi * f0 / rate)
	Vh := math.Pow(10, G/20)
	Vb := math.Pow(Vh, 0.4996667741545416)
	a0 := 1 + K/Q + K*K
	shelf := biquad{(Vh + Vb*K/Q + K*K) / a0, 2 * (K*K - Vh) / a0, (Vh - Vb*K/Q + K*K) / a0, 2 * (K*K - 1) / a0, (1 - K/Q + K*K) / a0}
	f0, Q = 38.13547087602444, 0.5003270373238773
	K = math.Tan(math.Pi * f0 / rate)
	a0 = 1 + K/Q + K*K
	high := biquad{1, -2, 1, 2 * (K*K - 1) / a0, (1 - K/Q + K*K) / a0}
	return [2]biquad{shelf, high}
}

// Measure gives integrated loudness (LUFS, ITU-R BS.1770-4 / EBU R128 gating)
// and sample peak (dBFS). Silence returns -70 LUFS.
func Measure(p *PCM) (lufs, peakDB float64) {
	f := kWeighting(float64(p.Rate))
	n := p.Frames()
	weighted := make([]float64, n) // per-frame sum of squared K-weighted L and R
	peak := 0.0
	chans := 2
	if p.Mono {
		chans = 1 // BS.1770 measures a mono file as one channel
	}
	for ch := 0; ch < chans; ch++ {
		var sx1, sx2, sy1, sy2 float64 // shelf state
		var hx1, hx2, hy1, hy2 float64 // high-pass state
		for i := 0; i < n; i++ {
			x := float64(p.Samples[2*i+ch])
			if a := math.Abs(x); a > peak {
				peak = a
			}
			y := f[0].b0*x + f[0].b1*sx1 + f[0].b2*sx2 - f[0].a1*sy1 - f[0].a2*sy2
			sx2, sx1, sy2, sy1 = sx1, x, sy1, y
			z := f[1].b0*y + f[1].b1*hx1 + f[1].b2*hx2 - f[1].a1*hy1 - f[1].a2*hy2
			hx2, hx1, hy2, hy1 = hx1, y, hy1, z
			weighted[i] += z * z
		}
	}
	peakDB = -144
	if peak > 0 {
		peakDB = 20 * math.Log10(peak)
	}
	// 400 ms blocks every 100 ms (75% overlap).
	block, step := p.Rate*4/10, p.Rate/10
	prefix := make([]float64, n+1)
	for i, v := range weighted {
		prefix[i+1] = prefix[i] + v
	}
	var blocks []float64 // mean square per block
	for s := 0; s+block <= n; s += step {
		blocks = append(blocks, (prefix[s+block]-prefix[s])/float64(block))
	}
	if len(blocks) == 0 && n > 0 {
		blocks = append(blocks, prefix[n]/float64(n))
	}
	loud := func(ms float64) float64 { return -0.691 + 10*math.Log10(ms) }
	gated := func(threshold float64) (float64, int) {
		sum, k := 0.0, 0
		for _, ms := range blocks {
			if ms > 0 && loud(ms) > threshold {
				sum += ms
				k++
			}
		}
		return sum, k
	}
	sum, k := gated(-70)
	if k == 0 {
		return -70, peakDB
	}
	rel := loud(sum/float64(k)) - 10
	sum, k = gated(rel)
	if k == 0 {
		return -70, peakDB
	}
	return loud(sum / float64(k)), peakDB
}

// Gain returns the playback gain (dB) that brings a recording to target
// loudness without its peak going above -1 dBFS (design 9).
func Gain(lufs, peakDB, target float64) float64 {
	g := target - lufs
	if peakDB+g > -1 {
		g = -1 - peakDB
	}
	return math.Round(g*100) / 100
}

// Facts is what an upload or import records about a file.
type Facts struct {
	DurationMS int
	LUFS       float64
	PeakDB     float64
	Rate       int
}

// Inspect decodes data and measures it.
func Inspect(data []byte) (Facts, error) {
	p, err := Decode(data)
	if err != nil {
		return Facts{}, err
	}
	l, pk := Measure(p)
	return Facts{DurationMS: p.DurationMS(), LUFS: math.Round(l*10) / 10, PeakDB: math.Round(pk*10) / 10, Rate: p.Rate}, nil
}

// LooksLikeAudio is a cheap check of a file name for the upload form.
func LooksLikeAudio(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".mp3") || strings.HasSuffix(n, ".wav")
}
