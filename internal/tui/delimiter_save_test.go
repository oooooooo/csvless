package tui

import (
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestSave_ReopensWithTheSameDelimiter: a value with another delimiter in
// it, saved without quotes, had a small file detected as separated by that
// one the next time, and its rows split at the wrong places.
func TestSave_ReopensWithTheSameDelimiter(t *testing.T) {
	utf16LE := func(s string) string {
		var b strings.Builder
		b.WriteString("\xff\xfe")
		for _, c := range []byte(s) {
			b.Write([]byte{c, 0})
		}
		return b.String()
	}
	long := strings.Repeat("x", 9<<20) // more than half of what is looked at
	for _, tc := range []struct {
		name, content string
		row, col      int
		value, want   string
	}{
		{"one column, semicolons", "a\nb\nc\n", 1, 0, "x;y;z", "a\n\"x;y;z\"\nc\n"},
		{"one column, a pipe", "a\nb\n", 0, 0, "x|y", "\"x|y\"\nb\n"},
		{"one column, a tab", "a\nb\n", 0, 0, "x\ty", "\"x\ty\"\nb\n"},
		{"one cell", "a\n", 0, 0, "x;y;z", "\"x;y;z\"\n"},
		{"two columns", "a,b\n1,2\n", 1, 0, "x;y;z;w;v", "a,b\n\"x;y;z;w;v\",2\n"},
		{"semicolons with commas typed", "a;b\n1;2\n", 1, 1, "1,2,3,4,5", "a;b\n1;\"1,2,3,4,5\"\n"},
		{"a new column", "a,b\n1\n", 1, 1, "x;y;z;w;v", "a,b\n1,\"x;y;z;w;v\"\n"},
		{"Shift_JIS", "\x93\xfa\nb\n", 1, 0, "x;y;z", "\x93\xfa\n\"x;y;z\"\n"},
		{"UTF-16", utf16LE("a\nb\n"), 1, 0, "x;y;z", utf16LE("a\n\"x;y;z\"\n")},
		{"UTF-16 with a long first row", utf16LE(long + ";1\na;2\nb;3\n"), 1, 0, "1,2,3,4,5,6,7,8,9,10,11", utf16LE(long + ";1\n\"1,2,3,4,5,6,7,8,9,10,11\";2\nb;3\n")},
		// Detected right as it is: no quotes that weren't needed.
		{"a tab file with text", "a\tb\n1\t2\n3\t4\n", 1, 0, "Hello, world", "a\tb\nHello, world\t2\n3\t4\n"},
		{"past the lines looked at", strings.Repeat("a\n", 12), 11, 0, "x;y;z", strings.Repeat("a\n", 11) + "x;y;z\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openBytes(t, tc.content, csvindex.EncodingAuto)
			delimiter := m.file.Delimiter()
			original, _ := m.cellValue(tc.row, tc.col)
			editAndAutosave(t, m, tc.row, tc.col, original, tc.value)
			if got := readFile(t, "t.csv"); got != tc.want {
				t.Errorf("saved ...%q, want ...%q", got[max(len(got)-200, 0):], tc.want[max(len(tc.want)-200, 0):])
			}
			again := openWithOptions(t, "t.csv", csvindex.Options{}, true)
			if got := again.file.Delimiter(); got != delimiter {
				t.Errorf("reopened with delimiter %q, want %q", got, delimiter)
			}
			if got, _ := again.cellValue(tc.row, tc.col); got != tc.value {
				t.Errorf("reopened as %q, want %q", got, tc.value)
			}
		})
	}
}
