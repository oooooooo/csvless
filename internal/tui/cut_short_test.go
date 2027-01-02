package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
	"github.com/oooooooo/csvless/internal/testenv"
)

// cutShortRows is a file of 40000 data rows, about 600 KB: many pages
// even of 64 KiB, so the last rows are well past the end of a file cut to
// its first rows or to nothing.
func cutShortRows() string {
	var b strings.Builder
	b.WriteString("id,name\n")
	for i := range 40000 {
		fmt.Fprintf(&b, "%d,name%d\n", i, i)
	}
	return b.String()
}

// cutTo cuts path to content in place, as `: > path` or `printf ... >
// path` in another shell does: the file csvless has mapped shrinks.
func cutTo(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// openCutShort opens t.csv, cutShortRows, in a fresh directory as
// `csvless t.csv` does, started as the program starts it.
func openCutShort(t *testing.T) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", cutShortRows())
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	m.Init()
	return m
}

// deliverCutNotice waits for the model's notice that its file was cut
// short, as the program does, and hands it to the model.
func deliverCutNotice(t *testing.T, m *Model) {
	t.Helper()
	wait := m.waitCutShort()
	got := make(chan tea.Msg, 1)
	go func() { got <- wait() }()
	select {
	case msg := <-got:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatalf("no notice of the cut (status %q)", m.statusMsg)
	}
}

// reopenQuestion is the whole question about file, with unsaved edits,
// on its two lines.
func reopenQuestion(file string, unsaved int) string {
	drops := ""
	if unsaved > 0 {
		drops = fmt.Sprintf(" (drops %d unsaved edit(s))", unsaved)
	}
	return "cut short by another program: " + file + "\ny: reopen" + drops + ", n: keep this view, q: quit"
}

// awaitReopenQuestion delivers the notice and checks that the screen asks
// the whole question about file.
func awaitReopenQuestion(t *testing.T, m *Model, file string, unsaved int) {
	t.Helper()
	deliverCutNotice(t, m)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v, want the reopen question", m.mode)
	}
	m.width = 200
	if view := stripANSI(m.View().Content); !strings.Contains(view, reopenQuestion(file, unsaved)) {
		t.Fatalf("the screen doesn't ask %q:\n%s", reopenQuestion(file, unsaved), view)
	}
}

// TestCutShort_EveryReadKeepsRunning is `csvless t.csv` while another
// program cuts t.csv short (": > t.csv"). Reading the rows past the cut
// killed the process with SIGBUS and left the terminal raw. Now each
// thing the user does that reads them goes on, and the user is asked
// whether to reopen the file.
func TestCutShort_EveryReadKeepsRunning(t *testing.T) {
	type step = func(t *testing.T, m *Model)
	for name, do := range map[string]step{
		"G and the screen drawn": func(t *testing.T, m *Model) {
			m.handleKey(key("G"))
			m.View()
		},
		"/ search":               func(t *testing.T, m *Model) { searchFor(t, m, "name39999") },
		"/ search with a regexp": func(t *testing.T, m *Model) { searchFor(t, m, "name3999[0-9]") },
		"? search":               func(t *testing.T, m *Model) { searchBackwardFor(t, m, "name39999") },
		"& filter":               func(t *testing.T, m *Model) { filterFor(t, m, "name39999") },
		"& filter, extended": func(t *testing.T, m *Model) {
			m.handleKey(key("&"))
			m.handleFilterKey(tea.KeyPressMsg{Code: tea.KeyTab})
			m.input.SetValue(">39998")
			_, cmd := m.handleFilterKey(keyEnter())
			runCmd(t, m, cmd)
		},
		"s sort": func(t *testing.T, m *Model) {
			_, cmd := m.handleKey(key("s"))
			runCmd(t, m, cmd)
		},
		"S profile": func(t *testing.T, m *Model) { sumFor(t, m, 0) },
		// The question waits for the cell view to close.
		"V on the last row, then closed": func(t *testing.T, m *Model) {
			m.handleKey(key("G"))
			m.handleKey(key("V"))
			m.View()
			m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
		},
		"y on the last row": func(t *testing.T, m *Model) {
			old := clipboardWrite
			clipboardWrite = func(context.Context, string) error { return nil }
			t.Cleanup(func() { clipboardWrite = old })
			m.row = m.dataRowCount() - 1
			m.handleKey(key("y"))
		},
		// No editor opens on a value it can't read.
		"v on the last row": func(t *testing.T, m *Model) {
			m.row = m.dataRowCount() - 1
			if _, cmd := m.handleKey(key("v")); cmd != nil || m.editing {
				t.Errorf("v started an editor (status %q)", m.statusMsg)
			}
		},
		"w": func(t *testing.T, m *Model) {
			m.dirty = true
			if _, cmd := m.handleKey(key("w")); cmd != nil {
				runCmd(t, m, cmd)
			}
		},
		"an edit, autosaved": func(t *testing.T, m *Model) {
			if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
				runCmd(t, m, cmd)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := openCutShort(t)
			cutTo(t, "t.csv", "")
			do(t, m)
			awaitReopenQuestion(t, m, "t.csv", m.totalUnsavedEdits())
			if got := readFile(t, "t.csv"); got != "" {
				t.Errorf("the file the other program cut is now %d bytes, want it left empty", len(got))
			}
		})
	}
}

// TestCutShort_SaveReadsOnlyTheRowsBeforeTheCut is t.csv cut to its first
// rows, as they were, and an edit to one of them saved: the save reads
// the rows still there, then finds the cut and is refused, the edit kept.
// A non-UTF-8 edit, which makes the save check the whole file is UTF-8
// first, and an ASCII one, which doesn't.
func TestCutShort_SaveReadsOnlyTheRowsBeforeTheCut(t *testing.T) {
	for _, value := range []string{"z", "é"} {
		t.Run(value, func(t *testing.T) {
			m := openCutShort(t)
			kept := cutShortRows()[:100]
			cutTo(t, "t.csv", kept)
			editAndAutosave(t, m, 1, 1, "name1", value)
			if !strings.Contains(m.statusMsg, "cut short") {
				t.Errorf("status %q, want the save refused as cut short", m.statusMsg)
			}
			if v, ok := m.overlay.Get(1, 1); !ok || v != value {
				t.Errorf("the edit is %q, %v; want it kept", v, ok)
			}
			if got := readFile(t, "t.csv"); got != kept {
				t.Errorf("the file is %d bytes, want the %d the other program left", len(got), len(kept))
			}
			awaitReopenQuestion(t, m, "t.csv", 1)
		})
	}
}

// TestCutShort_YReopensTheFile is "y" to the question: the file is read
// again as it is now, with the same -d, in a fresh view (no sort, no
// filter, the cursor at the top left), the unsaved edits of the old one
// dropped; an edit to it then saves over the new content.
func TestCutShort_YReopensTheFile(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", strings.ReplaceAll(cutShortRows(), ",", ";"))
	m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: ';'}, false)
	m.Init()
	filterFor(t, m, "name1")
	m.col = 1
	for range 2 { // descending
		_, cmd := m.handleKey(key("s"))
		runCmd(t, m, cmd)
	}
	m.handleKey(key("G"))
	// Read with "," as the delimiter, it would be 3 columns.
	cutTo(t, "t.csv", "id;name,x,y\n7;seven\n8;eight\n")
	// An edit made after the cut: its autosave can't read the old rows.
	if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
		runCmd(t, m, cmd)
	}
	awaitReopenQuestion(t, m, "t.csv", 1)

	_, cmd := m.handleKey(key("y"))
	if cmd != nil {
		runCmd(t, m, cmd)
	}
	waitIndexed(t, m)
	if m.mode != modeNormal {
		t.Fatalf("mode %v after y, want the grid", m.mode)
	}
	if n := m.dataRowCount(); n != 2 {
		t.Fatalf("%d data rows after y, want the 2 of the file now", n)
	}
	if v, _ := m.cellValue(m.dataRow(0), 1); v != "seven" {
		t.Errorf("row 1 reads %q, want \"seven\"", v)
	}
	if h, _, _ := m.headerFields(); strings.Join(h, "|") != "id|name,x,y" {
		t.Errorf("the header reads %q, want it split at ';'", h)
	}
	if m.sortCol >= 0 || m.filterQuery != "" || m.row != 0 || m.col != 0 || m.anyDirty() || m.totalUnsavedEdits() != 0 {
		t.Errorf("sort col %d, filter %q, row %d, col %d, dirty %v, %d unsaved; want a fresh view",
			m.sortCol, m.filterQuery, m.row, m.col, m.anyDirty(), m.totalUnsavedEdits())
	}
	if view := stripANSI(m.View().Content); !strings.Contains(view, "eight") || strings.Contains(view, "cut short") {
		t.Errorf("the screen doesn't show the file as it is now:\n%s", view)
	}

	editAndAutosave(t, m, 1, 1, "eight", "ocho")
	if got, want := readFile(t, "t.csv"), "id;name,x,y\n7;seven\n8;ocho\n"; got != want {
		t.Errorf("after an edit to the reopened file it holds %q, want %q (%s)", got, want, m.statusMsg)
	}
}

// TestCutShort_YOnAFileNowEmptyOrGone is "y" when the file is now empty,
// which opens with no rows, and when it is gone, which can't be opened:
// the view stays, the error said, and the edits kept.
func TestCutShort_YOnAFileNowEmptyOrGone(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		m := openCutShort(t)
		cutTo(t, "t.csv", "")
		m.handleKey(key("G"))
		m.View()
		awaitReopenQuestion(t, m, "t.csv", 0)
		if _, cmd := m.handleKey(key("y")); cmd != nil {
			runCmd(t, m, cmd)
		}
		if m.mode != modeNormal || m.dataRowCount() != 0 {
			t.Errorf("mode %v, %d rows; want the grid of the empty file", m.mode, m.dataRowCount())
		}
		m.View()
		if m.row0.file != nil {
			t.Error("the header row still holds the file closed, and its row index in memory")
		}
	})
	t.Run("gone", func(t *testing.T) {
		m := openCutShort(t)
		cutTo(t, "t.csv", "")
		if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
			runCmd(t, m, cmd)
		}
		awaitReopenQuestion(t, m, "t.csv", 1)
		if err := os.Remove("t.csv"); err != nil {
			t.Fatal(err)
		}
		if _, cmd := m.handleKey(key("y")); cmd != nil {
			runCmd(t, m, cmd)
		}
		if m.mode != modeNormal || !strings.Contains(m.statusMsg, "t.csv") {
			t.Errorf("mode %v, status %q; want the grid and the error naming t.csv", m.mode, m.statusMsg)
		}
		if v, ok := m.overlay.Get(0, 1); !ok || v != "z" {
			t.Errorf("the edit is %q, %v; want it kept", v, ok)
		}
	})
}

// TestCutShort_NKeepsTheView is "n" to the question: the view and the
// edits stay, the footer keeps saying the file was cut short, and a save
// is refused with the edit kept and the file left as the other program
// made it. "q" then quits through the usual question about unsaved edits.
func TestCutShort_NKeepsTheView(t *testing.T) {
	m := openCutShort(t)
	// After a save, t.csv is a new file and the one csvless reads is
	// gone from the directory: a cut can't reach it. So the edit comes
	// after the cut; its autosave finds it.
	cutTo(t, "t.csv", "")
	before, err := os.Stat("t.csv")
	if err != nil {
		t.Fatal(err)
	}
	if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
		runCmd(t, m, cmd)
	}
	awaitReopenQuestion(t, m, "t.csv", 1)

	m.handleKey(key("n"))
	m.handleKey(key("G"))
	m.handleKey(key("k"))
	if last := m.dataRowCount() - 1; m.mode != modeNormal || m.row != last-1 {
		t.Fatalf("mode %v, row %d after n, G and k; want the grid, row %d", m.mode, m.row, last-1)
	}
	if view := stripANSI(m.View().Content); !strings.Contains(view, "t.csv was cut short") {
		t.Errorf("the screen no longer says the file was cut short:\n%s", view)
	}

	if cmd := edit(m, 1, 1, "name1", "y"); cmd != nil {
		runCmd(t, m, cmd)
	}
	m.setStatus(statusNeutral, "")
	if _, cmd := m.handleKey(key("w")); cmd != nil {
		runCmd(t, m, cmd)
	}
	if want := "t.csv: save failed: " + csvindex.ErrCutShort.Error(); !strings.Contains(m.statusMsg, want) {
		t.Errorf("status after w is %q, want %q", m.statusMsg, want)
	}
	for _, c := range []struct {
		row   int
		value string
	}{{0, "z"}, {1, "y"}} {
		if v, ok := m.overlay.Get(c.row, 1); !ok || v != c.value {
			t.Errorf("the edit of row %d is %q, %v; want %q kept", c.row, v, ok, c.value)
		}
	}
	after, err := os.Stat("t.csv")
	if err != nil || !os.SameFile(before, after) || after.Size() != 0 {
		t.Errorf("t.csv after w: %v, %v; want the same empty file", after, err)
	}

	m.handleKey(key("q"))
	if m.mode != modeConfirmQuit {
		t.Fatalf("mode %v after q with unsaved edits, want the quit question", m.mode)
	}
	if _, cmd := m.handleKey(key("y")); cmd == nil || !isQuit(cmd) {
		t.Error("y to the quit question doesn't quit")
	}
}

// TestCutShort_QQuits is "q" to the question: with no unsaved edit it
// quits; with one it asks first, as "q" always does.
func TestCutShort_QQuits(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%v", edited), func(t *testing.T) {
			m := openCutShort(t)
			cutTo(t, "t.csv", "")
			if edited {
				if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
					runCmd(t, m, cmd)
				}
			}
			m.handleKey(key("G"))
			m.View()
			unsaved := 0
			if edited {
				unsaved = 1
			}
			awaitReopenQuestion(t, m, "t.csv", unsaved)
			_, cmd := m.handleKey(key("q"))
			if !edited {
				if cmd == nil || !isQuit(cmd) {
					t.Error("q doesn't quit")
				}
				return
			}
			if m.mode != modeConfirmQuit || (cmd != nil && isQuit(cmd)) {
				t.Fatalf("mode %v, quit %v; want the quit question and no quit", m.mode, cmd != nil && isQuit(cmd))
			}
		})
	}
}

// TestCutShort_WaitsForAnOpenPrompt is the cut found while the search
// line is open: the question waits until it closes, and the keys typed
// meanwhile go to the search line.
func TestCutShort_WaitsForAnOpenPrompt(t *testing.T) {
	m := openCutShort(t)
	cutTo(t, "t.csv", "")
	m.handleKey(key("G"))
	m.handleKey(key("/"))
	m.View()
	deliverCutNotice(t, m)
	if m.mode != modeSearch {
		t.Fatalf("mode %v, want the search line still open", m.mode)
	}
	m.handleKey(key("y"))
	if m.input.Value() != "y" {
		t.Errorf("the search line holds %q, want the y typed", m.input.Value())
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v after the search line closed, want the reopen question", m.mode)
	}
}

// TestCutShort_OneOfSeveralFiles is `csvless a.csv b.csv`. A notice about
// a.csv that arrives once b.csv is on screen asks nothing there, and asks
// when a.csv is shown again; "y" reopens a.csv, and gt/gT back to it
// shows the reopened file with b.csv's edit kept. b.csv cut short while
// off screen asks when it is shown.
func TestCutShort_OneOfSeveralFiles(t *testing.T) {
	_, m := newTestFilesModel(t, cutShortRows(), cutShortRows())
	m.Init()
	cutTo(t, "a.csv", "id,name\n1,new-a\n")
	// A search on a.csv finds the cut, and b.csv is shown before the
	// program hears of it.
	m.handleKey(key("/"))
	m.input.SetValue("name39999")
	_, search := m.handleSearchKey(keyEnter())
	found := search()
	switchTo(t, m, 1)
	// An edit to b.csv its save leaves unsaved: b.csv is read-only. A
	// save that landed would put a new b.csv in place of the one shown,
	// and a cut of that couldn't reach the one shown.
	if err := os.Chmod("b.csv", 0o444); err != nil {
		t.Fatal(err)
	}
	_, save := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 1, original: "name0", value: "b-edit"})
	runCmd(t, m, save)
	if !m.dirty {
		t.Fatalf("b.csv's edit was saved (%s)", m.statusMsg)
	}
	m.Update(found)
	deliverCutNotice(t, m)
	if m.mode != modeNormal {
		t.Fatalf("mode %v on b.csv after a.csv's notice, want the grid", m.mode)
	}
	switchTo(t, m, 0)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v back on a.csv, want the reopen question", m.mode)
	}
	if _, cmd := m.handleKey(key("y")); cmd != nil {
		runCmd(t, m, cmd)
	}
	waitIndexed(t, m)

	if err := os.Chmod("b.csv", 0o644); err != nil {
		t.Fatal(err)
	}
	cutTo(t, "b.csv", "")
	switchTo(t, m, 1)
	switchTo(t, m, 0)
	if v, _ := m.cellValue(m.dataRow(0), 1); v != "new-a" || m.dataRowCount() != 1 {
		t.Errorf("a.csv after gt, gT reads %q in %d rows, want the reopened file", v, m.dataRowCount())
	}
	switchTo(t, m, 1)
	if v, ok := m.overlay.Get(0, 1); !ok || v != "b-edit" {
		t.Errorf("b.csv's edit is %q, %v; want it kept", v, ok)
	}
	m.handleKey(key("G"))
	m.View()
	awaitReopenQuestion(t, m, "b.csv", 1)
}

// TestCutShort_PipedInputIsNotReopened is `cat t.csv | csvless` with the
// temp file holding stdin cut short: the reads past the cut go on, and
// there is no file to reopen, so nothing asks.
func TestCutShort_PipedInputIsNotReopened(t *testing.T) {
	m, finish := newGrowingTestModel(t, cutShortRows())
	finish()
	cutTo(t, m.filename, "")
	m.handleKey(key("G"))
	m.View()
	searchFor(t, m, "name39999")
	m.View()
	if m.mode != modeNormal || strings.Contains(stripANSI(m.View().Content), "y: reopen") {
		t.Errorf("mode %v; want no question about piped input", m.mode)
	}
}

// switchTo moves to file i with gt/gT, as the user does.
func switchTo(t *testing.T, m *Model, i int) {
	t.Helper()
	m.handleKey(key("g"))
	if i > m.sheetIndex {
		m.handleKey(key("t"))
	} else {
		m.handleKey(key("T"))
	}
	if m.sheetIndex != i {
		t.Fatalf("on file %d, want %d (%s)", m.sheetIndex, i, m.statusMsg)
	}
}

// TestCutShort_RepeatedSearchFindsTheCut is "/" finding a match before
// the cut, then "n" searching on past it once the file is cut short.
func TestCutShort_RepeatedSearchFindsTheCut(t *testing.T) {
	m := openCutShort(t)
	searchFor(t, m, "name1")
	if m.row != 1 {
		t.Fatalf("/name1 moved to row %d, want 1 (%s)", m.row, m.statusMsg)
	}
	cutTo(t, "t.csv", "")
	if _, cmd := m.handleKey(key("n")); cmd != nil {
		runCmd(t, m, cmd)
	}
	awaitReopenQuestion(t, m, "t.csv", 0)
}

// TestCutShort_WhileIndexing is a large file cut to its first rows, as
// they were, while csvless is still indexing it in the background: the
// indexer finds the cut, the question is asked without the user reading
// anything past it, and after "n" the rows before the cut still show.
func TestCutShort_WhileIndexing(t *testing.T) {
	t.Chdir(t.TempDir())
	content := "h\n" + strings.Repeat("1234567\n", 4_000_000)
	var m *Model
	var f *csvindex.File
	t.Cleanup(func() { _ = f.Close() })
	for try := 1; ; try++ {
		writeSJIS(t, "t.csv", content)
		var err error
		if f, err = csvindex.Open("t.csv", csvindex.Options{}); err != nil {
			t.Fatal(err)
		}
		m = New("t.csv", "t.csv", f, true, false, false, false)
		m.width, m.height = 80, 10
		m.Init()
		// One truncate, as the file was up to there: cutTo empties the file
		// before writing, and the indexer may find it empty.
		if err := os.Truncate("t.csv", 2+8*5); err != nil {
			testenv.SkipIfMapped(t, err)
			t.Fatal(err)
		}
		if !f.Indexed() || isCut(f) {
			break
		}
		// The indexer was done before the cut, with nothing left to find.
		if try == 20 {
			t.Skip("the file is always indexed before it is cut")
		}
		_ = f.Close()
		if err := os.Remove("t.csv"); err != nil {
			t.Fatal(err)
		}
	}
	awaitReopenQuestion(t, m, "t.csv", 0)
	m.handleKey(key("n"))
	for dr := range 5 {
		if v, ok := m.cellValue(dr, 0); !ok || v != "1234567" {
			t.Errorf("row %d before the cut reads %q, %v", dr+1, v, ok)
		}
	}
}

// TestCutShort_FileOfOnePage is a small file, all of it in one page, cut
// short: nothing faults there, and the rows past the cut were shown as
// NUL bytes with no question asked.
func TestCutShort_FileOfOnePage(t *testing.T) {
	t.Chdir(t.TempDir())
	content := cutShortRows()[:1000]
	writeSJIS(t, "t.csv", content)
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	m.Init()
	cutTo(t, "t.csv", content[:100])
	m.handleKey(key("G"))
	if view := m.View().Content; strings.Contains(view, "\x00") {
		t.Errorf("the screen shows NUL bytes:\n%q", view)
	}
	awaitReopenQuestion(t, m, "t.csv", 0)
}

// TestCutShort_HidesTheRowAcrossTheCut is t.csv cut to its first rows, as
// they were, the cut inside a row. After "n" the rows before the cut
// show, and the row across it is not shown: what is left of it is not
// the row, and reading on past the end of the file gives bytes that were
// never in it.
func TestCutShort_HidesTheRowAcrossTheCut(t *testing.T) {
	m := openCutShort(t)
	// "id,name\n", then rows 0-9 of 8 bytes and 10 of 10 end at 98;
	// row 11, "11,name11\n", is cut after "11".
	cutTo(t, "t.csv", cutShortRows()[:100])
	m.handleKey(key("G"))
	m.View()
	deliverCutNotice(t, m)
	m.handleKey(key("n"))
	m.handleKey(key("g"))
	m.handleKey(key("g"))
	// Down to row 11: the screen shows rows 3 to 11.
	for range 11 {
		m.handleKey(key("j"))
	}
	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "name10") || strings.Contains(view, "\x00") || strings.Contains(view, "name11") {
		t.Errorf("want row 10 shown and row 11 not:\n%q", view)
	}
	if !strings.Contains(view, "t.csv was cut short: 1 rows not shown") {
		t.Errorf("the footer doesn't count the row not shown:\n%s", view)
	}
}

// TestCutShort_NoticeFitsBesideALongPath is the notice kept after "n" on
// an 80-column screen, the file opened by a long path: it names the file
// by its name, so it fits beside the path the footer shows.
func TestCutShort_NoticeFitsBesideALongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("long-directory-name-", 4))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "t.csv")
	writeSJIS(t, path, cutShortRows())
	m := openWithOptions(t, path, csvindex.Options{}, false)
	m.width = 80
	cutTo(t, path, "")
	m.handleKey(key("G"))
	m.View()
	deliverCutNotice(t, m)
	m.handleKey(key("n"))
	if view := stripANSI(m.View().Content); !strings.Contains(view, "t.csv was cut short") {
		t.Errorf("the footer doesn't say t.csv was cut short:\n%s", view)
	}
}

// TestCutShort_AsksAgainAfterAReopen is the reopened file cut short too:
// the command the first notice leaves running brings the second, found
// while drawing the screen, and the question is asked again.
func TestCutShort_AsksAgainAfterAReopen(t *testing.T) {
	m := openCutShort(t)
	first := m.waitCutShort()
	cutTo(t, "t.csv", "")
	m.handleKey(key("G"))
	m.View()
	_, again := m.Update(first())
	if again == nil {
		t.Fatal("the notice leaves nothing waiting for the next")
	}
	cutTo(t, "t.csv", cutShortRows())
	if _, cmd := m.handleKey(key("y")); cmd != nil {
		runCmd(t, m, cmd)
	}
	waitIndexed(t, m)

	cutTo(t, "t.csv", "")
	m.row = m.dataRowCount() - 1
	m.View()
	got := make(chan tea.Msg, 1)
	go func() { got <- again() }()
	select {
	case msg := <-got:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatal("no notice of the second cut")
	}
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v, want the reopen question", m.mode)
	}
}

// TestCutShort_SwitchLandingUnderTheQuestion is `csvless a.csv b.csv`
// with "gt" to b.csv still opening when a.csv is found cut short. The
// question about a.csv opens; when b.csv lands on screen under it, the
// question goes, and "y" can't reopen b.csv and drop its edits. Back on
// a.csv, the question is asked again.
func TestCutShort_SwitchLandingUnderTheQuestion(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, p := range []string{"a.csv", "b.csv"} {
		writeSJIS(t, p, cutShortRows())
	}
	set, err := fileset.Open([]string{"a.csv", "b.csv"}, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if f, ready, _ := set.Sheet(0); ready && f.Indexed() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a.csv never opened")
		}
	}
	m := NewFiles(set, true, false, false)
	m.width, m.height = 80, 10
	m.Init()

	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.pendingSheet != 1 {
		t.Fatalf("b.csv opened at once (pending %d); the test needs it opening", m.pendingSheet)
	}
	cutTo(t, "a.csv", "")
	m.row = m.dataRowCount() - 1
	m.View()
	deliverCutNotice(t, m)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v, want the question about a.csv", m.mode)
	}
	for deadline := time.Now().Add(5 * time.Second); m.sheetIndex != 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("b.csv never landed")
		}
		m.Update(tickMsg{})
	}
	if m.mode == modeConfirmReopen {
		t.Fatalf("the question about a.csv is left over b.csv:\n%s", stripANSI(m.View().Content))
	}
	switchTo(t, m, 0)
	if m.mode != modeConfirmReopen {
		t.Fatalf("mode %v back on a.csv, want the question", m.mode)
	}
}

// TestCutShort_CursorStaysOnItsRowAmongRowsNotShown is a sorted view,
// after "n", with a row not shown above the cursor's: the cursor is drawn
// on the row it is on, which y, v and U act on, not on the row below.
func TestCutShort_CursorStaysOnItsRowAmongRowsNotShown(t *testing.T) {
	m := openCutShort(t)
	for range 2 { // descending: the rows past the cut come first
		_, cmd := m.handleKey(key("s"))
		runCmd(t, m, cmd)
	}
	// Rows 0 to 10 end before byte 100 (see HidesTheRowAcrossTheCut).
	cutTo(t, "t.csv", cutShortRows()[:100])
	m.View() // the top rows, past the cut
	deliverCutNotice(t, m)
	m.handleKey(key("n"))
	// The first row shown below one that isn't.
	p := m.dataRowCount() - 1
	for ; p > 0; p-- {
		_, ok := m.cellValue(m.dataRow(p), 1)
		_, above := m.cellValue(m.dataRow(p-1), 1)
		if ok && !above {
			break
		}
	}
	want, _ := m.cellValue(m.dataRow(p), 1)
	m.viewportTop, m.row, m.col = p-1, p, 1
	for _, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "\x1b[7m") {
			if !strings.Contains(stripANSI(line), want) {
				t.Errorf("the cursor is drawn on %q, want the row of %q", stripANSI(line), want)
			}
			return
		}
	}
	t.Fatal("no cursor on screen")
}

// TestCutShort_DrawingAgainFindsTheCut is a file emptied while every row on
// the screen is one already read: drawing the screen again still finds the
// cut, by the header, and asks.
func TestCutShort_DrawingAgainFindsTheCut(t *testing.T) {
	m := openCutShort(t)
	m.View()
	cutTo(t, "t.csv", "")
	m.View()
	awaitReopenQuestion(t, m, "t.csv", 0)
}
