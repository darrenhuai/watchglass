//go:build windows

package source

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// consoleProcesses is how many processes share this process's console
// (0 when it has none).
func consoleProcesses() int {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	var pids [64]uint32
	n, _, _ := proc.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return int(n)
}

// TestConsoleHelper is not a test: TestFFmpegHasItsOwnConsole runs this
// test binary in its place as "ffmpeg", and it prints how many processes
// share its console.
func TestConsoleHelper(t *testing.T) {
	if os.Getenv("WATCHGLASS_CONSOLE_HELPER") != "1" {
		t.Skip("helper process only")
	}
	fmt.Print(consoleProcesses())
	os.Exit(0)
}

// Closing watchglass's window sends the close event to every process on
// its console. An ffmpeg on that console died with it, before watchglass
// had cancelled the grab, and the failed grab counted toward the watch's
// health (a false "down" alert on the way out). ffmpeg now runs on a
// hidden console of its own, where it is the only process.
func TestFFmpegHasItsOwnConsole(t *testing.T) {
	if consoleProcesses() == 0 {
		t.Skip("this test process has no console to share")
	}
	t.Setenv("WATCHGLASS_CONSOLE_HELPER", "1")
	out, err := runFFmpeg(context.Background(), os.Args[0], "-test.run=^TestConsoleHelper$")
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "1" {
		t.Errorf("processes on ffmpeg's console = %s, want 1 (its own console, not watchglass's)", got)
	}
}
