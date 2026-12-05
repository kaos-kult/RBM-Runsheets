//go:build !windows

package supervise

func restoreMinimised(string, bool) int { return 0 }

const windowWatch = false

func windowOpen(string) bool { return false }
