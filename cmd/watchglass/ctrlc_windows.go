//go:build windows

package main

import "syscall"

// A program started with Ctrl+C turned off (cmd's "start /b" does that,
// and the setting passes from a parent to its children) ignores Ctrl+C
// until it turns it back on: only Ctrl+Break, closing the window or Task
// Manager would stop it. Turning it on here, before anything else runs,
// makes Ctrl+C stop watchglass cleanly however it was started.
func init() {
	syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
}
