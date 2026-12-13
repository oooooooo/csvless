package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/layout"
)

// questionLines are the last two lines of the screen, where a save
// question goes, with styling left out.
func questionLines(t *testing.T, m *Model) (reason, keys string) {
	t.Helper()
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) < 2 {
		t.Fatalf("the screen has %d lines", len(lines))
	}
	for _, l := range lines[len(lines)-2:] {
		if w := layout.Width(stripANSI(l)); w > m.width {
			t.Errorf("a question line is %d wide at width %d: %q", w, m.width, l)
		}
	}
	return stripANSI(lines[len(lines)-2]), stripANSI(lines[len(lines)-1])
}

// openIn opens path, made with a header and one row, from a fresh working
// directory, at width 80.
func openIn(t *testing.T, path string) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, path)
	m.width = 80
	return m
}

// TestQuestion_LongPathKeepsItsFileName covers a path longer than the
// line: its start gives way, so the file name the answer is about stays.
func TestQuestion_LongPathKeepsItsFileName(t *testing.T) {
	long := filepath.Join(strings.Repeat("a-very-long-directory-name/", 4), "sales-2026.csv")
	m := openIn(t, long)
	replaceFile(t, long, "h\nOUTSIDE\n")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	m.handleKey(key("w"))
	reason, keys := questionLines(t, m)
	if !strings.HasPrefix(reason, "changed on disk: ") || !strings.HasSuffix(strings.TrimRight(reason, " "), "sales-2026.csv") {
		t.Errorf("reason line = %q, want the reason and the file name kept", reason)
	}
	if !strings.Contains(keys, "other: cancel") {
		t.Errorf("keys line = %q, want the keys whole", keys)
	}
}

// TestQuestion_ScreenKeepsItsHeightAndTheCursorRow covers the screen
// while a question takes two lines: it must stay exactly the terminal's
// height (one more line would scroll the header away), and the row the
// cursor is on must stay on screen, though the grid has a row fewer.
func TestQuestion_ScreenKeepsItsHeightAndTheCursorRow(t *testing.T) {
	for name, quit := range map[string]bool{"w": false, "q, then w": true} {
		t.Run(name, func(t *testing.T) { questionKeepsTheCursorRow(t, quit) })
	}
}

func questionKeepsTheCursorRow(t *testing.T, quit bool) {
	t.Chdir(t.TempDir())
	var b strings.Builder
	b.WriteString("h\n")
	for i := range 20 {
		b.WriteString("row" + string(rune('A'+i)) + "\n")
	}
	if err := os.WriteFile("test.csv", []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	m.width, m.height = 80, 10
	last := m.visibleDataRows() - 1
	for range last {
		m.handleKey(key("j"))
	}
	cursorText := "row" + string(rune('A'+last))
	replaceFile(t, "test.csv", "h\nOUTSIDE\n")
	editAndAutosave(t, m, last, 0, cursorText, "EDIT")
	if quit {
		m.handleKey(key("q"))
	}
	m.handleKey(key("w"))
	if m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	frame := m.View().Content
	if n := len(strings.Split(frame, "\n")); n != m.height {
		t.Errorf("the screen is %d lines, want %d", n, m.height)
	}
	if !strings.Contains(stripANSI(frame), "EDIT") {
		t.Errorf("the cursor's row is off screen while the question is open:\n%s", frame)
	}
	before := m.viewportTop
	m.handleKey(key("x"))
	if m.viewportTop != before || before != 0 {
		t.Errorf("the grid's first row moved from 0 to %d (and %d after the question); the question should give its row back", before, m.viewportTop)
	}
	frame = m.View().Content
	if n := len(strings.Split(frame, "\n")); n != m.height {
		t.Errorf("after the question, the screen is %d lines, want %d", n, m.height)
	}
	if !strings.Contains(stripANSI(frame), "EDIT") {
		t.Errorf("the cursor's row is off screen after the question:\n%s", frame)
	}
}

// TestQuestion_OverwriteQuestionKeepsTheScreen is the save prompt's
// question, with and without -border: the screen stays the terminal's
// height and the cursor's row stays on screen.
func TestQuestion_OverwriteQuestionKeepsTheScreen(t *testing.T) {
	for _, border := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "border"}[border], func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("out.csv", []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			b.WriteString("h\n")
			for i := range 20 {
				b.WriteString("row" + string(rune('A'+i)) + "\n")
			}
			m := newTestStdinModel(t, b.String())
			m.border = border
			m.width, m.height = 80, 12
			last := m.visibleDataRows() - 1
			for range last {
				m.handleKey(key("j"))
			}
			if saveVia(m, "out.csv"); m.mode != modeConfirmOverwrite {
				t.Fatalf("mode = %v, want the overwrite question", m.mode)
			}
			frame := m.View().Content
			if n := len(strings.Split(frame, "\n")); n != m.height {
				t.Errorf("the screen is %d lines, want %d", n, m.height)
			}
			if want := "row" + string(rune('A'+last)); !strings.Contains(stripANSI(frame), want) {
				t.Errorf("the cursor's row %s is off screen:\n%s", want, frame)
			}
		})
	}
}

// TestQuestion_TinyScreenKeepsItsHeight covers a terminal too low for a
// second footer line: the screen must still be exactly as tall as with
// no question, the terminal's height where that fits, or the header
// scrolls away. (-border below its minimum height of 6 overflows with no
// question too; that is outside this test.)
func TestQuestion_TinyScreenKeepsItsHeight(t *testing.T) {
	for _, border := range []bool{false, true} {
		for height := 3; height <= 7; height++ {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("out.csv", []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			m := newTestStdinModel(t, "h\na\nb\nc\n")
			m.border = border
			m.width, m.height = 80, height
			want := len(strings.Split(m.View().Content, "\n"))
			if saveVia(m, "out.csv"); m.mode != modeConfirmOverwrite {
				t.Fatalf("mode = %v, want the overwrite question", m.mode)
			}
			frame := m.View().Content
			if n := len(strings.Split(frame, "\n")); n != want {
				t.Errorf("border=%v height=%d: the screen is %d lines, want %d as with no question", border, height, n, want)
			}
			if !strings.Contains(stripANSI(frame), "out.csv") || !strings.Contains(stripANSI(frame), "y: overwrite") {
				t.Errorf("border=%v height=%d: the question lost its file or keys:\n%s", border, height, stripANSI(frame))
			}
		}
	}
}

// TestQuestion_TinyScreenKeepsTheKeysAndFileName covers the one-line
// form on a screen too low for two: the line was cut at its end, so a
// long path pushed out the keys and the file name with them.
func TestQuestion_TinyScreenKeepsTheKeysAndFileName(t *testing.T) {
	t.Chdir(t.TempDir())
	long := filepath.Join(strings.Repeat("a-very-long-directory-name/", 4), "sales-2026.csv")
	if err := os.MkdirAll(filepath.Dir(long), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(long, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestStdinModel(t, "h\na\n")
	m.width, m.height = 80, 3
	if saveVia(m, long); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if m.footerLines() != 1 {
		t.Fatalf("setup: the footer has %d lines, want the one-line form", m.footerLines())
	}
	lines := strings.Split(m.View().Content, "\n")
	last := stripANSI(lines[len(lines)-1])
	if w := layout.Width(last); w > m.width {
		t.Errorf("the line is %d wide at width %d", w, m.width)
	}
	for _, want := range []string{"sales-2026.csv", "y: overwrite", "other: cancel"} {
		if !strings.Contains(last, want) {
			t.Errorf("line = %q, want %q kept", last, want)
		}
	}
}
