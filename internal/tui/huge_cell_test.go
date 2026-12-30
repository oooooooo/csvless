package tui

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/testenv"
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
	checkDrawn := func(when string) {
		t.Helper()
		if !strings.HasPrefix(lines[0], "id xxxx") || !strings.HasSuffix(lines[0], "… after") {
			t.Errorf("%s, the header is drawn as %q", when, lines[0])
		}
		for i, want := range []string{"1 a p", "2 b q"} {
			if got := strings.Join(strings.Fields(lines[1+i]), " "); got != want {
				t.Errorf("%s, row %d is drawn as %q, want %q", when, i, got, want)
			}
		}
	}
	checkDrawn("at first")
	copiesNoHugeCell(t, "moving to the last column and drawing it", func() {
		m.handleKey(key("$"))
		lines = screenLines(m)
	})
	checkDrawn("after $")
	if m.col != 2 || !strings.Contains(lines[len(lines)-1], "1/2:3") {
		t.Errorf("$ moved to column %d, and the footer says %q; want the last, 2", m.col, lines[len(lines)-1])
	}
}

// TestHugeCell_CellsBesideIt is V and y on the small cells of a row with a
// huge one: each shows or copies its own cell and takes no memory for the
// huge one. y and v on the huge cell itself take all of it, not the start
// the grid reads.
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

	// v too: what the editor is given is what the autosave writes back.
	t.Setenv("EDITOR", "true")
	m.handleKey(key("v"))
	t.Cleanup(func() { _ = os.Remove(m.editPath) })
	if given, err := os.ReadFile(m.editPath); err != nil || string(given) != hugeCell+"\n" { // its last line is ended
		t.Errorf("v on the huge cell gave the editor %d bytes, want %d and a line break (%v)", len(given), len(hugeCell), err)
	}
}

// TestHugeCell_InTheHeaderIsReadOnce is $ pressed over and over with a huge
// column name: each press asks for the header, and none may walk over the
// name again.
func TestHugeCell_InTheHeaderIsReadOnce(t *testing.T) {
	read, reads := rowStart, 0
	t.Cleanup(func() { rowStart = read })
	rowStart = func(f *csvindex.File, i, limit int) ([]string, error) {
		if i == 0 {
			reads++
		}
		return read(f, i, limit)
	}
	m := newTestModel(t, "id,"+hugeCell+",after\n1,a,p\n2,b,q\n")
	for range 3 {
		m.handleKey(key("$"))
		if screen := viewText(t, m); !strings.Contains(screen, "after") {
			t.Fatalf("$ doesn't show the last column:\n%s", screen)
		}
	}
	if reads != 1 {
		t.Errorf("the header was read %d times, want once", reads)
	}
}

// TestHugeCell_EditedWhileTheFileIsEmptied is v on a huge cell while
// another program empties the file: the editor opens on the whole cell or
// not at all. It opened empty when the file was emptied between two reads
// of the cell, and saving that would have replaced a value never seen.
func TestHugeCell_EditedWhileTheFileIsEmptied(t *testing.T) {
	const tries = 24
	opened := 0
	for try := range tries {
		t.Chdir(t.TempDir())
		writeSJIS(t, "t.csv", "id,text\n1,"+hugeCell+"\n")
		m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
		m.handleKey(key("l"))
		emptied := make(chan error)
		go func() {
			time.Sleep(time.Duration(try) * time.Millisecond)
			emptied <- os.Truncate("t.csv", 0)
		}()
		m.handleKey(key("v"))
		t.Cleanup(func() { _ = os.Remove(m.editPath) })
		if err := <-emptied; err != nil {
			testenv.SkipIfMapped(t, err)
			t.Fatal(err)
		}
		if !m.editing {
			if m.statusKind != statusError || m.statusMsg == "" {
				t.Errorf("try %d: v did nothing and gave no error (status %q)", try, m.statusMsg)
			}
			continue
		}
		opened++
		given, err := os.ReadFile(m.editPath)
		_ = os.Remove(m.editPath)
		if err != nil || string(given) != hugeCell+"\n" {
			t.Errorf("try %d: v gave the editor %d bytes, want %d and a line break (%v)", try, len(given), len(hugeCell), err)
		}
	}
	t.Logf("the editor opened in %d of %d tries", opened, tries)
}
