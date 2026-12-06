package ocr

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHeldPipeHelper is the program TestStuckLauncherDoesNotHoldUp runs:
// as "launcher" it starts itself again as "child" on the same output and
// then hangs, the way py.exe or a shell script without exec runs Python;
// as "child" it hangs too, holding the output pipe.
func TestHeldPipeHelper(t *testing.T) {
	switch os.Getenv("WATCHGLASS_HELDPIPE") {
	case "launcher":
		cmd := exec.Command(os.Args[0], "-test.run=^TestHeldPipeHelper$")
		cmd.Env = append(os.Environ(), "WATCHGLASS_HELDPIPE=child")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		os.WriteFile(os.Getenv("WATCHGLASS_HELDPIPE_PID"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		time.Sleep(90 * time.Second)
		os.Exit(0)
	case "child":
		time.Sleep(90 * time.Second)
		os.Exit(0)
	default:
		t.Skip("helper process only")
	}
}

// A program run under a context whose child keeps the output pipe open
// doesn't hold up the caller past the deadline: before WaitDelay, a
// rapidocr check through a launcher that hung waited for the child, so
// start-up never went on.
func TestStuckLauncherDoesNotHoldUp(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	t.Cleanup(func() {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
				p.Release()
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	env := append(os.Environ(), "WATCHGLASS_HELDPIPE=launcher", "WATCHGLASS_HELDPIPE_PID="+pidFile)
	start := time.Now()
	_, err := execRunEnv(ctx, env, os.Args[0], nil, "-test.run=^TestHeldPipeHelper$")
	took := time.Since(start)
	if err == nil {
		t.Fatal("no error from a program the deadline stopped")
	}
	// The child sleeps 90 s; without WaitDelay the call takes that long.
	if took > 45*time.Second {
		t.Errorf("returned after %s, waiting for the child that held the pipe", took.Round(time.Second))
	}
}
