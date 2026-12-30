package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestChangedFile_CellsStopAtTheLineBreak is a file saved in place, a few
// bytes shorter near its top, while csvless has it open: the rows lie
// before where they were indexed, so the bytes of a row drawn after that
// end in the start of the next one. Its last cell ends at the line break,
// on the screen and for y, as encoding/csv reads it.
func TestChangedFile_CellsStopAtTheLineBreak(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		t.Run(fmt.Sprintf("%q", eol), func(t *testing.T) {
			var b strings.Builder
			b.WriteString("id,state,price" + eol)
			for i := range 100 {
				fmt.Fprintf(&b, "%d,pending,%d%s", 1000+i, 10*i, eol)
			}
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", b.String())
			m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
			m.width, m.height = 60, 8
			m.View()

			cutTo(t, "t.csv", strings.Replace(b.String(), "pending", "done", 1))
			m.row, m.col = 41, 2
			var drawn string
			for _, l := range screenLines(m) {
				if strings.Contains(l, "pending 410") {
					drawn = l
				}
			}
			if !strings.HasSuffix(drawn, "pending 410") {
				t.Errorf("row 41 is drawn as %q", drawn)
			}
			copied := ""
			setForTest(t, &clipboardWrite, func(_ context.Context, s string) error {
				copied = s
				return nil
			})
			pressClipboardKey(t, m, "y")
			if copied != "410" {
				t.Errorf("y copied %q, want 410", copied)
			}
		})
	}
}
