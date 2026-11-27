package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// wav builds a 16-bit PCM WAV of a sine wave.
func wav(rate, channels int, freq, dbfs float64, seconds float64) []byte {
	n := int(float64(rate) * seconds)
	amp := math.Pow(10, dbfs/20)
	var body bytes.Buffer
	for i := 0; i < n; i++ {
		v := int16(math.Round(amp * 32767 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))))
		for c := 0; c < channels; c++ {
			binary.Write(&body, binary.LittleEndian, v)
		}
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+body.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(channels), uint32(rate),
		uint32(rate * channels * 2), uint16(channels * 2), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(body.Len()))
	b.Write(body.Bytes())
	return b.Bytes()
}

// EBU Tech 3341 case 1: a stereo 1 kHz sine at -23 dBFS reads -23.0 LUFS.
func TestReferenceTone(t *testing.T) {
	for _, rate := range []int{44100, 48000} {
		f, err := Inspect(wav(rate, 2, 1000, -23, 20))
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(f.LUFS+23) > 0.1 {
			t.Fatalf("%d Hz: want -23.0 LUFS, got %.2f", rate, f.LUFS)
		}
		if f.DurationMS != 20000 {
			t.Fatalf("duration %d", f.DurationMS)
		}
		if math.Abs(f.PeakDB+23) > 0.1 {
			t.Fatalf("peak %.2f", f.PeakDB)
		}
	}
	// Mono at the same level is one channel: 3 dB lower.
	f, _ := Inspect(wav(48000, 1, 1000, -23, 20))
	if math.Abs(f.LUFS+26.0) > 0.15 {
		t.Fatalf("mono: want about -26 LUFS, got %.2f", f.LUFS)
	}
}

func TestGain(t *testing.T) {
	if g := Gain(-24.9, -6, -18); g != 5 { // peak limit: -6 + 5 = -1
		t.Fatalf("gain %v", g)
	}
	if g := Gain(-11.3, -0.2, -18); g != -6.7 {
		t.Fatalf("gain %v", g)
	}
}

func TestRejectsOtherFormats(t *testing.T) {
	if _, err := Decode([]byte("....ftypM4A ")); err != ErrFormat {
		t.Fatal("M4A should be refused with the export message")
	}
}

// Compare with ffmpeg on the real library, when both are available.
func TestAgainstFFmpeg(t *testing.T) {
	lib := "../../../Promo Audio Files 11 11 2026 - Copy"
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	files, _ := filepath.Glob(filepath.Join(lib, "*.mp3"))
	if len(files) == 0 {
		t.Skip("library not present")
	}
	rx := regexp.MustCompile(`I:\s+(-?[\d.]+) LUFS`)
	checked, worst := 0, 0.0
	for i, f := range files {
		if strings.Contains(strings.ToLower(f), "fill") || i%9 != 0 {
			continue // a spread of about 20 files
		}
		data, _ := os.ReadFile(f)
		got, err := Inspect(data)
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
		out, _ := exec.Command("ffmpeg", "-nostats", "-i", f, "-af", "ebur128", "-f", "null", "-").CombinedOutput()
		m := rx.FindAllSubmatch(out, -1)
		if m == nil {
			t.Fatalf("no ffmpeg reading for %s", f)
		}
		want, _ := strconv.ParseFloat(string(m[len(m)-1][1]), 64)
		d := math.Abs(got.LUFS - want)
		worst = math.Max(worst, d)
		if d > 0.3 {
			t.Errorf("%s: %.1f LUFS, ffmpeg %.1f", filepath.Base(f), got.LUFS, want)
		}
		checked++
	}
	t.Logf("checked %d library files; largest difference from ffmpeg %.2f LU", checked, worst)
}
