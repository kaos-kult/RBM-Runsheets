package main

import "syscall"

// hideConsole detaches from the console window Windows opened for this
// program, which closes it. The program carries on; logs go to its file.
func hideConsole() {
	syscall.NewLazyDLL("kernel32.dll").NewProc("FreeConsole").Call()
}
