package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// joinedCells are long cells of text that takes many bytes a display cell,
// since several code points share one, or draws nothing for some bytes.
var joinedCells = map[string]string{
	"Thai":                 strings.Repeat("ที่นี่มีน้ำดื่ม", 20),
	"Hindi":                strings.Repeat("हिन्दी क्षेत्र ", 20),
	"Bengali":              strings.Repeat("বাংলা ক্ষেত্র ", 20),
	"Khmer":                strings.Repeat("ភាសាខ្មែរ", 20),
	"family emoji":         strings.Repeat("👨‍👩‍👧‍👦", 60),
	"kiss with skin tones": strings.Repeat("👩🏽‍❤️‍💋‍👨🏽", 60),
	"flags of regions":     strings.Repeat("🏴󠁧󠁢󠁥󠁮󠁧󠁿", 60),
	"after ASCII":          "id-000123 " + strings.Repeat("ที่นี่มีน้ำดื่ม", 20),
	"after line breaks":    strings.Repeat("\n", 300) + strings.Repeat("text ", 40),
}

// TestView_JoinedCellsAreCutWithAMark is a cell longer than its column in
// each of those scripts, as a value and as a column name: it fills the
// column as any other text does and ends in "…". It was drawn short, with
// nothing to say that it goes on. The renderer's own truncation says what
// belongs there.
func TestView_JoinedCellsAreCutWithAMark(t *testing.T) {
	for name, cell := range joinedCells {
		t.Run(name, func(t *testing.T) {
			line := cell
			if i := strings.LastIndexByte(cell, '\n'); i >= 0 {
				line = " " + cell[i+1:]
			}
			open := func(cell string) *Model {
				quoted := `"` + cell + `"`
				return newTestModel(t, "id,"+quoted+",z\n1,"+quoted+",9\n")
			}
			m, plain := open(cell), open(strings.Repeat("x", 200))
			drawn := 0
			for width := 1; width <= 100; width++ {
				resize(m, width, 8)
				resize(plain, width, 8)
				lines, plainLines := screenLines(m), screenLines(plain)
				for i := range 2 { // the column names, and the row
					want := plainLines[i]
					if xs := strings.Count(want, "x"); xs > 0 {
						drawn++
						want = strings.Replace(want, strings.Repeat("x", xs)+"…", fill(line, xs+1), 1)
						want = strings.TrimRight(want, " ")
					}
					if lines[i] != want {
						t.Errorf("%d columns: line %d = %q, want %q", width, i, lines[i], want)
					}
				}
			}
			if drawn < 100 {
				t.Errorf("the cell was drawn on %d lines only", drawn)
			}
		})
	}
}

// fill is text cut to width cells with "…", and spaces where a character
// two cells wide leaves one.
func fill(text string, width int) string {
	cut := ansi.Truncate(text, width, "…")
	return cut + strings.Repeat(" ", width-ansi.StringWidth(cut))
}
