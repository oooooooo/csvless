package tui

import (
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestEscapedQuote_SearchAndFilterFindTheCell is issue #39: the file holds
// "a""b", the grid shows a"b, and search and filter missed it.
func TestEscapedQuote_SearchAndFilterFindTheCell(t *testing.T) {
	const content = "a,b\nz,1\nx,\"a\"\"b\"\ny,\"\"\"\"\nw,ab\n"
	open := func(opts csvindex.Options) *Model { return openQuotes(t, content, opts, false) }
	utf8 := csvindex.Options{Delimiter: ','}
	sjis := csvindex.Options{Delimiter: ',', Encoding: csvindex.EncodingShiftJIS}
	for _, opts := range []csvindex.Options{utf8, sjis} {
		for query, rows := range map[string][]string{
			`a"b`: {"x"},
			`"b`:  {"x"},
			`"`:   {"x", "y"},
			`ab`:  {"w"},
		} {
			m := open(opts)
			for i, name := range rows {
				if i == 0 {
					searchFor(t, m, query)
				} else if _, cmd := m.Update(key("n")); cmd != nil {
					runCmd(t, m, cmd)
				}
				if got := map[int]string{1: "x", 2: "y", 3: "w"}[m.row]; got != name || m.col != 1 {
					t.Errorf("/%s, match %d: cursor %d/%d, status %q; want row %s", query, i, m.row, m.col, m.statusMsg, name)
				}
			}

			m = open(opts)
			filterFor(t, m, query)
			if n := m.dataRowCount(); n != len(rows) {
				t.Errorf("&%s: %d rows, want %v", query, n, rows)
			}
		}

		// The file's own spelling isn't what the grid shows.
		m := open(opts)
		searchFor(t, m, `a""b`)
		if m.row != 0 || m.col != 0 {
			t.Errorf(`/a""b: cursor %d/%d, want it not found`, m.row, m.col)
		}
	}
}
