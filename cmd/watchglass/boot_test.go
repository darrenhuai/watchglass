package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// booted is a watchglass started by boot.
type booted struct {
	base   string
	logs   *syncBuffer
	cancel context.CancelFunc
	done   chan error
}

// boot runs watchglass with cfg as its config.yaml, with no tesseract and
// no Python, and waits until it is ready.
func boot(t *testing.T, cfg string) *booted {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &booted{logs: &syncBuffer{}, cancel: cancel, done: make(chan error, 1)}
	log.SetOutput(b.logs)
	orig := runContext
	runContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	t.Cleanup(func() {
		cancel()
		runContext = orig
		log.SetOutput(os.Stderr)
	})
	go func() {
		b.done <- run(options{configPath: p, dbPath: filepath.Join(dir, "w.db"), listen: "127.0.0.1:0", tempDir: dir,
			tesseract: filepath.Join(dir, "no-tesseract.exe"), python: filepath.Join(dir, "no-python.exe")})
	}()
	for deadline := time.Now().Add(2 * time.Minute); b.base == ""; {
		select {
		case err := <-b.done:
			t.Fatalf("watchglass stopped at start: %v\n%s", err, b.logs)
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("never ready:\n%s", b.logs)
		}
		b.base = readyRe.FindString(b.logs.String())
	}
	return b
}

// get is the page at path.
func (b *booted) get(t *testing.T, path string) string {
	t.Helper()
	resp, err := http.Get(b.base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// waitFor waits until the page at path says want.
func (b *booted) waitFor(t *testing.T, path, want string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if strings.Contains(b.get(t, path), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never said %q; the log:\n%s", path, want, b.logs)
		}
	}
}

// stop ends watchglass and waits until it has.
func (b *booted) stop(t *testing.T) {
	t.Helper()
	b.cancel()
	select {
	case err := <-b.done:
		if err != nil {
			t.Errorf("run = %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("run didn't stop")
	}
}
