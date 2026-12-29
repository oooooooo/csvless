package tui

import (
	"context"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"
)

// hugeCell is a cell far larger than all the memory a screen needs, so
// that a copy of it stands out from the rest.
var hugeCell = strings.Repeat("x", 32<<20)

// copiesNoHugeCell fails the test if what do does takes memory in
// proportion to hugeCell.
func copiesNoHugeCell(t *testing.T, what string, do func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	do()
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > uint64(len(hugeCell)/4) {
		t.Errorf("%s took %d MB of memory for a cell of %d MB", what, n>>20, len(hugeCell)>>20)
	}
}

// TestHugeCell_IsDrawnFromItsStart is a row with a huge cell on the
// screen: the start of the cell is drawn, along with the cells after it
// and the rows around it, without decoding the rest of the cell.
func TestHugeCell_IsDrawnFromItsStart(t *testing.T) {
	for _, tc := range []struct{ name, cell, shown string }{
		{"plain", hugeCell, "xxxx"},
		{"quoted", `"a""b` + "\r\n" + hugeCell + `"`, `a"b xxxx`},
		{"quotes only", `"` + strings.Repeat(`""`, len(hugeCell)/2) + `"`, `""""`},
		{"not valid CSV", `a"b` + hugeCell, `a"bxxxx`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, "id,text,after\n1,a,p\n2,"+tc.cell+",q\n3,c,r\n")
			m.width, m.height = 60, 8
			var lines []string
			copiesNoHugeCell(t, "the first draw", func() { lines = screenLines(m) })
			row := lines[2]
			if !strings.HasPrefix(row, "2  "+tc.shown) || !strings.Contains(row, "…") || !strings.HasSuffix(strings.TrimRight(row, " "), "q") {
				t.Errorf("the row with the huge cell is drawn as %q", row)
			}
			if !strings.HasPrefix(lines[1], "1  a") || !strings.HasPrefix(lines[3], "3  c") {
				t.Errorf("the rows around it are drawn as %q and %q", lines[1], lines[3])
			}
			if want := tc.name == "not valid CSV"; (m.malformedRows == 1) != want {
				t.Errorf("%d malformed rows on the screen", m.malformedRows)
			}
		})
	}
}

// TestHugeCell_InTheHeader is a huge column name: its start is drawn, and
// neither the first draw nor a key takes memory for the rest of it.
func TestHugeCell_InTheHeader(t *testing.T) {
	m := newTestModel(t, "id,"+hugeCell+",after\n1,a,p\n2,b,q\n")
	m.width, m.height = 60, 8
	var lines []string
	copiesNoHugeCell(t, "the first draw", func() { lines = screenLines(m) })
	if !strings.HasPrefix(lines[0], "id xxxx") || !strings.HasSuffix(lines[0], "… after") {
		t.Errorf("the header is drawn as %q", lines[0])
	}
	copiesNoHugeCell(t, "moving to the last column and drawing it", func() {
		m.handleKey(key("$"))
		lines = screenLines(m)
	})
	if m.col != 2 {
		t.Errorf("$ moved to column %d, want the last, 2", m.col)
	}
}

// TestHugeCell_CellsBesideIt is V and y on the small cells of a row with a
// huge one: each shows or copies its own cell and takes no memory for the
// huge one. y on the huge cell itself copies all of it, not the start the
// grid reads.
func TestHugeCell_CellsBesideIt(t *testing.T) {
	m := newTestModel(t, "id,text,after\n1,a,p\n2,"+hugeCell+",q\n3,c\n")
	m.width, m.height = 60, 8
	copied := ""
	setForTest(t, &clipboardWrite, func(_ context.Context, s string) error {
		copied = s
		return nil
	})
	for _, c := range []struct {
		row, col int
		want     string
	}{{1, 0, "2"}, {1, 2, "q"}, {2, 2, ""}} {
		m.row, m.col = c.row, c.col
		copiesNoHugeCell(t, "V beside the huge cell", func() {
			m.handleKey(key("V"))
			if got := screenLines(m)[0]; got != c.want {
				t.Errorf("V on row %d col %d shows %q, want %q", c.row, c.col, got, c.want)
			}
			m.handleKey(key("q"))
		})
		copied = "not copied"
		copiesNoHugeCell(t, "y beside the huge cell", func() {
			pressClipboardKey(t, m, "y")
		})
		if copied != c.want {
			t.Errorf("y on row %d col %d copied %q, want %q", c.row, c.col, copied, c.want)
		}
	}

	m.row, m.col = 1, 1
	pressClipboardKey(t, m, "y")
	if copied != hugeCell {
		t.Errorf("y on the huge cell copied %d bytes, want %d", len(copied), len(hugeCell))
	}
}

// TestHugeCell_InTheHeaderIsReadOnce is $ pressed over and over with a huge
// column name: each press asks for the header, and one that walked over
// the name again would take at least as long as reading the row does.
func TestHugeCell_InTheHeaderIsReadOnce(t *testing.T) {
	m := newTestModel(t, "id,"+hugeCell+",after\n1,a,p\n2,b,q\n")
	m.handleKey(key("$"))

	const presses = 100
	read := time.Duration(math.MaxInt64) // the fastest of a few
	for range 5 {
		start := time.Now()
		if _, err := m.file.RowStart(0, cellStart); err != nil {
			t.Fatal(err)
		}
		read = min(read, time.Since(start))
	}
	start := time.Now()
	for range presses {
		m.handleKey(key("$"))
	}
	if took := time.Since(start); took > presses*read/2 {
		t.Errorf("%d presses took %v, and reading the header once %v", presses, took, read)
	}
}
