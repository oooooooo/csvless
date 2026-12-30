package tui

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// TestExpandedCell_KeysReadAHugeCellOnce is moving about in a huge cell
// opened with V. Each key, and each tick while the file was indexed, read
// and wrapped the whole cell again and froze the screen for seconds (#70).
func TestExpandedCell_KeysReadAHugeCellOnce(t *testing.T) {
	m := newTestModel(t, "id,text\n1,"+hugeCell+"\n")
	const width = 100
	resize(m, width, 6)
	inUse := func() int {
		runtime.GC()
		var s runtime.MemStats
		runtime.ReadMemStats(&s)
		return int(s.HeapAlloc)
	}
	before := inUse()
	m.handleKey(key("l"))
	m.handleKey(key("V"))
	row := strings.Repeat("x", width)
	first := screenLines(m)
	if !slices.Equal(first[:5], []string{row, row, row, row, row}) {
		t.Errorf("V shows:\n%s", strings.Join(first, "\n"))
	}
	// How many lines there are isn't known before all are wrapped.
	if !strings.HasPrefix(first[5], "line 1-5/") || !strings.Contains(first[5], "+ |") {
		t.Errorf("the last line is %q, want the lines so far and a +", first[5])
	}
	copiesNoHugeCell(t, "50 keys and ticks", func() {
		for range 10 {
			for _, k := range []string{"j", "f", "k", "d"} {
				m.Update(key(k))
				m.View()
			}
			m.Update(tickMsg(time.Now()))
			m.View()
		}
	})
	lines := (len(hugeCell) + width - 1) / width
	copiesNoHugeCell(t, "G and g", func() {
		m.Update(key("G"))
		last := screenLines(m)
		if want := fmt.Sprintf("line %d-%d/%d |", lines-4, lines, lines); !strings.HasPrefix(last[5], want) {
			t.Errorf("after G the last line is %q, want %q", last[5], want)
		}
		if want := hugeCell[(lines-1)*width:]; last[4] != want {
			t.Errorf("after G the cell ends in %q, want %q", last[4], want)
		}
		m.Update(key("g"))
		if got := screenLines(m)[5]; !strings.HasPrefix(got, fmt.Sprintf("line 1-5/%d |", lines)) {
			t.Errorf("after g the last line is %q", got)
		}
	})

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.View()
	if kept := inUse() - before; kept > len(hugeCell)/4 {
		t.Errorf("%d MB more in use after V was closed, want the cell of %d MB given back", kept>>20, len(hugeCell)>>20)
	}
	runtime.KeepAlive(m)
}

// TestExpandedCell_ScrollsThroughEveryLine scrolls through a cell of mixed
// text on screens of several sizes: each screen shows the lines from the
// one its last line names, and an ordinary cell's lines are all counted.
func TestExpandedCell_ScrollsThroughEveryLine(t *testing.T) {
	cell := strings.Repeat("hello 日本語\n\n👍🏽 กำ é long long line of text\n", 9) + "end"
	for _, size := range [][2]int{{80, 24}, {20, 6}, {7, 3}, {7, 2}, {7, 1}, {1, 4}} {
		m := newTestModel(t, "id,text\n1,\""+cell+"\"\n")
		resize(m, size[0], size[1])
		m.handleKey(key("l"))
		m.handleKey(key("V"))
		want := layout.Wrap(cell, size[0])
		height := max(size[1]-1, 1)
		for _, k := range []string{"", "j", "j", "space", "d", "k", "b", "G", "k", "u", "j", "j", "g", "k", "G", "j"} {
			if k == "space" {
				m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
			} else if k != "" {
				m.Update(key(k))
			}
			got := screenLines(m)
			top := m.expandedScroll
			if top > max(len(want)-height, 0) {
				t.Fatalf("%v after %q: scrolled to line %d of %d", size, k, top, len(want))
			}
			for i, line := range want[top:min(top+height, len(want))] {
				if got[i] != strings.TrimRight(line, " ") {
					t.Fatalf("%v after %q: line %d is %q, want %q", size, k, i, got[i], line)
				}
			}
			if size[0] == 80 && !strings.HasPrefix(got[len(got)-1], fmt.Sprintf("line %d-%d/%d |", top+1, min(top+height, len(want)), len(want))) {
				t.Fatalf("%v after %q: the last line is %q", size, k, got[len(got)-1])
			}
		}
	}
}

// TestExpandedCell_ShowsWhatTheCellHoldsNow is what can change the cell
// under an open V: a resize, a sort that lands, an edit, and a file cut
// short by another program.
func TestExpandedCell_ShowsWhatTheCellHoldsNow(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "id,text\n2,"+strings.Repeat("b", 30)+"\n1,"+strings.Repeat("a", 30)+"\n")
	m := newTestModelOpening(t, "t.csv")
	shows := func(when string, want ...string) {
		t.Helper()
		if got := screenLines(m); !slices.Equal(got[:len(want)], want) {
			t.Errorf("%s: V shows %q, want %q", when, got[:len(want)], want)
		}
	}
	resize(m, 40, 6)
	_, sort := m.handleKey(key("s"))
	m.handleKey(key("l"))
	m.handleKey(key("V"))
	shows("before the sort", strings.Repeat("b", 30), "")
	resize(m, 20, 6)
	shows("narrower", strings.Repeat("b", 20), strings.Repeat("b", 10), "")
	runCmd(t, m, sort)
	shows("sorted", strings.Repeat("a", 20), strings.Repeat("a", 10), "")

	m.overlay.Set(1, 1, strings.Repeat("c", 30))
	shows("edited", strings.Repeat("c", 20), strings.Repeat("c", 10), "")
	m.overlay.Delete(1, 1)
	shows("undone", strings.Repeat("a", 20), strings.Repeat("a", 10), "")

	if err := os.Truncate("t.csv", 0); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	shows("cut short", "(cell unavailable)")
}

// TestExpandedCell_EditingReadsTheCellOnce is v in V: the screen is drawn
// once more before the editor starts, without reading the cell again.
func TestExpandedCell_EditingReadsTheCellOnce(t *testing.T) {
	m := newTestModel(t, "id,text\n1,"+hugeCell+"\n")
	m.handleKey(key("l"))
	m.handleKey(key("V"))
	m.View()
	if _, cmd := m.handleKey(key("v")); cmd == nil {
		t.Fatalf("v didn't start the editor (status %q)", m.statusMsg)
	}
	t.Cleanup(func() { _ = os.Remove(m.editPath) })
	copiesNoHugeCell(t, "the draw before the editor", func() { m.View() })
}

// TestExpandedCell_ClosedWithoutAScreen closes V while the terminal has no
// width: opened again, it shows the cell as it is then.
func TestExpandedCell_ClosedWithoutAScreen(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "id,text\n1,old\n")
	m := newTestModelOpening(t, "t.csv")
	resize(m, 80, 6)
	m.handleKey(key("l"))
	m.handleKey(key("V"))
	m.View()
	resize(m, 0, 6)
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.View()
	f, err := os.OpenFile("t.csv", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("new"), int64(len("id,text\n1,"))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	m.handleKey(key("V"))
	resize(m, 80, 6)
	if got := screenLines(m)[0]; got != "new" {
		t.Errorf("V shows %q, want %q", got, "new")
	}
}
