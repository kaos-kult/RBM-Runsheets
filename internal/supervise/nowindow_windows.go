package supervise

import (
	"os/exec"
	"syscall"
)

// noWindow starts a console program without a console window
// (CREATE_NO_WINDOW). Only for the worker: a browser started this way
// could start hidden.
func noWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}
