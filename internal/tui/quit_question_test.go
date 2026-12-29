package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// TestQuitQuestion_EveryWidthKeepsTheKeys sweeps the question "q" asks
// about unsaved edits over terminal sizes: below 76 columns it was cut at
// its end, and lost what the keys do (#8). The count goes before they do.
func TestQuitQuestion_EveryWidthKeepsTheKeys(t *testing.T) { sweepQuitQuestion(t) }

// TestQuitQuestion_EveryWidthKeepsTheKeysWide is the sweep with ambiguous
// characters ("—", "…") two cells wide.
func TestQuitQuestion_EveryWidthKeepsTheKeysWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	sweepQuitQuestion(t)
}

func sweepQuitQuestion(t *testing.T) {
	const rows = 1234
	for _, edits := range []int{1, rows} {
		// Written out here rather than taken from the code that makes them,
		// longest first.
		forms := []string{
			fmt.Sprintf("%d unsaved edit(s) — y: quit without saving, w: save and quit, other: cancel", edits),
			fmt.Sprintf("%d unsaved edit(s) — quit? y: discard, w: save, other: cancel", edits),
			"quit? y: discard, w: save, other: cancel",
			"y: discard, w: save, other: cancel",
		}
		for _, border := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/border=%v", edits, border), func(t *testing.T) {
				m := newTestStdinModel(t, "h\n"+strings.Repeat("a\n", rows))
				m.border = border
				for row := range edits {
					edit(m, row, 0, "a", "EDIT")
				}
				for height := 1; height <= 9; height++ {
					for width := 1; width <= 160; width++ {
						resize(m, width, height)
						before := len(strings.Split(m.View().Content, "\n"))
						m.handleKey(key("q"))
						if m.mode != modeConfirmQuit {
							t.Fatalf("q asked nothing (mode %v): %s", m.mode, m.statusMsg)
						}
						lines := strings.Split(m.View().Content, "\n")
						last := lines[len(lines)-1]
						m.handleKey(key("x")) // cancels

						want := layout.Truncate(forms[len(forms)-1], width)
						for _, form := range forms {
							if layout.Width(form) <= width {
								want = form
								break
							}
						}
						if got := strings.TrimRight(stripANSI(last), " "); got != strings.TrimRight(want, " ") {
							t.Fatalf("%dx%d: %q, want %q", width, height, got, want)
						}
						if w := ansi.StringWidth(last); w > width {
							t.Fatalf("%dx%d: the question is %d wide", width, height, w)
						}
						if len(lines) != before {
							t.Fatalf("%dx%d: the screen is %d lines, want %d as with no question", width, height, len(lines), before)
						}
					}
				}
			})
		}
	}
}
