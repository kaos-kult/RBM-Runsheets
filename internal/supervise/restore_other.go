//go:build !windows

package supervise

func restoreMinimised(string) int { return 0 }

const windowWatch = false

func windowOpen(string) bool { return false }
