package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config.yaml that Load turns down at boot is printed by main as the
// reason watchglass didn't start. When the refusal quotes a watch's source
// (one with a scheme watchglass doesn't read, say), the source's password
// must not be in that text: it goes to the console, the container log and
// the add-on's log page.
func TestBootRefusalShowsNoSourcePassword(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"password in the URL", "ftp://admin:hunter2@cam.local/snap.jpg", `"ftp://..."`},
		{"password in the query", "ftp://cam.local/snap.jpg?user=admin&password=hunter2", `"ftp://..."`},
		{"token in the query", "smb://cam.local/snap.jpg?token=hunter2", `"smb://..."`},
		{"a typo in the scheme", "rstp://admin:hunter2@192.168.1.20/live", `"rstp://..."`},
		{"one slash", "rtsp:/admin:hunter2@192.168.1.20/live", `"rtsp:..."`},
		{"no slashes", "rtsp:admin:hunter2@192.168.1.20/live", `"rtsp:..."`},
		{"no colon", "rtsp//admin:hunter2@192.168.1.20/live", `"rtsp..."`},
		{"no scheme", "admin:hunter2@192.168.1.20:554/live", `"admin:..."`},
		{"no scheme, password in the path", "192.168.1.20/user=admin&password=hunter2", `"192.168.1.20..."`},
		{"a space", "rtsp ://admin:hunter2@192.168.1.20/live", `"rtsp..."`},
		{"ffmpeg misspelt", "ffmepg:-headers X-Api-Key:hunter2 -i http://192.168.1.20/snap.jpg", `"ffmepg:..."`},
		{"a login with no user", "hunter2@192.168.1.20/live", `"..."`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "config.yaml")
			yml := "watches:\n  - name: printer\n    source: '" + c.source + "'\n"
			if err := os.WriteFile(p, []byte(yml), 0o600); err != nil {
				t.Fatal(err)
			}
			err := run(options{configPath: p, dbPath: filepath.Join(dir, "w.db"), listen: "127.0.0.1:0", tempDir: dir})
			if err == nil {
				t.Fatal("run started with a source it can't read")
			}
			msg := err.Error()
			if strings.Contains(msg, "hunter2") {
				t.Errorf("the boot error shows the password: %s", msg)
			}
			if want := "unsupported source " + c.want + ": expected one of"; !strings.Contains(msg, want) {
				t.Errorf("boot error = %s; want %q", msg, want)
			}
		})
	}
}

// Redacting keeps what callers test the error for (permissionHint looks
// for fs.ErrPermission) and leaves a text with no password alone.
func TestRedactBootErr(t *testing.T) {
	if redactBootErr(nil) != nil {
		t.Error("nil became an error")
	}
	plain := errors.New("parse config.yaml: yaml: line 3: did not find expected key")
	if got := redactBootErr(plain); got != plain {
		t.Errorf("an error with nothing to hide was replaced: %v", got)
	}
	denied := &fs.PathError{Op: "open", Path: "/data/ftp://u:hunter2@x/config.yaml", Err: fs.ErrPermission}
	got := redactBootErr(denied)
	if !errors.Is(got, fs.ErrPermission) {
		t.Error("errors.Is(fs.ErrPermission) lost")
	}
	if strings.Contains(got.Error(), "hunter2") {
		t.Errorf("password kept: %v", got)
	}
	if hinted := permissionHint(got); strings.Contains(hinted.Error(), "hunter2") {
		t.Errorf("permissionHint brought the password back: %v", hinted)
	}
}
