package tui

import (
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestRowEndingInCR_SearchSortFilterAndProfileSeeTheCells is issue #18:
// the grid doesn't show the CR a row's content ends in, but search, sort,
// filter and S read it as part of the last cell.
func TestRowEndingInCR_SearchSortFilterAndProfileSeeTheCells(t *testing.T) {
	const content = "a,b\nx,\"10\"\r\r\ny,\"9\"\r"
	open := func() *Model { return openQuotes(t, content, csvindex.Options{Delimiter: ','}, false) }

	m := open()
	searchFor(t, m, "^9$")
	if m.row != 1 || m.col != 1 {
		t.Errorf("/^9$: cursor %d/%d, status %q; want B3 (1/1)", m.row, m.col, m.statusMsg)
	}

	m = open()
	m.Update(key("l"))
	if _, cmd := m.Update(key("s")); cmd != nil {
		runCmd(t, m, cmd)
	}
	if m.sortCol != 1 {
		t.Fatalf("s: sorted column %d, want 1", m.sortCol)
	}
	view := viewText(t, m)
	assertLine(t, view, 1, "y", "9")
	assertLine(t, view, 2, "x", "10")

	m = open()
	filterForExtended(t, m, "=10")
	assertLine(t, viewText(t, m), 1, "x", "10")
	if n := m.dataRowCount(); n != 1 {
		t.Errorf("&=10: %d rows, want 1", n)
	}

	m = open()
	m.Update(key("l"))
	if _, cmd := m.Update(key("S")); cmd != nil {
		runCmd(t, m, cmd)
	}
	if m.sumCol != 1 || m.sumResult.sum != 19 || m.sumResult.nonNull != 2 {
		t.Errorf("S on B: column %d, %+v; want sum 19 of 2", m.sumCol, m.sumResult)
	}
}
