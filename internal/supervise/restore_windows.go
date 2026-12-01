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
	restoreMu     sync.Mutex
	restorePrefix string
	restored      int
	restoreCB     = syscall.NewCallback(func(h syscall.Handle, _ uintptr) uintptr {
		if v, _, _ := isWindowVisible.Call(uintptr(h)); v == 0 {
			return 1
		}
		var buf [256]uint16
		n, _, _ := getWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || !strings.HasPrefix(syscall.UTF16ToString(buf[:n]), restorePrefix) {
			return 1
		}
		if ic, _, _ := isIconic.Call(uintptr(h)); ic != 0 {
			const swRestore = 9
			showWindow.Call(uintptr(h), swRestore)
			restored++
		}
		return 1
	})
)

// restoreMinimised un-minimises every top-level window whose title starts
// with prefix, without bringing it in front of anything. It returns how many
// it restored.
func restoreMinimised(prefix string) int {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	restorePrefix, restored = prefix, 0
	enumWindows.Call(restoreCB, 0)
	return restored
}
