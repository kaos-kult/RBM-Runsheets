// Package textfile reads small text files written by any Windows tool.
//
// Windows PowerShell 5.1 writes UTF-8 with a byte-order mark (Set-Content
// -Encoding UTF8) or UTF-16 (the > redirect). Go's JSON reader accepts
// neither, so config and station files go through Read.
package textfile

import (
	"bytes"
	"errors"
	"os"
	"unicode/utf16"
)

// Read returns a file's contents as plain UTF-8.
func Read(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Normalise(b)
}

// Normalise strips a UTF-8 byte-order mark and converts UTF-16 to UTF-8.
func Normalise(b []byte) ([]byte, error) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return b[3:], nil
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return fromUTF16(b[2:], false)
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return fromUTF16(b[2:], true)
	}
	return b, nil
}

func fromUTF16(b []byte, bigEndian bool) ([]byte, error) {
	if len(b)%2 != 0 {
		return nil, errors.New("file looks like UTF-16 but has an odd length")
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		if bigEndian {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		} else {
			u[i] = uint16(b[2*i+1])<<8 | uint16(b[2*i])
		}
	}
	return []byte(string(utf16.Decode(u))), nil
}
