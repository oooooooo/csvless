package tui

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/oooooooo/csvless/internal/layout"
)

// TestView_ClusterOnAnASCIILetterKeepsTheColumns draws the grid into the
// renderer's own cells. A keycap ("1️⃣") starts with an ASCII digit, which
// the renderer took for a character of 1 cell without looking at the marks
// after it, while csvless gave the keycap 2: the columns after it were
// drawn 1 cell to the left (#10). ultraviolet reads the whole cluster since
// the version Bubble Tea v2.4.1 brought.
func TestView_ClusterOnAnASCIILetterKeepsTheColumns(t *testing.T) {
	clusters := []string{"1\uFE0F\u20E3", "#\uFE0F\u20E3", "1\u20E3", "a\u0301", "x\u0323\u0301", "1\uFE0F\u20E32\uFE0F\u20E3", "a1\uFE0F\u20E3b"}
	content := "name,id\n" + strings.Join(clusters, ",7\n") + ",7\n"
	for _, border := range []bool{false, true} {
		for _, color := range []bool{false, true} {
			t.Run(fmt.Sprintf("border=%v/color=%v", border, color), func(t *testing.T) {
				m := newTestModel(t, content)
				m.border, m.colorColumns = border, color
				resize(m, 40, len(clusters)+8)
				canvas := lipgloss.NewCanvas(40, len(clusters)+8).Compose(lipgloss.NewLayer(m.View().Content))
				// row is what the renderer has at line y: its text, and the
				// column id's value or label starts at.
				row := func(y int, id string) (string, int) {
					var text strings.Builder
					at := -1
					for x := range 40 {
						c := canvas.CellAt(x, y)
						if c.Content == id && x > 0 && (canvas.CellAt(x-1, y).Content == " " || canvas.CellAt(x-1, y).Content == "│") {
							at = x
						}
						text.WriteString(c.Content)
					}
					return text.String(), at
				}
				header, first := 0, 1
				if border {
					header, first = 1, 3
				}
				_, want := row(header, "i")
				if want < 0 {
					t.Fatalf("no id label:\n%s", stripANSI(m.View().Content))
				}
				for i, c := range clusters {
					text, at := row(first+i, "7")
					if at != want || !strings.Contains(text, c) {
						t.Errorf("%q (%d cells): the id is at column %d, want %d: %q", c, layout.Width(c), at, want, text)
					}
				}
			})
		}
	}
}
