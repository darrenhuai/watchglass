//go:build windows

package source

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW: the child gets a console of its own
// that is never shown.
const createNoWindow = 0x08000000

// ownConsole gives ffmpeg a hidden console of its own. Sharing watchglass's
// console, it would get the same Ctrl+C or window-close event and die with
// it, often before watchglass had cancelled the grab, so the grab failed
// and counted as a failed poll on the way out (a false "down" alert).
// With its own console only watchglass hears the event, and it ends
// ffmpeg through the grab's context.
func ownConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}
