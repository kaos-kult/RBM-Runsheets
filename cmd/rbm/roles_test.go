package main

import (
	"strings"
	"testing"
)

func TestScreenCommand(t *testing.T) {
	k := strings.Join(screenCommand(`C:\brave.exe`, "http://127.0.0.1:8711", `C:\RBM\data\browser`, ""), " ")
	if !strings.Contains(k, "--kiosk http://127.0.0.1:8711") || !strings.Contains(k, `--user-data-dir=C:\RBM\data\browser`) {
		t.Fatalf("kiosk mode needs the URL full screen in its own profile: %s", k)
	}
	w := strings.Join(screenCommand(`C:\brave.exe`, "http://127.0.0.1:8711", `C:\RBM\data\browser`, "window"), " ")
	if strings.Contains(w, "--kiosk") || !strings.Contains(w, "--app=http://127.0.0.1:8711") || !strings.Contains(w, "--user-data-dir=") {
		t.Fatalf("window mode is an app window in its own profile, not kiosk: %s", w)
	}
	if !strings.Contains(w, "--start-maximized") || strings.Contains(w, "--window-size") {
		t.Fatalf("window mode must open maximised, with no fixed size (which Brave would use instead): %s", w)
	}
}
