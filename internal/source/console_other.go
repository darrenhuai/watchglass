//go:build !windows

package source

import "os/exec"

// ownConsole does nothing outside Windows (see console_windows.go).
func ownConsole(*exec.Cmd) {}
