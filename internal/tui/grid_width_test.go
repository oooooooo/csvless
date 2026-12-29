package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/sortview"
	"github.com/oooooooo/csvless/internal/testenv"
)

// TestView_NoLineWiderThanTheScreen draws the grid at every width. A
// column alone on the screen and 1 or 2 cells too wide for it was not cut,
// so the screen's edge took the end of its values, and -border's right
// side, without a "…" (#7).
func TestView_NoLineWiderThanTheScreen(t *testing.T) { sweepGridWidths(t) }

// TestView_NoLineWiderThanTheScreenWide is the sweep with ambiguous
// characters ("…", "▲") two cells wide.
func TestView_NoLineWiderThanTheScreenWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	sweepGridWidths(t)
}

func sweepGridWidths(t *testing.T) {
	long := strings.Repeat("1234567890", 6)
	for name, content := range map[string]string{
		"one short column": "h\nEDIT\n",
		"one long column":  "heading\n" + long + "\n",
		"full-width":       "見出し\n漢字の値\n",
		"emoji":            "h\n\U0001F468\u200D\U0001F469\u200D\U0001F467\U0001F468\u200D\U0001F469\u200D\U0001F467\n",
		"three columns":    "id,address,note\n1," + long + ",abc\n2,short,\n",
		"many columns":     strings.Repeat("ab,", 30) + "z\n" + strings.Repeat("cd,", 30) + "9\n",
	} {
		for _, border := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/border=%v", name, border), func(t *testing.T) {
				m := newTestModel(t, content)
				m.border = border
				checkGridWidths(t, m)
			})
		}
	}
}

// checkGridWidths draws m at every width, with the cursor on the first
// column and the last, and sorted up and down, and checks every line.
func checkGridWidths(t *testing.T, m *Model) {
	t.Helper()
	for i, keys := range []string{"0", "$", "s", "s"} {
		if _, cmd := m.handleKey(key(keys)); cmd != nil {
			runCmd(t, m, cmd)
		}
		if want := [...]sortview.Order{sortview.None, sortview.None, sortview.Asc, sortview.Desc}[i]; m.sortDir != want {
			t.Fatalf("after %q (key %d): sorted %v, want %v", keys, i, m.sortDir, want)
		}
		for width := 1; width <= 160; width++ {
			resize(m, width, 9)
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) != 9 {
				t.Fatalf("after %q at width %d: %d lines, want 9", keys, width, len(lines))
			}
			for i, l := range lines {
				if w := ansi.GraphemeWidth.StringWidth(l); w > width {
					t.Fatalf("after %q at width %d: line %d is %d wide: %q", keys, width, i, w, stripANSI(l))
				}
			}
		}
	}
}

// TestView_NoLineWiderThanTheScreenXlsx: numbers lined up on their decimal
// point need a column wider than any one of them.
func TestView_NoLineWiderThanTheScreenXlsx(t *testing.T) {
	for _, border := range []bool{false, true} {
		m := newTestWorkbookModel(t, map[string][][]string{
			"S": {{"n", "m"}, {"123456789012345", "1.5"}, {"0.123456789012345", "22"}},
		}, []string{"S"})
		m.border = border
		checkGridWidths(t, m)
	}
}

// TestView_AValueCutByOneCellSaysSo is the value of #7 that read as a
// shorter one.
func TestView_AValueCutByOneCellSaysSo(t *testing.T) {
	value := strings.Repeat("1234567890", 4)
	m := newTestModel(t, "address\n"+value+"\n")
	for _, width := range []int{38, 39} {
		resize(m, width, 6)
		want := value[:width-layout.Width("…")] + "…"
		if got := strings.Split(stripANSI(m.View().Content), "\n")[1]; got != want {
			t.Errorf("at width %d the row is %q, want %q", width, got, want)
		}
	}
}

// TestView_NoBorderWithoutRoomForACell: the border's two sides leave
// nothing of a screen of 2 cells.
func TestView_NoBorderWithoutRoomForACell(t *testing.T) {
	m := newTestModel(t, "h\nx\n")
	m.border = true
	for width, want := range map[int]string{1: "h", 2: "h", 3: borderSet.topLeft + borderSet.horizontal + borderSet.topRight} {
		resize(m, width, 8)
		if got := strings.TrimRight(strings.Split(stripANSI(m.View().Content), "\n")[0], " "); got != want {
			t.Errorf("at width %d the first line is %q, want %q", width, got, want)
		}
	}
}

// TestView_PromptCursorOnItsLine: the prompt's cursor is on the last line
// at the widths where the border goes and comes back.
func TestView_PromptCursorOnItsLine(t *testing.T) {
	m := newTestModel(t, "h\nx\n")
	m.border = true
	m.handleKey(key("/"))
	for _, width := range []int{4, 3, 2, 1, 2, 3} {
		resize(m, width, 8)
		v := m.View()
		if lines := strings.Count(v.Content, "\n") + 1; lines != 8 || v.Cursor == nil || v.Cursor.Y != 7 {
			t.Errorf("at width %d: %d lines, cursor %+v, want it on line 7 of 8", width, lines, v.Cursor)
		}
	}
}
