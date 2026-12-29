package main

import (
	"runtime"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestResolveHeader_HugeCell is the guess of whether row 0 is a header,
// made before the first screen, on a file with a huge cell in its first
// rows: the answer is the one its other cells give, and the huge cell
// isn't copied to find it.
func TestResolveHeader_HugeCell(t *testing.T) {
	huge := strings.Repeat("x", 32<<20)
	for _, tc := range []struct {
		name, content string
		noHeader      bool
	}{
		{"in a data row", "id,text\n1," + huge + "\n2,b\n", false},
		{"in the header", "id," + huge + "\n1,a\n2,b\n", false},
		{"in row 0 of a file with no header", "1," + huge + "\n2,b\n3,c\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := csvindex.OpenBytes([]byte(tc.content), csvindex.Options{Delimiter: ','})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got := resolveHeader(f, false, false)
			runtime.ReadMemStats(&after)
			if got != tc.noHeader {
				t.Errorf("no header: %v, want %v", got, tc.noHeader)
			}
			if n := after.TotalAlloc - before.TotalAlloc; n > uint64(len(huge)/4) {
				t.Errorf("the guess took %d MB of memory for a cell of %d MB", n>>20, len(huge)>>20)
			}
		})
	}
}
