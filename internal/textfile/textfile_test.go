package textfile

import (
	"encoding/json"
	"testing"
	"unicode/utf16"
)

func TestWindowsEncodings(t *testing.T) {
	want := `{"role":"player","player":{"studio":"A"}}`
	utf16le := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(want)) {
		utf16le = append(utf16le, byte(u), byte(u>>8))
	}
	for name, in := range map[string][]byte{
		"plain":                []byte(want),
		"UTF-8 with BOM":       append([]byte{0xEF, 0xBB, 0xBF}, want...),
		"UTF-16 (> in PS 5.1)": utf16le,
	} {
		got, err := Normalise(in)
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v", name, got, err)
		}
		var v map[string]any
		if err := json.Unmarshal(got, &v); err != nil {
			t.Fatalf("%s: JSON still unreadable: %v", name, err)
		}
	}
}
