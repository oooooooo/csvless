package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// blankFiles are CSV files whose every line is blank: csvindex reads each
// line as a row of no field.
var blankFiles = []string{"\n", "\r\n", "\n\n\n"}

// viewText is the screen the model draws, without its colors.
func viewText(t *testing.T, m *Model) string {
	t.Helper()
	return stripANSI(m.View().Content)
}

// assertOneColumn fails unless the screen's first line, the header, is
// the one column "col 1".
func assertOneColumn(t *testing.T, view string) {
	t.Helper()
	if got := strings.TrimSpace(strings.Split(view, "\n")[0]); got != "col 1" {
		t.Errorf("header line %q, want \"col 1\" alone:\n%s", got, view)
	}
}

// assertFooter fails unless the footer, the screen's last line, shows
// the cursor's place as place, such as "1/3:1 A1": its row of the rows
// shown, its column, and its cell.
func assertFooter(t *testing.T, view, place string) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if footer := lines[len(lines)-1]; !strings.Contains(footer+" ", " "+place+" ") {
		t.Errorf("footer %q doesn't show %q:\n%s", footer, place, view)
	}
}

// TestView_FileOfBlankLinesShowsOneColumn opens a file of blank lines,
// with row 0 as the header and as data. Drawing it panicked: no row has a
// field, so the grid had no column. Now it has one, "col 1", and the
// footer counts the rows below the header; a file of the header alone
// has none and names no cell.
func TestView_FileOfBlankLinesShowsOneColumn(t *testing.T) {
	for _, content := range blankFiles {
		for _, noHeader := range []bool{false, true} {
			t.Run(fmt.Sprintf("%q/noHeader=%v", content, noHeader), func(t *testing.T) {
				m := newTestModel(t, content)
				rows, cell := strings.Count(content, "\n")-1, "A2"
				if noHeader {
					m = newTestModelNoHeader(t, content)
					rows, cell = strings.Count(content, "\n"), "A1"
				}
				place := fmt.Sprintf("1/%d:1 %s", rows, cell)
				if rows == 0 {
					place = "0/0:1"
				}
				view := viewText(t, m)
				assertOneColumn(t, view)
				assertFooter(t, view, place)
			})
		}
	}
}

// TestView_FileOfBlankLinesInAnyWidth draws a file of blank lines in
// terminals 1 to 12 cells wide, with and without -border, where the one
// column gets less room than its label or none.
func TestView_FileOfBlankLinesInAnyWidth(t *testing.T) {
	f := openTestFile(t, "\n\n\n")
	for _, border := range []bool{false, true} {
		for width := 1; width <= 12; width++ {
			m := New("test.csv", "test.csv", f, true, border, true, false)
			m.width, m.height = width, 10
			m.View()
			m.Update(key("l"))
			m.Update(key("j"))
			m.View()
			if m.col != 0 || m.row != 1 {
				t.Errorf("border=%v width=%d: cursor at %d,%d after l and j, want 1,0", border, width, m.row, m.col)
			}
		}
	}
}

// TestView_FileOfBlankLinesTakesTheViewingKeys presses, on a file of
// blank lines, the keys that move the cursor (h l $ 0 j G gg), sort (s),
// search (/ ? n N), filter (&), profile (S), and show help (H) and the
// cell (V), and runs what they start to the end: the screen is drawn
// after each, the cursor stays on the only column, and each key does what
// it does elsewhere. The keys that copy and edit a cell are left to
// #118: the blank cells are missing fields, not empty ones.
func TestView_FileOfBlankLinesTakesTheViewingKeys(t *testing.T) {
	m := newTestModelNoHeader(t, "\n\n\n")
	press := func(k string) {
		t.Helper()
		m.Update(key(k))
		view := viewText(t, m)
		if m.col != 0 {
			t.Errorf("after %q, col = %d, want 0", k, m.col)
		}
		if m.mode == modeNormal && !strings.HasPrefix(strings.TrimSpace(view), "col 1") {
			t.Errorf("after %q, no column drawn:\n%s", k, view)
		}
	}
	for _, step := range []struct {
		keys string
		row  int
	}{{"l", 0}, {"$", 0}, {"h", 0}, {"0", 0}, {"j", 1}, {"G", 2}, {"gg", 0}} {
		for _, k := range step.keys {
			press(string(k))
		}
		if step.keys == "gg" {
			// "g" alone waits for a second key; the second "g" settles it.
			m.View()
		}
		if m.row != step.row {
			t.Errorf("after %q, row = %d, want %d", step.keys, m.row, step.row)
		}
	}

	sort := func() {
		t.Helper()
		// Unsorting starts nothing: the file's own order is at hand.
		if _, cmd := m.handleKey(key("s")); cmd != nil {
			runCmd(t, m, cmd)
		}
	}
	sort()
	// The label gives way to the sort's marker in a column as wide as it.
	if header := strings.Split(viewText(t, m), "\n")[0]; m.sortCol != 0 || !strings.Contains(header, "▲") {
		t.Errorf("s: sorted column %d, header %q; want 0, marked", m.sortCol, header)
	}
	sort()
	if header := strings.Split(viewText(t, m), "\n")[0]; !strings.Contains(header, "▼") {
		t.Errorf("s s: header %q, want the descending mark", header)
	}
	sort() // unsorted
	assertOneColumn(t, viewText(t, m))
	assertFooter(t, viewText(t, m), "1/3:1 A1")

	// Each search, and each n and N after it, looks through the file and
	// says it found nothing: a missing field matches no pattern.
	searched := func(what string) {
		t.Helper()
		view := viewText(t, m)
		assertOneColumn(t, view)
		assertFooter(t, view, "1/3:1 A1")
		if !strings.Contains(view, "pattern not found: x") {
			t.Errorf("%s: no \"pattern not found: x\":\n%s", what, view)
		}
		m.statusMsg = ""
	}
	searchFor(t, m, "x")
	searched("/x")
	searchBackwardFor(t, m, "x")
	searched("?x")
	for _, k := range []string{"n", "N"} {
		if _, cmd := m.handleKey(key(k)); cmd != nil {
			runCmd(t, m, cmd)
		}
		searched(k)
	}

	filterFor(t, m, "x")
	view := viewText(t, m)
	assertOneColumn(t, view)
	if n := m.dataRowCount(); n != 0 || !strings.Contains(view, "&x") {
		t.Errorf("&x: %d rows left, want 0 and \"&x\" shown:\n%s", n, view)
	}
	// An empty pattern clears the filter at once, starting nothing.
	m.handleKey(key("&"))
	m.input.SetValue("")
	if _, cmd := m.handleFilterKey(keyEnter()); cmd != nil {
		runCmd(t, m, cmd)
	}
	assertOneColumn(t, viewText(t, m))
	assertFooter(t, viewText(t, m), "1/3:1 A1")

	sumFor(t, m, 0)
	// The profile takes the footer's place.
	if view := viewText(t, m); !strings.HasPrefix(view, "col 1") || !strings.Contains(view, "unique:") {
		t.Errorf("S: no column or no profile drawn:\n%s", view)
	}
	press("H")
	if m.mode != modeHelp {
		t.Fatalf("H: mode %v, want help", m.mode)
	}
	if view := viewText(t, m); !strings.Contains(view, "col 1") {
		t.Errorf("help doesn't name the profiled column \"col 1\":\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	press("S") // the profile off

	press("V")
	if m.mode != modeExpandedCell {
		t.Errorf("V: mode %v, want the cell view", m.mode)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	assertOneColumn(t, viewText(t, m))
	assertFooter(t, viewText(t, m), "1/3:1 A1")
}

// TestView_EditInAFileOfBlankLines edits the only cell of a blank row, as
// "v" does through $EDITOR, in a file of blank lines whose line 1 is the
// header: the grid shows the value on that row, and the file saved holds
// it on line 2, the other lines blank.
func TestView_EditInAFileOfBlankLines(t *testing.T) {
	path, m := newTestModelAt(t, "blank.csv", "\n\n\n")
	viewText(t, m)
	editAndAutosave(t, m, 0, 0, "", "EDIT")
	lines := strings.Split(viewText(t, m), "\n")
	if got := strings.TrimSpace(lines[1]); got != "EDIT" {
		t.Errorf("first data row on screen %q, want \"EDIT\"", got)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "\nEDIT\n\n" {
		t.Errorf("saved %q, want %q", got, "\nEDIT\n\n")
	}
}

// TestView_BlankLinesBeforeAWideRow is a file of many blank lines and one
// row of three fields at its end: the screen has one column, and once the
// file is indexed, G and $ reach the row's third column.
func TestView_BlankLinesBeforeAWideRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, []byte(strings.Repeat("\n", 2_000_000)+"a,b,c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	m := New(path, path, f, true, false, true, false)
	m.width, m.height = 80, 10
	if view := viewText(t, m); !strings.HasPrefix(view, "col 1") {
		t.Errorf("no column drawn:\n%s", view)
	}
	waitIndexed(t, m)
	m.Update(key("G"))
	m.View()
	m.Update(key("$"))
	if view := viewText(t, m); m.col != 2 || !strings.Contains(view, "col 3") {
		t.Errorf("after G and $, col = %d, want 2, and \"col 3\" drawn:\n%s", m.col, view)
	}
}

// TestView_BlankLinesInOtherInputs draws a file of blank lines opened as
// one of several files, reached with the cursor on the third column of
// the file before it and opened first, and as piped input still arriving
// that later brings a row of two fields.
func TestView_BlankLinesInOtherInputs(t *testing.T) {
	t.Run("files, switched to", func(t *testing.T) {
		_, m := newTestFilesModel(t, "a,b,c\n1,2,3\n", "\n\n")
		m.Update(key("$"))
		m.View()
		switchTo(t, m, 1)
		assertOneColumn(t, viewText(t, m))
		assertFooter(t, viewText(t, m), "1/1:1 A2")
	})
	t.Run("files, opened first", func(t *testing.T) {
		_, m := newTestFilesModel(t, "\n\n", "a,b,c\n1,2,3\n")
		assertOneColumn(t, viewText(t, m))
		assertFooter(t, viewText(t, m), "1/1:1 A2")
	})
	t.Run("piped", func(t *testing.T) {
		m, finish := newGrowingTestModel(t, "\n")
		assertOneColumn(t, viewText(t, m))
		f, err := os.OpenFile(m.filename, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("\nx,y\n"); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		finish()
		m.row = m.dataRowCount() - 1
		view := viewText(t, m)
		if !strings.Contains(view, "col 2") || !strings.Contains(view, "x") {
			t.Errorf("the row that came later isn't drawn in two columns:\n%s", view)
		}
	})
}

// writeBlankSheetWorkbook writes an xlsx file whose Sheet1 holds a row of
// three cells and whose Blank sheet has two rows that hold no cell (rows
// given a height only), which the sheet's CSV reads as blank lines.
func writeBlankSheetWorkbook(t *testing.T) string {
	t.Helper()
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	if err := xf.SetSheetRow("Sheet1", "A1", &[]any{"a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	if err := xf.SetSheetRow("Sheet1", "A2", &[]any{"1", "2", "3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := xf.NewSheet("Blank"); err != nil {
		t.Fatal(err)
	}
	for row := 1; row <= 2; row++ {
		if err := xf.SetRowHeight("Blank", row, 30); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "blank.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestView_XLSXSheetOfEmptyRows switches, with the cursor on the third
// column, to a sheet whose rows hold no cell: it shows one column.
func TestView_XLSXSheetOfEmptyRows(t *testing.T) {
	path := writeBlankSheetWorkbook(t)
	m := newTestWorkbookModelOpening(t, path)
	m.Update(key("$"))
	m.View()
	m.Update(key("g"))
	m.Update(key("t"))
	for deadline := time.Now().Add(2 * time.Second); m.sheetIndex != 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("gt: on sheet %d, want 1", m.sheetIndex)
		}
		m.Update(tickMsg{})
	}
	waitIndexed(t, m)
	assertOneColumn(t, viewText(t, m))
	assertFooter(t, viewText(t, m), "1/1:1 A2")
}

// TestView_ReopenToBlankLines reopens, with "y", a file cut short by
// another program to blank lines while the cursor was on its second
// column: the reopened file shows one column.
func TestView_ReopenToBlankLines(t *testing.T) {
	m := openCutShort(t)
	m.Update(key("$"))
	m.View()
	cutTo(t, "t.csv", "\n\n")
	m.handleKey(key("G"))
	m.View()
	deliverCutNotice(t, m)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v, want the reopen question", m.mode)
	}
	m.Update(key("y"))
	waitIndexed(t, m)
	assertOneColumn(t, viewText(t, m))
	assertFooter(t, viewText(t, m), "1/1:1 A2")
}

// searchAndCut opens a file of 64 KiB of blank lines and a last row
// "a,b,c", as the first of contents' files if there are any, searches it
// onto "c" in the third column, has another program cut the file to its
// blank lines, and draws the grid: no row it can read has three fields,
// so "col 3" comes from the cursor alone. The question about the cut is
// still to come.
func searchAndCut(t *testing.T, contents ...string) *Model {
	t.Helper()
	blank := strings.Repeat("\n", 64<<10)
	var m *Model
	path := "t.csv"
	if len(contents) == 0 {
		path, m = newTestModelAt(t, path, blank+"a,b,c\n")
	} else {
		var paths []string
		paths, m = newTestFilesModel(t, append([]string{blank + "a,b,c\n"}, contents...)...)
		path = paths[0]
	}
	searchFor(t, m, "c")
	if m.col != 2 {
		t.Fatalf("/c: col = %d, want 2 (%s)", m.col, m.statusMsg)
	}
	cutTo(t, path, blank)
	if view := viewText(t, m); !strings.Contains(view, "col 3") {
		t.Fatalf("the cursor's column, \"col 3\", isn't drawn:\n%s", view)
	}
	return m
}

// askAboutTheCut waits for the question about the cut, as the user sees
// it come.
func askAboutTheCut(t *testing.T, m *Model) {
	t.Helper()
	deliverCutNotice(t, m)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v, want the reopen question", m.mode)
	}
}

// assertColumn3Kept fails unless, after "h", the cursor is on the second
// column and the grid still has "col 3".
func assertColumn3Kept(t *testing.T, m *Model) {
	t.Helper()
	m.Update(key("h"))
	if view := viewText(t, m); m.col != 1 || !strings.Contains(view, "col 3") {
		t.Errorf("after h, col = %d, want 1, and \"col 3\" drawn:\n%s", m.col, view)
	}
}

// TestView_CutToBlankLinesAfterASearch is a search that lands on the
// third field of the last row, and another program cutting that row off
// before the screen is drawn (searchAndCut). Drawing the grid panicked,
// its cursor past its one column; now the grid reaches the cursor's
// column, and keeps it when "h" moves off it before the question about
// the cut comes.
func TestView_CutToBlankLinesAfterASearch(t *testing.T) {
	assertColumn3Kept(t, searchAndCut(t))
}

// TestView_KeepViewingAfterACutKeepsTheDrawnColumns is the same search
// and cut, then "n" to the question, to keep viewing the file as it is:
// the grid drawn with "col 3" keeps it when "h" moves the cursor off it,
// and "l" moves back onto it. "h" took the column off the grid, and "l"
// couldn't reach it again.
func TestView_KeepViewingAfterACutKeepsTheDrawnColumns(t *testing.T) {
	m := searchAndCut(t)
	askAboutTheCut(t, m)
	m.Update(key("n"))
	m.View()
	assertColumn3Kept(t, m)
	m.Update(key("l"))
	assertFooter(t, viewText(t, m), "65536/65536:3 C65537")
}

// TestView_ReopenAndSwitchDropTheCursorsColumns is the grid that got
// "col 3" from the cursor alone, after a cut, left for a file without it:
// the file reopened with "y", and in a session of two files, the other
// file and back. Each shows its own one column, and "l" stays on it.
func TestView_ReopenAndSwitchDropTheCursorsColumns(t *testing.T) {
	oneColumn := func(t *testing.T, m *Model, place string) {
		t.Helper()
		m.Update(key("l"))
		view := viewText(t, m)
		assertOneColumn(t, view)
		assertFooter(t, view, place)
	}
	t.Run("reopened", func(t *testing.T) {
		m := searchAndCut(t)
		askAboutTheCut(t, m)
		m.Update(key("y"))
		waitIndexed(t, m)
		oneColumn(t, m, "1/65535:1 A2")
	})
	t.Run("files, away and back", func(t *testing.T) {
		m := searchAndCut(t, "\n\n")
		askAboutTheCut(t, m)
		m.Update(key("n"))
		m.View()
		switchTo(t, m, 1)
		oneColumn(t, m, "1/1:1 A2")
		switchTo(t, m, 0)
		// Kept as it was, not reopened: it still counts the row cut off.
		oneColumn(t, m, "1/65536:1 A2")
	})
}
