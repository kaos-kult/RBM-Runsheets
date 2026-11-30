//go:build !windows

package supervise

import "os/exec"

func noWindow(*exec.Cmd) {}
