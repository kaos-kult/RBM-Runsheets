//go:build !windows

package supervise

func restoreMinimised(string) int { return 0 }
