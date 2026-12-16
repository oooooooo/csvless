package tui

import (
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"golang.org/x/text/encoding/japanese"
)

// TestMultibyteDelimiter_SearchSortFilterAndProfileSeeTheCells is issue
// #2: with a delimiter of more than one byte, the grid showed the cells,
// but search, sort, filter and S read each row as one field.
func TestMultibyteDelimiter_SearchSortFilterAndProfileSeeTheCells(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts csvindex.Options
		raw  func(t *testing.T, content string) string
	}{
		{"、", csvindex.Options{Delimiter: '、'}, nil},
		{"界", csvindex.Options{Delimiter: '界'}, nil},
		{"🦆", csvindex.Options{Delimiter: '🦆'}, nil},
		{"、 in Shift_JIS", csvindex.Options{Delimiter: '、', Encoding: csvindex.EncodingShiftJIS},
			func(t *testing.T, content string) string {
				out, err := japanese.ShiftJIS.NewEncoder().String(content)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := string(tc.opts.Delimiter)
			content := strings.ReplaceAll("a|b\nx|2\ny|1\n", "|", d)
			if tc.raw != nil {
				content = tc.raw(t, content)
			}
			open := func() *Model { return openQuotes(t, content, tc.opts, false) }

			// The issue's "/^1$": B3 shows 1.
			m := open()
			searchFor(t, m, "^1$")
			if m.row != 1 || m.col != 1 {
				t.Errorf("/^1$: cursor %d/%d, status %q; want B3 (1/1)", m.row, m.col, m.statusMsg)
			}

			// The issue's "l" then "s": the rows go 1, 2.
			m = open()
			m.Update(key("l"))
			if _, cmd := m.Update(key("s")); cmd != nil {
				runCmd(t, m, cmd)
			}
			view := viewText(t, m)
			if m.sortCol != 1 {
				t.Fatalf("s: sorted column %d, want 1", m.sortCol)
			}
			assertLine(t, view, 1, "y", "1")
			assertLine(t, view, 2, "x", "2")

			// A filter on a cell's whole value.
			m = open()
			filterForExtended(t, m, "=2")
			assertLine(t, viewText(t, m), 1, "x", "2")
			if n := m.dataRowCount(); n != 1 {
				t.Errorf("&=2: %d rows, want 1", n)
			}

			// S on column B sums its numbers.
			m = open()
			m.Update(key("l"))
			if _, cmd := m.Update(key("S")); cmd != nil {
				runCmd(t, m, cmd)
			}
			if m.sumCol != 1 || m.sumResult.sum != 3 || m.sumResult.nonNull != 2 {
				t.Errorf("S on B: column %d, %+v; want sum 3 of 2", m.sumCol, m.sumResult)
			}
		})
	}
}
