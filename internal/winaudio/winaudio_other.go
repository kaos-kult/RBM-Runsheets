//go:build !windows

// Package winaudio reads the default sound output's name, volume and mute
// state on Windows. Elsewhere it reports that it can't.
package winaudio

import "errors"

// Status is the default output as the system sees it.
type Status struct {
	Name   string
	Volume float32
	Muted  bool
}

// Read is only available on Windows.
func Read() (Status, error) { return Status{}, errors.New("sound device check is Windows only") }

// Supported reports whether this platform can be checked.
const Supported = false
