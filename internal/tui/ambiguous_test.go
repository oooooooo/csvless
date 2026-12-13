package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/sortview"
	"github.com/oooooooo/csvless/internal/testenv"
)

// cells is how many cells the renderer gives s; under RUNEWIDTH_EASTASIAN=1
// it counts East Asian Ambiguous characters as 2, as layout.Width does.
func cells(t *testing.T, s string) int {
	t.Helper()
	w := ansi.StringWidth(s)
	if lw := layout.Width(s); lw != w {
		t.Fatalf("layout.Width(%q) = %d, renderer %d", s, lw, w)
	}
	return w
}

// TestView_BorderFitsThePaneWhenAmbiguousIsWide covers -border under
// RUNEWIDTH_EASTASIAN=1, where the box-drawing glyphs are 2 cells each:
// borderRule repeated "─" once per cell and every "│" took a cell more than
// gridWidth left for it, so the horizontal rules came out about twice as
// long as the rows and the rows ran past the right edge, where the renderer
// cut off the last columns and the right border. The border is drawn in
// ASCII instead, whose glyphs are 1 cell in every terminal.
func TestView_BorderFitsThePaneWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "aaaaaa,bbbbbb,cccccc\n111111,222222,333333\n")
	m.border = true
	m.width = 15

	lines := strings.Split(stripANSI(m.View().Content), "\n")
	grid := lines[:len(lines)-1] // the footer is not part of the grid
	want := cells(t, grid[0])
	for _, line := range grid {
		if w := cells(t, line); w != want || w > m.width {
			t.Errorf("line %q is %d cells, want %d like the top border and at most %d", line, w, want, m.width)
		}
	}
	if !strings.HasSuffix(grid[1], "|") {
		t.Errorf("header row %q lost its right border", grid[1])
	}
}

// TestView_LatinLettersLineUpWhenAmbiguousIsWide draws rows of Latin
// letters that are East Asian Ambiguous ("Æ", "ü"), one whole and one cut
// short, before two more columns under RUNEWIDTH_EASTASIAN=1, where the
// renderer, WezTerm and VTE give each of them 2 cells: every column
// boundary must sit where the top border's does, by the renderer's count,
// or the cells after the letters shift.
func TestView_LatinLettersLineUpWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "name,id,tail\nÆØÞü,1,end\n"+strings.Repeat("Ærøskøbing ", 8)+",2,end\nabc,3,end\n")
	m.border = true
	m.width = 80

	// The top border, the header, its rule, then the three data rows.
	lines := strings.Split(stripANSI(m.View().Content), "\n")
	if len(lines) < 6 {
		t.Fatalf("the view has %d lines, want the grid's 6: %q", len(lines), lines)
	}
	top, rows := lines[0], lines[1:6]
	whole, cut := lines[3], lines[4]
	want := boundaries(t, top, "+")
	if len(want) != 4 {
		t.Fatalf("top border %q has %d column boundaries, want 4 (three columns)", top, len(want))
	}
	for _, line := range rows {
		if got := boundaries(t, line, "+|"); !slices.Equal(got, want) {
			t.Errorf("line %q has column boundaries at cells %v, want %v", line, got, want)
		}
	}
	if !strings.Contains(whole, "ÆØÞü") {
		t.Errorf("row %q doesn't show its cell whole", whole)
	}
	if !strings.Contains(cut, "…") {
		t.Errorf("row %q isn't cut short", cut)
	}
}

// boundaries is the cells at which line has one of the characters of
// marks, by the renderer's count of the text before each.
func boundaries(t *testing.T, line, marks string) []int {
	t.Helper()
	var at []int
	for i, r := range line {
		if strings.ContainsRune(marks, r) {
			at = append(at, cells(t, line[:i]))
		}
	}
	return at
}

// TestView_LatinLettersFitWhenAmbiguousIsWide opens "V" on a cell of Latin
// letters that are East Asian Ambiguous and draws the footer for a file
// whose name has them, under RUNEWIDTH_EASTASIAN=1: no line may be wider
// than the pane by the renderer's count, which gives each letter 2 cells.
func TestView_LatinLettersFitWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "name\n"+strings.Repeat("ÆØÞü", 20)+"\n")
	m.width = 30
	m.handleKey(key("V"))
	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "ÆØÞü") {
		t.Fatalf("V doesn't show the cell: %q", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if !strings.ContainsAny(line, "ÆØÞü") {
			continue // the key hints: no Latin letters, out of this test
		}
		if w := cells(t, line); w > m.width {
			t.Errorf("V line %q is %d cells, wider than %d", line, w, m.width)
		}
	}

	m = newTestModel(t, "h\n1\n")
	m.filename = "Ærøskøbing-Straße-München-ÆØÞü.csv"
	footerFitsEveryWidth(t, m)
}

// TestView_SortMarkerAloneInAOneCellLabelWhenAmbiguousIsWide covers a
// sorted column whose label has 1 cell left beside the 2-cell "▲" under
// RUNEWIDTH_EASTASIAN=1. That cell can only hold Truncate's cut mark, which
// is no more of the name than the bare ellipsis markSortedColumn already
// drops, so the marker is shown alone.
func TestView_SortMarkerAloneInAOneCellLabelWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "abcdefgh,zzzz\n111,2\n")
	m.sortCol, m.sortDir = 0, sortview.Asc

	col, label, marker := m.markSortedColumn([]string{"abcdefgh", "zzzz"}, []int{3, 4})
	if col != 0 || label != "" || marker != "▲" {
		t.Errorf("markSortedColumn = (%d, %q, %q), want (0, \"\", \"▲\")", col, label, marker)
	}
}

// TestView_SortMarkerInAOneCellColumnWhenAmbiguousIsWide covers a sorted
// column 1 cell wide under RUNEWIDTH_EASTASIAN=1: "▲" and "▼" are 2 cells
// there, so markSortedColumn gave up and ascending, descending and
// unsorted looked alike. ASCII "^" and "v" fit the cell instead.
func TestView_SortMarkerInAOneCellColumnWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "abcdefgh,zzzz\n111,2\n")
	for dir, want := range map[sortview.Order]string{sortview.Asc: "^", sortview.Desc: "v"} {
		m.sortCol, m.sortDir = 0, dir
		col, label, marker := m.markSortedColumn([]string{"abcdefgh", "zzzz"}, []int{1, 4})
		if col != 0 || label != "" || marker != want {
			t.Errorf("direction %v: markSortedColumn = (%d, %q, %q), want (0, \"\", %q)", dir, col, label, marker, want)
		}
	}
}

// TestFooter_FitsEveryWidthWhenAmbiguousIsWide runs the footer that mixes
// the most fields (an unsaved marker, an error and a profile) across narrow
// widths under RUNEWIDTH_EASTASIAN=1, where a 2-cell ellipsis used to
// overflow the 1-cell slots some widths leave.
func TestFooter_FitsEveryWidthWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	m := newTestModel(t, "h\n1\n")
	m.indexingDone = true
	m.width = 120
	m.Update(m.toggleSum()())
	m.overlay.Set(0, 0, "2")
	m.dirty = true
	m.setStatus(statusError, "save failed: boom")

	footerFitsEveryWidth(t, m)
}

// footerFitsEveryWidth draws m's footer at every narrow width: none may be
// wider than its width by the renderer's count.
func footerFitsEveryWidth(t *testing.T, m *Model) {
	t.Helper()
	for width := 1; width <= 60; width++ {
		if w := cells(t, stripANSI(m.renderFooter(width))); w > width {
			t.Errorf("at width %d the footer is %d cells wide", width, w)
		}
	}
}
