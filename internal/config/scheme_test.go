package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A URL's scheme means the same in capitals, which a phone keyboard starts
// it with. The rest of the source is the camera's and keeps its case.
func TestLowerScheme(t *testing.T) {
	for in, want := range map[string]string{
		"Http://Cam/Snap.JPG":            "http://Cam/Snap.JPG",
		"HTTPS://User:PW@cam/":           "https://User:PW@cam/",
		"RTSP://cam/Live":                "rtsp://cam/Live",
		"Rtsps://cam/Live":               "rtsps://cam/Live",
		"http://cam/?next=HTTP://Other/": "http://cam/?next=HTTP://Other/",
		// Not URLs, or not ones watchglass reads: as they were typed.
		"FFmpeg:-i HTTP://cam/": "FFmpeg:-i HTTP://cam/",
		"V4L2:/dev/video0":      "V4L2:/dev/video0",
		"FTP://cam/":            "FTP://cam/",
		"HTTP:/cam":             "HTTP:/cam",
		"":                      "",
	} {
		if got := LowerScheme(in); got != want {
			t.Errorf("LowerScheme(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadTakesACapitalisedScheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watchglass.yaml")
	yaml := `watches:
  - name: cam
    source: Https://cam/Snap.JPG
    tls_insecure: true
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: pixel_change, threshold: 10}
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.Watches[0].Source, "https://cam/Snap.JPG"; got != want {
		t.Errorf("source = %q, want %q", got, want)
	}
}
