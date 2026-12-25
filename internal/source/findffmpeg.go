package source

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// FFmpegInstall is how to install ffmpeg on this OS, for the boot log and
// the pages.
func FFmpegInstall() string { return ffmpegInstall(runtime.GOOS) }

func ffmpegInstall(goos string) string {
	switch goos {
	case "windows":
		return "winget install Gyan.FFmpeg"
	case "darwin":
		return "brew install ffmpeg"
	}
	return "apt install ffmpeg"
}

// FindFFmpeg is the ffmpeg binary watchglass gets frames with: the one on
// PATH, or else one in the places the usual installers put it. On Windows
// those are winget's and Chocolatey's directories, which are on the PATH of
// programs started after the install but not of a watchglass that was
// running already; on macOS Homebrew's, which a service started by launchd
// doesn't have on PATH.
func FindFFmpeg() (string, error) {
	return findFFmpeg(runtime.GOOS, exec.LookPath, os.Getenv, globFiles)
}

func findFFmpeg(goos string, look func(string) (string, error), getenv func(string) string, glob func(string) []string) (string, error) {
	if p, err := look("ffmpeg"); err == nil {
		return p, nil
	}
	for _, c := range ffmpegPlaces(goos, getenv) {
		if m := glob(c); len(m) > 0 {
			return m[len(m)-1], nil // the newest, when winget kept an older one
		}
	}
	return "", errors.New("ffmpeg not found")
}

// ffmpegPlaces are the places FindFFmpeg checks after PATH, in order, as
// filepath.Glob patterns. winget unpacks the program into a folder named
// after the package and the version, and links to it from Links only where
// Windows lets it make links.
func ffmpegPlaces(goos string, getenv func(string) string) []string {
	var out []string
	switch goos {
	case "windows":
		for _, p := range []struct{ env, sub string }{
			{"LOCALAPPDATA", `Microsoft\WinGet\Links`},
			{"LOCALAPPDATA", `Microsoft\WinGet\Packages\Gyan.FFmpeg*\*\bin`},
			{"ProgramFiles", `WinGet\Links`},
			{"ProgramFiles", `WinGet\Packages\Gyan.FFmpeg*\*\bin`},
			{"ProgramData", `chocolatey\bin`},
		} {
			if dir := getenv(p.env); dir != "" {
				out = append(out, strings.TrimRight(dir, `\/`)+`\`+p.sub+`\ffmpeg.exe`)
			}
		}
	case "darwin":
		out = append(out, "/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg")
	}
	return out
}

// globFiles are the files that match pattern, in name order.
func globFiles(pattern string) []string {
	all, _ := filepath.Glob(pattern) // a bad pattern matches nothing
	var files []string
	for _, p := range all {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			files = append(files, p)
		}
	}
	return files
}

// ffmpegPath is the program to run for bin (FFmpeg.Bin). "ffmpeg" is
// looked up on every grab, so a watch without it starts reading once it is
// installed. When it isn't, or is on PATH, the name is left for os/exec to
// look up, whose error the pages know.
func ffmpegPath(bin string) string {
	if bin != "ffmpeg" {
		return bin
	}
	if _, err := exec.LookPath(bin); err == nil {
		return bin
	}
	if p, err := FindFFmpeg(); err == nil {
		return p
	}
	return bin
}
