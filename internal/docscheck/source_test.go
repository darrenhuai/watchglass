package docscheck

import (
	"bytes"
	"go/scanner"
	"go/token"
	"html"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The words a user reads in the program itself: alert bodies, log lines,
// errors and the text sent to Home Assistant (Go string literals in every
// package that writes them), the pages (templates, outside their
// comments) and what the page scripts and stylesheet put on screen
// (static files, outside their comments). Code comments are for whoever
// works on it and may keep theirs. Every package under internal/ counts
// unless noUserText names it, so a new one is checked from the start.
var userTextDirs = []string{"cmd/watchglass"}

// noUserText are the packages whose strings no user reads.
var noUserText = map[string]string{
	"internal/docscheck": "only tests",
	"internal/fakeclock": "a clock for tests",
}

func init() {
	entries, err := os.ReadDir(filepath.Join(root, "internal"))
	if err != nil {
		return // TestUserTextHasNoEmDash finds too few files and says so
	}
	for _, e := range entries {
		if dir := "internal/" + e.Name(); e.IsDir() && noUserText[dir] == "" {
			userTextDirs = append(userTextDirs, dir)
		}
	}
}

// dashes are the em dash and the en dash. Neither belongs in text a user
// reads: use a colon, a comma, "to" or two sentences.
const dashes = "—–"

var (
	tmplCommentRe = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// TestUserTextHasNoEmDash: no em dash or en dash in an alert body, a log
// line, an error, a page or a script's message. Use a colon, a comma, "to"
// or two sentences. Only files git tracks are read: a contributor's own
// notes or scratch files aren't the program's.
func TestUserTextHasNoEmDash(t *testing.T) {
	checked := 0
	for _, rel := range trackedFiles(t) {
		dir := rel[:max(strings.LastIndex(rel, "/"), 0)]
		if !slices.ContainsFunc(userTextDirs, func(d string) bool { return dir == d || strings.HasPrefix(dir, d+"/") }) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if os.IsNotExist(err) {
			continue // deleted in the working tree, not yet in the index
		}
		if err != nil {
			t.Fatal(err)
		}
		var lines []dashLine
		switch name := filepath.Base(rel); {
		case strings.HasSuffix(name, "_test.go"):
			continue
		case strings.HasSuffix(name, ".go"):
			lines = goTextDashes(raw)
		case strings.HasSuffix(name, ".html"):
			lines = dashLines(templateText(raw))
		case strings.HasSuffix(name, ".js"):
			lines = dashLines(scriptText(raw, true))
		case strings.HasSuffix(name, ".css"):
			lines = dashLines(scriptText(raw, false))
		default:
			continue
		}
		checked++
		for _, l := range lines {
			t.Errorf("%s:%d: em or en dash in text a user reads; use a colon, a comma, \"to\" or two sentences:\n%s", rel, l.line, l.text)
		}
	}
	if checked < 10 {
		t.Fatalf("checked %d files; the walk is looking in the wrong place", checked)
	}
}

// Every package with code is checked or says why not.
func TestUserTextDirsCoverEveryPackage(t *testing.T) {
	for _, want := range []string{"internal/health", "internal/drift", "internal/demo", "internal/runner", "internal/web", "cmd/watchglass"} {
		if !slices.Contains(userTextDirs, want) {
			t.Errorf("%s isn't checked for dashes", want)
		}
	}
	for dir := range noUserText {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); err != nil {
			t.Errorf("noUserText names %s, which isn't there: %v", dir, err)
		}
	}
}

// dashLine is a line with a dash in it, and its number.
type dashLine struct {
	line int
	text string
}

// dashLines is every line of text that has an em or en dash.
func dashLines(text []byte) []dashLine {
	var out []dashLine
	for i, l := range strings.Split(string(text), "\n") {
		if strings.ContainsAny(l, dashes) {
			out = append(out, dashLine{i + 1, strings.TrimSpace(l)})
		}
	}
	return out
}

// goTextDashes is every string in a Go file whose text, as the program
// has it, has a dash: "—" is one. A rune literal is a single
// character the code compares with ('–' for a minus sign OCR read),
// never text, and comments aren't literals.
func goTextDashes(src []byte) []dashLine {
	fset := token.NewFileSet()
	f := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(f, src, nil, 0)
	var out []dashLine
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.STRING {
			continue
		}
		text, err := strconv.Unquote(lit)
		if err != nil {
			text = lit
		}
		if strings.ContainsAny(text, dashes) {
			out = append(out, dashLine{fset.Position(pos).Line, lit})
		}
	}
}

// templateText is what a template puts on the page, line for line:
// without its comments, and with character references read ("&ndash;").
func templateText(src []byte) []byte {
	lines := strings.Split(string(blankOut(src, tmplCommentRe, htmlCommentRe)), "\n")
	for i, l := range lines {
		lines[i] = html.UnescapeString(l)
	}
	return []byte(strings.Join(lines, "\n"))
}

// markdownText is a Markdown file without its HTML comments, which GitHub
// doesn't show (sample-check lines and notes to whoever edits it).
func markdownText(src []byte) []byte {
	return blankOut(src, htmlCommentRe)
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

// scriptText blanks the comments of a script (js) or a stylesheet (// to
// the end of the line, and /* ... */), keeping newlines, and leaves quoted
// strings alone, so a "//" inside a URL string isn't taken for a comment.
// In a script a regular expression literal is skipped too: a quote in one
// (/["']/) doesn't start a string.
func scriptText(src []byte, js bool) []byte {
	out := append([]byte(nil), src...)
	blank := func(i int) {
		if out[i] != '\n' {
			out[i] = ' '
		}
	}
	// What came before a "/", to tell a regular expression from a division:
	// the last character that wasn't a space, and the word it ended.
	var prev byte
	word := ""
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
			prev, word = c, ""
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
		case c == '/' && js && startsRegexp(prev, word):
			class := false
			for i++; i < len(out) && out[i] != '\n'; i++ {
				if out[i] == '\\' {
					i++
				} else if out[i] == '[' {
					class = true
				} else if out[i] == ']' {
					class = false
				} else if out[i] == '/' && !class {
					break
				}
			}
			prev, word = '/', ""
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		default:
			if isWordByte(c) {
				if !isWordByte(prev) {
					word = ""
				}
				word += string(c)
			} else {
				word = ""
			}
			prev = c
		}
	}
	return out
}

// startsRegexp reports whether a "/" after prev (and word, when prev ends
// one) starts a regular expression rather than dividing.
func startsRegexp(prev byte, word string) bool {
	if isWordByte(prev) {
		switch word {
		case "return", "typeof", "instanceof", "in", "of", "new", "delete", "void", "throw", "case", "do", "else", "yield", "await":
			return true
		}
		return false
	}
	return prev == 0 || strings.IndexByte("(,=:[!&|?{};+-*%<>~^", prev) >= 0
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
}

// What the checks read of each kind of file, with each case that once
// failed them or got past them (the words are made up).
func TestDashChecksReadWhatUsersRead(t *testing.T) {
	const em, en = "—", "–"
	goSrc := "package x\n\n" +
		"var a = \"plain text\"\n" +
		"var b = \"still no frame \\u2014 after\" // an escape is a dash too\n" +
		"var c = `raw " + em + " text`\n" +
		"func minus(r rune) bool { return r == '" + en + "' || r == '\\u2014' } // OCR reads a minus sign as these\n" +
		"// a comment " + em + " for whoever works on it\n"
	if got := goTextDashes([]byte(goSrc)); len(got) != 2 || got[0].line != 4 || got[1].line != 5 {
		t.Errorf("Go: %v, want lines 4 and 5", got)
	}

	tmpl := "<p>plain</p>\n<input placeholder=\"0&ndash;1\">\n<p>a&mdash;b and &#8212; and &#x2013;</p>\n{{/* a comment " + em + " */}}\n<!-- a comment &ndash; -->\n"
	if got := dashLines(templateText([]byte(tmpl))); len(got) != 2 || got[0].line != 2 || got[1].line != 3 {
		t.Errorf("template: %v, want lines 2 and 3", got)
	}

	js := "var f6q = /[\"']/.test(''); // a comment " + em + " nobody reads\n" +
		"var half = a / 2; var s = '/* not a comment " + em + "';\n" +
		"if (x) return /\\/[\"]/.test(y); /* " + em + " */\n" +
		"el.textContent = 'Saved " + en + " restarting';\n" +
		"var r = /a\\/b[/]c/g; // " + em + "\n"
	if got := dashLines(scriptText([]byte(js), true)); len(got) != 2 || got[0].line != 2 || got[1].line != 4 {
		t.Errorf("script: %v, want lines 2 and 4", got)
	}
	css := ".a { grid-area: 1 / 2; } /* " + em + " */\n.b::after { content: \"" + en + "\"; }\n"
	if got := dashLines(scriptText([]byte(css), false)); len(got) != 1 || got[0].line != 2 {
		t.Errorf("stylesheet: %v, want line 2", got)
	}

	md := "Words.\n<!-- note to self " + em + " -->\n<!--\nsample-check: a " + en + "\n-->\nA dash " + en + " here.\n"
	if got := dashLines(markdownText([]byte(md))); len(got) != 1 || got[0].line != 6 {
		t.Errorf("Markdown: %v, want line 6", got)
	}

	gr := "release:\n  # a comment " + em + "\n  header: |\n    The demo runs " + em + " four cameras.\n  footer: |\n    Every commit.\n"
	if got := dashLines(releaseText(t, []byte(gr))); len(got) != 1 || got[0].line != 4 || !strings.Contains(got[0].text, "four cameras") {
		t.Errorf("release text: %v", got)
	}
	// A Markdown heading in the header is text on the release page, not a
	// YAML comment.
	gr = "release:\n  # a comment " + em + "\n  header: |\n    ## Try it " + en + " now\n\n    Words.\n"
	if got := dashLines(releaseText(t, []byte(gr))); len(got) != 1 || got[0].line != 4 || !strings.Contains(got[0].text, "Try it") {
		t.Errorf("a heading in the release header: %v", got)
	}
	// A header on one line, quoted, with the dash written as an escape.
	gr = "release:\n  draft: false\n  header: \"Try it \\u2014 now\"\n  footer: 'Every commit " + em + "'\n"
	if got := dashLines(releaseText(t, []byte(gr))); len(got) != 2 || got[0].line != 3 || got[1].line != 4 {
		t.Errorf("a quoted release header and footer: %v", got)
	}
}

func TestStripCComments(t *testing.T) {
	src := "a = \"http://x\"; // gone — here\nb = '/*'; /* gone\n— too */ c = `—`;\n"
	got := string(scriptText([]byte(src), true))
	lines := strings.Split(got, "\n")
	if len(got) != len(src) || len(lines) != 4 || strings.TrimSpace(lines[0]) != `a = "http://x";` ||
		strings.TrimSpace(lines[1]) != `b = '/*';` || strings.TrimSpace(lines[2]) != "c = `—`;" {
		t.Errorf("scriptText:\n%q", got)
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
// can't (a source archive), walkFiles(root).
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
	files, err := walkFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// walkFiles is every file under dir but .git, the copies a merge tool
// leaves (*.orig) and what a tool put there: a Python virtual environment
// (the demo's scripts run in one) and node_modules.
func walkFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if _, err := os.Stat(filepath.Join(p, "pyvenv.cfg")); err == nil || d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".orig") {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}

// In a source archive (no git), a Python virtual environment and a merge
// tool's copies aren't the repository's files.
func TestWalkFilesSkipsWhatToolsLeave(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"docs/a.md", "examples/demo/.venv/pyvenv.cfg", "examples/demo/.venv/lib/pkg/README.md",
		"examples/demo/env2/pyvenv.cfg", "examples/demo/env2/README.md", "web/node_modules/x/README.md", "docs/a.md.orig", ".git/HEAD"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x \u2014 y\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := walkFiles(dir)
	if err != nil || len(files) != 1 || files[0] != "docs/a.md" {
		t.Errorf("walkFiles = %v, %v, want only docs/a.md", files, err)
	}
}
