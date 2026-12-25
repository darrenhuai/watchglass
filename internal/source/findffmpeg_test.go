package source

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFFmpegInstallPerOS(t *testing.T) {
	for goos, want := range map[string]string{
		"windows": "winget install Gyan.FFmpeg",
		"darwin":  "brew install ffmpeg",
		"linux":   "apt install ffmpeg",
	} {
		if got := ffmpegInstall(goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
}

// PATH first, then the places the installers in ffmpegInstall use: a
// program that was running before the install still has the old PATH, and
// one started by launchd never has Homebrew's directory on it.
func TestFindFFmpegLooksWhereItIsInstalled(t *testing.T) {
	env := map[string]string{
		"LOCALAPPDATA": `C:\Users\me\AppData\Local\`,
		"ProgramFiles": `C:\Program Files`,
		"ProgramData":  `C:\ProgramData`,
	}
	getenv := func(k string) string { return env[k] }
	notOnPath := func(string) (string, error) { return "", errors.New("not found") }
	for goos, want := range map[string][]string{
		"windows": {
			`C:\Users\me\AppData\Local\Microsoft\WinGet\Links\ffmpeg.exe`,
			`C:\Users\me\AppData\Local\Microsoft\WinGet\Packages\Gyan.FFmpeg*\*\bin\ffmpeg.exe`,
			`C:\Program Files\WinGet\Links\ffmpeg.exe`,
			`C:\Program Files\WinGet\Packages\Gyan.FFmpeg*\*\bin\ffmpeg.exe`,
			`C:\ProgramData\chocolatey\bin\ffmpeg.exe`,
		},
		"darwin": {"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"},
		"linux":  nil,
	} {
		places := ffmpegPlaces(goos, getenv)
		if strings.Join(places, "|") != strings.Join(want, "|") {
			t.Errorf("%s: places = %q, want %q", goos, places, want)
			continue
		}
		for _, w := range want {
			// The newest of several versions.
			at := strings.Replace(w, "*", "_x", 1)
			older, newer := strings.Replace(at, "*", "ffmpeg-8.1-full_build", 1), strings.Replace(at, "*", "ffmpeg-9.1-full_build", 1)
			glob := func(p string) []string {
				if p != w {
					return nil
				}
				return []string{older, newer}
			}
			if got, err := findFFmpeg(goos, notOnPath, getenv, glob); err != nil || got != newer {
				t.Errorf("%s: installed at %s: got %q, %v", goos, newer, got, err)
			}
		}
		none := func(string) []string { return nil }
		if got, err := findFFmpeg(goos, notOnPath, getenv, none); err == nil {
			t.Errorf("%s: found %q with nothing installed", goos, got)
		}
		onPath := func(n string) (string, error) { return "/on/path/" + n, nil }
		all := func(p string) []string { return []string{p} }
		if got, err := findFFmpeg(goos, onPath, getenv, all); err != nil || got != "/on/path/ffmpeg" {
			t.Errorf("%s: PATH should win: got %q, %v", goos, got, err)
		}
	}
	// An unset variable is no place at all, not a path from the root of
	// the drive watchglass runs on.
	if p := ffmpegPlaces("windows", func(string) string { return "" }); len(p) != 0 {
		t.Errorf("places with nothing set = %q", p)
	}
}

// A grab runs the ffmpeg an installer put off PATH, so a watch that had
// none starts reading once it is installed, with no restart.
func TestFFmpegInstalledWhileRunning(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the places on other systems are fixed paths")
	}
	local := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ProgramFiles", t.TempDir())
	t.Setenv("ProgramData", t.TempDir())
	t.Setenv("LOCALAPPDATA", local)
	if got := ffmpegPath("ffmpeg"); got != "ffmpeg" {
		t.Fatalf("not installed: %q, want ffmpeg, whose error says so", got)
	}
	bin := filepath.Join(local, `Microsoft\WinGet\Packages\Gyan.FFmpeg_Microsoft.Winget.Source_8wekyb3d8bbwe\ffmpeg-9.1-full_build\bin`)
	// A folder by that name is not a program.
	if err := os.MkdirAll(filepath.Join(local, `Microsoft\WinGet\Links\ffmpeg.exe`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg.exe"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := ffmpegPath("ffmpeg"), filepath.Join(bin, "ffmpeg.exe"); got != want {
		t.Errorf("installed: %q, want %q", got, want)
	}
	if got := ffmpegPath(`D:\other.exe`); got != `D:\other.exe` {
		t.Errorf("a Bin that isn't ffmpeg was replaced: %q", got)
	}
}
