package docscheck

import (
	"bytes"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The words a user reads in the program itself: alert bodies, log lines,
// errors and the text sent to Home Assistant (Go string literals in every
// package that writes them), the pages (templates, outside their
// comments) and what the page scripts and stylesheet put on screen
// (static files, outside their comments). Code comments are for whoever
// works on it and may keep theirs.
var userTextDirs = []string{
	"cmd/watchglass",
	"internal/config",
	"internal/hass",
	"internal/history",
	"internal/notify",
	"internal/ocr",
	"internal/runner",
	"internal/source",
	"internal/supervisor",
	"internal/trigger",
	"internal/web",
}

// dashes are the em dash and the en dash. Neither belongs in text a user
// reads: use a colon, a comma, "to" or two sentences.
const dashes = "\u2014\u2013"

var (
	tmplCommentRe = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// TestUserTextHasNoEmDash: no em dash or en dash in an alert body, a log
// line, an error, a page or a script's message. Use a colon, a comma, "to"
// or two sentences.
func TestUserTextHasNoEmDash(t *testing.T) {
	checked := 0
	report := func(rel string, line int, text string) {
		t.Errorf("%s:%d: em or en dash in text a user reads; use a colon, a comma, \"to\" or two sentences:\n%s", rel, line, text)
	}
	for _, dir := range userTextDirs {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			name := d.Name()
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			switch {
			case strings.HasSuffix(name, "_test.go"):
				return nil
			case strings.HasSuffix(name, ".go"):
				checked++
				for _, lit := range goStringLiterals(raw) {
					if strings.ContainsAny(lit.text, dashes) {
						report(rel, lit.line, lit.text)
					}
				}
			case strings.HasSuffix(name, ".html"):
				checked++
				eachLineWithEmDash(rel, blankOut(raw, tmplCommentRe, htmlCommentRe), report)
			case strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css"):
				checked++
				eachLineWithEmDash(rel, stripCComments(raw), report)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked < 10 {
		t.Fatalf("checked %d files; the walk is looking in the wrong place", checked)
	}
}

// eachLineWithEmDash reports every line of src that has an em or en dash.
func eachLineWithEmDash(rel string, src []byte, report func(string, int, string)) {
	for i, l := range strings.Split(string(src), "\n") {
		if strings.ContainsAny(l, dashes) {
			report(rel, i+1, strings.TrimSpace(l))
		}
	}
}

type literal struct {
	line int
	text string
}

// goStringLiterals is every string and rune literal in a Go file, with
// the line it starts on. Comments are not literals.
func goStringLiterals(src []byte) []literal {
	fset := token.NewFileSet()
	f := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(f, src, nil, 0)
	var out []literal
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok == token.STRING || tok == token.CHAR {
			out = append(out, literal{fset.Position(pos).Line, lit})
		}
	}
}

// blankOut replaces what each pattern matches with spaces, keeping its
// newlines, so line numbers still match the file.
func blankOut(src []byte, res ...*regexp.Regexp) []byte {
	out := append([]byte(nil), src...)
	for _, re := range res {
		out = re.ReplaceAllFunc(out, func(m []byte) []byte {
			b := bytes.Repeat([]byte(" "), len(m))
			for i, c := range m {
				if c == '\n' {
					b[i] = '\n'
				}
			}
			return b
		})
	}
	return out
}

// stripCComments blanks the comments of a script or a stylesheet (// to
// the end of the line, and /* ... */), keeping newlines, and leaves
// quoted strings alone, so a "//" inside a URL string isn't taken for a
// comment.
func stripCComments(src []byte) []byte {
	out := append([]byte(nil), src...)
	blank := func(i int) {
		if out[i] != '\n' {
			out[i] = ' '
		}
	}
	for i := 0; i < len(out); i++ {
		switch c := out[i]; {
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(out) && out[i] != c; i++ {
				if out[i] == '\\' {
					i++
				} else if out[i] == '\n' && c != '`' {
					break
				}
			}
		case c == '/' && i+1 < len(out) && out[i+1] == '/':
			for ; i < len(out) && out[i] != '\n'; i++ {
				blank(i)
			}
		case c == '/' && i+1 < len(out) && out[i+1] == '*':
			end := bytes.Index(out[i+2:], []byte("*/"))
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				blank(i)
			}
			i--
		}
	}
	return out
}

func TestStripCComments(t *testing.T) {
	src := "a = \"http://x\"; // gone — here\nb = '/*'; /* gone\n— too */ c = `—`;\n"
	got := string(stripCComments([]byte(src)))
	lines := strings.Split(got, "\n")
	if len(got) != len(src) || len(lines) != 4 || strings.TrimSpace(lines[0]) != `a = "http://x";` ||
		strings.TrimSpace(lines[1]) != `b = '/*';` || strings.TrimSpace(lines[2]) != "c = `—`;" {
		t.Errorf("stripCComments:\n%q", got)
	}
}

// TestNoMergeConflictMarkers: no tracked text file has a line that starts
// a merge conflict's ours or theirs side. A conflict left in a template
// still builds, so nothing else would notice it.
func TestNoMergeConflictMarkers(t *testing.T) {
	files := trackedFiles(t)
	if len(files) < 50 {
		t.Fatalf("found %d files; the listing is looking in the wrong place", len(files))
	}
	for _, rel := range files {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if os.IsNotExist(err) {
				continue // deleted in the working tree, not yet in the index
			}
			t.Fatal(err)
		}
		if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
			continue // binary
		}
		for i, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, "<<<<<<< ") || strings.HasPrefix(l, ">>>>>>> ") {
				t.Errorf("%s:%d: a merge conflict marker was left in:\n%s", rel, i+1, l)
			}
		}
	}
}

// trackedFiles is the repository's files as git lists them, or, where git
// can't (a source archive), every file under the root but .git and the
// copies a merge tool leaves (*.orig).
func trackedFiles(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		return files
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".orig") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
