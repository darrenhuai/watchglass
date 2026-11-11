package web

import (
	"strings"
	"testing"
)

// jsBody returns the source from the first occurrence of head to the brace
// that closes the block opened after it. It counts braces only, which is
// enough for the region editor's functions (no brace inside a string).
func jsBody(t *testing.T, js, head string) string {
	t.Helper()
	i := strings.Index(js, head)
	if i < 0 {
		t.Fatalf("app.js has no %q", head)
	}
	open := strings.Index(js[i:], "{")
	if open < 0 {
		t.Fatalf("app.js: no block after %q", head)
	}
	depth := 0
	for j := i + open; j < len(js); j++ {
		switch js[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return js[i : j+1]
			}
		}
	}
	t.Fatalf("app.js: the block after %q never closes", head)
	return ""
}

// comesBefore reports whether a occurs in s, b occurs in s, and a comes first.
func comesBefore(s, a, b string) bool {
	i, j := strings.Index(s, a), strings.Index(s, b)
	return i >= 0 && j >= 0 && i < j
}

// Ticking Use a gate on a watch without one puts a starting gate box on
// the image (syncGateUI). Nobody drew it, so until the user places it a
// press anywhere on it draws a new box (hitTest) and it shows no handles
// (paint); on master a press inside it moved it and one near a corner
// resized it, so the first drag around a code in the left third of the
// picture slid a full-height box sideways. A kept drag, an arrow key that
// moves it or the manual fields place it; a drag reverted for being too
// small, an arrow key that changes nothing, or picking the Value box and
// back, does not. Ticking Use a gate again picks a box that is still a
// placeholder. A gate from the file is never a placeholder, but a refused
// save's starting box stays one. There is no JavaScript engine here, so
// this pins where the flag is set, read and cleared; the drags themselves
// are checked in a browser.
func TestStartingGateBoxIsAPlaceholderUntilPlaced(t *testing.T) {
	b, err := readSourceLF("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	const (
		set   = "gateUnplaced = true;"
		clear = `if (box === "gate") gateUnplaced = false;`
		isPH  = `box === "gate" && gateUnplaced`
	)
	if !strings.Contains(js, "var gateUnplaced = false;") {
		t.Fatal("app.js should declare gateUnplaced, false on load (a saved gate is placed)")
	}
	if n := strings.Count(js, set); n != 2 {
		t.Errorf("gateUnplaced should be set in two places (syncGateUI's starting box, the page of a refused save), found %d", n)
	}

	sync := jsBody(t, js, "function syncGateUI()")
	if !comesBefore(sync, "f[0].value = fmt(x);", set) || !comesBefore(sync, set, `setBox("gate");`) {
		t.Errorf("syncGateUI should mark the starting box a placeholder after filling it and before selecting it:\n%s", sync)
	}

	hit := jsBody(t, js, "function hitTest(px, py, tol)")
	if !comesBefore(hit, `if (`+isPH+`) return "new";`, "g.corners") {
		t.Errorf("hitTest should answer \"new\" for the placeholder before it tests the corners or the inside:\n%s", hit)
	}

	paint := jsBody(t, js, "function paint()")
	if !comesBefore(paint, `if (`+isPH+`) return;`, "Object.keys(g.corners).forEach") {
		t.Errorf("paint should draw the placeholder without handles:\n%s", paint)
	}

	end := jsBody(t, js, "function endDrag(e, cancelled)")
	revert, kept, ok := strings.Cut(end, "} else {")
	if !ok {
		t.Fatalf("endDrag has no kept branch:\n%s", end)
	}
	if strings.Contains(revert, "gateUnplaced") {
		t.Errorf("a drag that is put back (too small, cancelled, never moved) must leave the placeholder a placeholder:\n%s", revert)
	}
	i := strings.Index(kept, "var pick")
	if i < 0 {
		t.Fatalf("endDrag has no var pick after its kept branch:\n%s", end)
	}
	kept = kept[:i]
	if !strings.Contains(kept, `if (`+isPH+`) { gateUnplaced = false; paint(); }`) {
		t.Errorf("a kept drag should place the gate box and repaint it with handles:\n%s", kept)
	}

	// An arrow key places the box only when it changed it: Left on the
	// whole-frame watch's starting box (x = 0) moves nothing.
	keys := jsBody(t, js, `canvas.addEventListener("keydown"`)
	const moved = "var moved = x !== toGrid(r.x) || y !== toGrid(r.y) || w !== toGrid(r.w) || h !== toGrid(r.h);"
	const keyClear = `if (box === "gate" && moved) gateUnplaced = false;`
	if !comesBefore(keys, moved, keyClear) || !comesBefore(keys, keyClear, "setRegion(x, y, w, h);") {
		t.Errorf("an arrow key that moves or resizes the gate box should place it, one that changes nothing should not:\n%s", keys)
	}
	if strings.Contains(keys, clear) {
		t.Errorf("an arrow key must not place the gate box without checking that it moved:\n%s", keys)
	}

	manual := jsBody(t, js, "function applyManualFields()")
	if !comesBefore(manual, `if (msgs.join("")) return;`, clear) || !comesBefore(manual, clear, "setRegion(") {
		t.Errorf("a valid entry in the manual fields should place the gate box (a refused one should not):\n%s", manual)
	}

	// Picking the other box and back changes nothing about the placeholder.
	if strings.Contains(jsBody(t, js, "function setBox(b)"), "gateUnplaced") {
		t.Error("setBox must not touch gateUnplaced: picking the Value box and back keeps the placeholder")
	}

	// Unticking and ticking again keeps a placeholder one, and picks it so
	// the first drag still draws the gate box.
	tick := jsBody(t, js, `gateOn.addEventListener("change"`)
	if !comesBefore(tick, "syncGateUI();", `if (gateUnplaced) setBox("gate");`) {
		t.Errorf("ticking Use a gate again should pick a gate box that is still a placeholder:\n%s", tick)
	}

	// A refused save re-renders the posted gate box, which would load as
	// placed. The submit notes a placeholder in session storage; the page
	// that answers that submit with an error takes it back, and every
	// other load drops it.
	i = strings.Index(js, `var PLACEHOLDER_KEY = "`)
	if i < 0 {
		t.Fatal("app.js should name the session storage key for a refused save's placeholder")
	}
	submit := jsBody(t, js[i:], `form.addEventListener("submit"`)
	if !strings.Contains(submit, "if (gated() && gateUnplaced) sessionStorage.setItem(PLACEHOLDER_KEY,") ||
		!strings.Contains(submit, "else sessionStorage.removeItem(PLACEHOLDER_KEY);") {
		t.Errorf("a submit should note a placeholder gate box and drop an older note otherwise:\n%s", submit)
	}
	i = strings.Index(js, "\n  resyncFromForm();\n")
	if i < 0 {
		t.Fatal("app.js should call resyncFromForm on load")
	}
	restore := jsBody(t, js[i:], "(function () {")
	for _, want := range []string{
		"sessionStorage.removeItem(PLACEHOLDER_KEY);",
		"if (!note || !formErrors || !gated()) return;",
		"if (note.to !== form.action || note.at !== gateGrid()) return;",
	} {
		if !strings.Contains(restore, want) {
			t.Errorf("the page after a save should keep the placeholder only when that save was refused (%q):\n%s", want, restore)
		}
	}
	if !comesBefore(restore, "sessionStorage.removeItem(PLACEHOLDER_KEY);", "if (!note") ||
		!comesBefore(restore, "note.at !== gateGrid()) return;", set) || !comesBefore(restore, set, `setBox("gate");`) {
		t.Errorf("the page should drop the note first and mark the placeholder only after every check:\n%s", restore)
	}

	if n := strings.Count(js, "gateUnplaced = false;"); n != 4 {
		t.Errorf("gateUnplaced should be false on load and cleared only by a kept drag, an arrow key that moved it and the manual fields; found %d", n)
	}
}
