package tui

import (
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestSave_KeepsALeadingBOMTyped: a U+FEFF typed at the start of a file's
// first cell was taken for the file's byte order mark the next time, and
// was gone from the cell.
func TestSave_KeepsALeadingBOMTyped(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		row           int
		want          string
	}{
		{"UTF-8", "a,b\n1,2\n", 0, "\"\ufeffx\",b\n1,2\n"},
		{"UTF-8 of one column", "a\n1\n", 0, "\"\ufeffx\"\n1\n"},
		{"UTF-8 with a BOM", "\ufeffa,b\n1,2\n", 0, "\ufeff\"\ufeffx\",b\n1,2\n"},
		{"another row", "a,b\n1,2\n", 1, "a,b\n\ufeffx,2\n"},
		{"UTF-16", "\xff\xfea\x00,\x00b\x00\n\x00", 0, "\xff\xfe\"\x00\xff\xfex\x00\"\x00,\x00b\x00\n\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openBytes(t, tc.content, csvindex.EncodingAuto)
			original, _ := m.cellValue(tc.row, 0)
			editAndAutosave(t, m, tc.row, 0, original, "\ufeffx")
			if got := readFile(t, "t.csv"); got != tc.want {
				t.Errorf("saved %q, want %q", got, tc.want)
			}
			again := openWithOptions(t, "t.csv", csvindex.Options{}, true)
			if got, _ := again.cellValue(tc.row, 0); got != "\ufeffx" {
				t.Errorf("reopened as %q, want %q", got, "\ufeffx")
			}
		})
	}
}
