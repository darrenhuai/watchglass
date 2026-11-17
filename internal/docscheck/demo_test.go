package docscheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/demo"
)

var numberWords = []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight"}

// TestDocsCountTheDemoRightly: the sentences that count the demo's cameras
// and watches say what `watchglass -demo` runs. README's demo sentence
// counts the watches that fire (a value watch records and never fires),
// install.md's -demo row and examples/demo/README.md count the cameras.
func TestDocsCountTheDemoRightly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, demo.Config(true), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	firing := 0
	for _, w := range cfg.Watches {
		if w.Trigger.Type != "value" {
			firing++
		}
	}
	if len(cfg.Watches) != demo.Watches || len(demo.Scenes) >= len(numberWords) {
		t.Fatalf("demo.Watches is %d, the demo config has %d", demo.Watches, len(cfg.Watches))
	}
	word := func(n int) string { return numberWords[n] }
	upper := func(s string) string { return strings.ToUpper(s[:1]) + s[1:] }
	for _, c := range []struct{ file, want string }{
		{"README.md", upper(word(firing)) + " demo watches fire about 25 seconds in"},
		{"docs/install.md", "Run the built-in demo: " + word(len(demo.Scenes)) + " fake cameras"},
		{"examples/demo/README.md", word(len(demo.Scenes)) + " fake cameras built into watchglass"},
		{".goreleaser.yaml", "the demo runs " + word(len(demo.Scenes)) + " built-in fake cameras"},
	} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.file)))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(raw)), " ")
		if !strings.Contains(strings.ToLower(text), strings.ToLower(c.want)) {
			t.Errorf("%s should say %q: the demo has %d cameras and %d watches, %d of which fire", c.file, c.want, len(demo.Scenes), len(cfg.Watches), firing)
		}
	}
}
