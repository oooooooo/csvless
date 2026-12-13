package tui

import (
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestSave_RowOfOneEmptyCellIsKept is a cell of a row of one cell that
// the editor `v` opened comes back from as "", then autosaved. The row was written as no bytes, so a
// last row with no line ending vanished from the file, and an empty line
// is one Go's encoding/csv and pandas skip. It is written `""`, as
// Python's csv and Rust's csv write a record of one empty field, and
// reopening the file shows the row with its cell empty. A row of two
// cells needs no quotes: ",y" is two cells.
func TestSave_RowOfOneEmptyCellIsKept(t *testing.T) {
	sjis := csvindex.Options{Encoding: csvindex.EncodingShiftJIS}
	cases := []struct {
		name       string
		opts       csvindex.Options
		noHeader   bool
		orig       string
		row, col   int
		before     string
		via        string // a first edit, saved, before the one to ""
		want       string
		wantRows   int
		wantOthers map[[2]int]string
	}{
		{"last row with no line ending", csvindex.Options{}, false, "name\nabc", 0, 0, "abc", "", "name\n\"\"", 1, nil},
		{"last row with a line ending", csvindex.Options{}, false, "name\nabc\n", 0, 0, "abc", "", "name\n\"\"\n", 1, nil},
		{"middle row", csvindex.Options{}, false, "name\nabc\ndef", 0, 0, "abc", "", "name\n\"\"\ndef", 2, map[[2]int]string{{1, 0}: "def"}},
		{"CRLF, last row with no line ending", csvindex.Options{}, false, "name\r\nabc\r\ndef", 1, 0, "def", "", "name\r\nabc\r\n\"\"", 2, map[[2]int]string{{0, 0}: "abc"}},
		{"CRLF, last row with a line ending", csvindex.Options{}, false, "name\r\nabc\r\n", 0, 0, "abc", "", "name\r\n\"\"\r\n", 1, nil},
		{"-header=false, the only row", csvindex.Options{}, true, "abc", 0, 0, "abc", "", "\"\"", 1, nil},
		{"a row shorter than the header", csvindex.Options{Delimiter: ','}, false, "a,b\nx\n", 0, 0, "x", "", "a,b\n\"\"\n", 1, nil},
		{"Shift_JIS, spliced", sjis, false, "name\n\x82\xa0", 0, 0, "あ", "", "name\n\"\"", 1, nil},
		{"Shift_JIS, a row shorter than the header", csvindex.Options{Delimiter: ',', Encoding: csvindex.EncodingShiftJIS}, false, "a,b\n\x82\xa0\n", 0, 0, "あ", "", "a,b\n\"\"\n", 1, nil},
		{"Shift_JIS, a whole row", csvindex.Options{Delimiter: '😀', Encoding: csvindex.EncodingShiftJIS}, false, "h\n\xfa\x40\n\x82\xa0", 1, 0, "あ", "", "h\n\xfa\x40\n\"\"", 2, map[[2]int]string{{0, 0}: "ⅰ"}},
		{"Shift_JIS, an empty line filled then emptied", sjis, false, "name\n\n\x82\xa0\n", 0, 0, "", "z", "name\n\"\"\n\x82\xa0\n", 2, map[[2]int]string{{1, 0}: "あ"}},
		{"two cells", csvindex.Options{}, false, "a,b\nx,y", 0, 0, "x", "", "a,b\n,y", 1, map[[2]int]string{{0, 1}: "y"}},
		{"two cells, both empty", csvindex.Options{}, false, "a,b\n,x", 0, 1, "x", "", "a,b\n,", 1, map[[2]int]string{{0, 0}: ""}},
		{"Shift_JIS, two cells", sjis, false, "a,b\n\x82\xa0,y", 0, 0, "あ", "", "a,b\n,y", 1, map[[2]int]string{{0, 1}: "y"}},
		{"Shift_JIS, two cells, both empty", sjis, false, "a,b\n,\x82\xa0", 0, 1, "あ", "", "a,b\n,", 1, map[[2]int]string{{0, 0}: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", tc.orig)
			m := openWithOptions(t, "t.csv", tc.opts, tc.noHeader)
			before := tc.before
			if tc.via != "" {
				editAndAutosave(t, m, tc.row, tc.col, before, tc.via)
				before = tc.via
			}
			if v, ok := m.cellValue(tc.row, tc.col); !ok || v != before {
				t.Fatalf("before the edit, the cell is %q, %v; want %q", v, ok, before)
			}
			editAndAutosave(t, m, tc.row, tc.col, before, "")
			if got := readFile(t, "t.csv"); got != tc.want {
				t.Fatalf("status %q\n got %q\nwant %q", m.statusMsg, got, tc.want)
			}
			if m.dirty {
				t.Errorf("the edit is still unsaved: %s", m.statusMsg)
			}
			reopened := openWithOptions(t, "t.csv", tc.opts, tc.noHeader)
			if n := reopened.dataRowCount(); n != tc.wantRows {
				t.Errorf("reopened, %d data rows, want %d", n, tc.wantRows)
			}
			if v, ok := reopened.cellValue(tc.row, tc.col); !ok || v != "" {
				t.Errorf("reopened, the cell is %q, %v; want it empty", v, ok)
			}
			for at, want := range tc.wantOthers {
				if v, ok := reopened.cellValue(at[0], at[1]); !ok || v != want {
					t.Errorf("reopened, cell %v is %q, %v; want %q", at, v, ok, want)
				}
			}
		})
	}
}

// TestSave_RowOfOneEmptyCellWithAQuoteDelimiter is `-d '"'`, a delimiter
// encoding/csv refuses, on an empty line of a file without a header. The
// line reads as a row with no cells, so filling it is the first edit
// to reach the writer, which refuses the delimiter; emptying it again
// must be refused the same way, not written as `""`, which no reader
// with that delimiter can read back.
func TestSave_RowOfOneEmptyCellWithAQuoteDelimiter(t *testing.T) {
	for name, enc := range map[string]csvindex.Encoding{"UTF-8": csvindex.EncodingUTF8, "Shift_JIS": csvindex.EncodingShiftJIS} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			const orig = "\n"
			writeSJIS(t, "t.csv", orig)
			m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: '"', Encoding: enc}, true)
			for _, value := range []string{"z", ""} {
				before, _ := m.cellValue(0, 0)
				if cmd := edit(m, 0, 0, before, value); cmd != nil {
					runCmd(t, m, cmd)
				}
				if got := readFile(t, "t.csv"); got != orig || !m.dirty {
					t.Fatalf("after the edit to %q: status %q, dirty %v\n got %q\nwant the file as it was", value, m.statusMsg, m.dirty, got)
				}
			}
		})
	}
}
