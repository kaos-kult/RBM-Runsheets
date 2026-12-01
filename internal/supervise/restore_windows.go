package supervise

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	enumWindows     = user32.NewProc("EnumWindows")
	getWindowTextW  = user32.NewProc("GetWindowTextW")
	isIconic        = user32.NewProc("IsIconic")
	isWindowVisible = user32.NewProc("IsWindowVisible")
	showWindow      = user32.NewProc("ShowWindow")

	// One callback for the life of the program: Windows callbacks made by
	// syscall.NewCallback are never freed, so they must not be made per call.
	scanMu      sync.Mutex
	scanPrefix  string
	scanRestore bool
	scanFound   int
	scanFixed   int
	scanCB      = syscall.NewCallback(func(h syscall.Handle, _ uintptr) uintptr {
		if v, _, _ := isWindowVisible.Call(uintptr(h)); v == 0 {
			return 1
		}
		var buf [256]uint16
		n, _, _ := getWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || !strings.HasPrefix(syscall.UTF16ToString(buf[:n]), scanPrefix) {
			return 1
		}
		scanFound++
		if ic, _, _ := isIconic.Call(uintptr(h)); ic != 0 && scanRestore {
			const swRestore = 9
			showWindow.Call(uintptr(h), swRestore)
			scanFixed++
		}
		return 1
	})
)

// scanWindows counts the top-level windows whose title starts with prefix,
// and with restore set, un-minimises them (without bringing them in front).
func scanWindows(prefix string, restore bool) (found, restored int) {
	scanMu.Lock()
	defer scanMu.Unlock()
	scanPrefix, scanRestore, scanFound, scanFixed = prefix, restore, 0, 0
	enumWindows.Call(scanCB, 0)
	return scanFound, scanFixed
}

func restoreMinimised(prefix string) int {
	_, n := scanWindows(prefix, true)
	return n
}

// windowWatch is available: the browser is kept by its window, not its process.
const windowWatch = true

func windowOpen(prefix string) bool {
	n, _ := scanWindows(prefix, false)
	return n > 0
}
