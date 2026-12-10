//go:build windows

package ocr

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

// TestConsoleHelper is not a test: TestOCRChildHasItsOwnConsole runs this
// test binary in tesseract's place, and it prints how many processes share
// its console.
func TestConsoleHelper(t *testing.T) {
	if os.Getenv("WATCHGLASS_CONSOLE_HELPER") != "1" {
		t.Skip("helper process only")
	}
	fmt.Print(consoleProcesses())
	os.Exit(0)
}

// Closing watchglass's window sends the close event to every process on
// its console. A tesseract (or rapidocr's Python) on that console died
// with it, before watchglass had cancelled the read, and the failed read
// counted toward the watch's health (a false "down" alert on the way out).
// Both run through execRunEnv, on a hidden console of their own.
func TestOCRChildHasItsOwnConsole(t *testing.T) {
	if consoleProcesses() == 0 {
		t.Skip("this test process has no console to share")
	}
	t.Setenv("WATCHGLASS_CONSOLE_HELPER", "1")
	for name, run := range map[string]func(context.Context, string, []byte, ...string) ([]byte, error){
		"tesseract": tesseractRun, "rapidocr": execRun,
	} {
		out, err := run(context.Background(), os.Args[0], nil, "-test.run=^TestConsoleHelper$")
		if err != nil {
			t.Fatalf("%s helper: %v", name, err)
		}
		if got := strings.TrimSpace(string(out)); got != "1" {
			t.Errorf("%s: processes on the child's console = %s, want 1 (its own console, not watchglass's)", name, got)
		}
	}
}
