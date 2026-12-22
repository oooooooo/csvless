package tui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// settlePreview requests a preview of m's current edits if none is on its
// way, waits for its result and hands it to m, as the program's receive
// command would. It returns the commands of actions that were waiting for
// the result.
func settlePreview(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	m.requestPreview()
	var cmds []tea.Cmd
	for !m.previewReady() {
		select {
		case r := <-m.previewer.Results():
			cmds = append(cmds, m.acceptPreview(r))
		case <-time.After(10 * time.Second):
			t.Fatal("no formula preview within 10s")
		}
	}
	return tea.Batch(cmds...)
}

// TestPreview_EditDoesNotWaitForTheCalculation covers input freezing after
// an edit: the grid calculated edited formulas while drawing, on a fresh
// copy of the workbook that takes about 220 ms to open for 100,000 cells
// (1.1 s for 500,000), so every edit froze the screen that long. The
// calculation now runs in the background and the cell says so meanwhile.
func TestPreview_EditDoesNotWaitForTheCalculation(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t) // B1 = 100, B2 = =B1+50; no header
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})

	if got, _ := m.cellValue(1, 1); got != previewPendingText {
		t.Errorf("cellValue right after the edit = %q, want %q", got, previewPendingText)
	}
	if view := stripANSI(m.View().Content); !strings.Contains(view, "calc") {
		t.Errorf("the grid does not show the formula is being calculated:\n%s", view)
	}
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 1); got != "1099" {
		t.Errorf("cellValue once calculated = %q, want 1099", got)
	}
	if view := stripANSI(m.View().Content); !strings.Contains(view, "1099") {
		t.Errorf("the grid does not show the result once calculated:\n%s", view)
	}
}

// TestPreview_ResultForOlderEditsIsNotShown covers a result arriving after
// further edits: it was calculated from the edits as they were, so it
// must not be shown for the edits as they are.
func TestPreview_ResultForOlderEditsIsNotShown(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+1"})
	old := m.previewGen
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+1", value: "=B1+2"})

	m.Update(previewResultMsg{result: previewResultFor(old, 1, 1, "101")})
	if got, _ := m.cellValue(1, 1); got != previewPendingText {
		t.Errorf("after an older edit's result, cellValue = %q, want %q", got, previewPendingText)
	}
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 1); got != "102" {
		t.Errorf("cellValue once calculated = %q, want 102", got)
	}
}

// TestPreview_CopyWaitsForTheResult covers y on a formula still being
// calculated: it copies the result once there is one, not the
// placeholder.
func TestPreview_CopyWaitsForTheResult(t *testing.T) {
	var copied []string
	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error {
		copied = append(copied, text)
		return nil
	}
	t.Cleanup(func() { clipboardWrite = old })

	m := newTestWorkbookModelWithFormula(t)
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})
	m.row, m.col = 1, 1
	m.copyCellToClipboard()
	if len(copied) != 0 {
		t.Fatalf("copied %q before the formula was calculated", copied)
	}
	m.row = 0 // moving on does not change which cell is copied
	runClipboardCmd(t, m, settlePreview(t, m))
	if len(copied) != 1 || copied[0] != "1099" {
		t.Errorf("copied %q, want [1099]", copied)
	}
}

// TestPreview_ScanWaitsForTheResult covers sorting while a formula is
// being calculated: the sort runs once the result is in, on the result.
func TestPreview_ScanWaitsForTheResult(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"1"}, {"20"}}}, []string{"one"})
	for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("sheet never finished indexing")
		}
	}
	m.indexingDone = true
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: "=1+8"})
	if cmd := m.toggleSort(); cmd != nil {
		t.Fatal("the sort started before the formula was calculated")
	}
	cmd := settlePreview(t, m)
	if cmd == nil {
		t.Fatal("the sort did not start once the formula was calculated")
	}
	m.Update(cmd())
	if got := m.order.sort; len(got) != 2 || got[0] != 0 {
		t.Errorf("ascending order = %v, want [0 1] (9 before 20)", got)
	}
}

// previewResultFor is a result of generation gen giving sheet 0's data row
// row, column col the value value.
func previewResultFor(gen uint64, row, col int, value string) xlsxindex.PreviewResult {
	return xlsxindex.PreviewResult{Generation: gen, Values: map[xlsxindex.PreviewCell]xlsxindex.PreviewValue{
		{Sheet: 0, Row: row, Col: col}: {Value: value},
	}}
}

// eventLoop runs commands and their messages the way the program does:
// each command on a goroutine of its own, since the preview receiver
// blocks, and each message through m.Update on the test's goroutine. One
// loop serves a whole test, as the program's serves a whole session: a
// receiver armed earlier still delivers to it.
type eventLoop struct {
	t    *testing.T
	m    *Model
	msgs chan tea.Msg
}

func newEventLoop(t *testing.T, m *Model) *eventLoop {
	return &eventLoop{t: t, m: m, msgs: make(chan tea.Msg, 16)}
}

func (l *eventLoop) start(cmd tea.Cmd) {
	if cmd != nil {
		go func() { l.msgs <- cmd() }()
	}
}

// update sends msg through m.Update and starts the command it returns.
func (l *eventLoop) update(msg tea.Msg) {
	_, cmd := l.m.Update(msg)
	l.start(cmd)
}

// until handles messages until done reports true.
func (l *eventLoop) until(done func() bool) {
	l.t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case msg := <-l.msgs:
			switch msg := msg.(type) {
			case nil:
			case tea.BatchMsg:
				for _, c := range msg {
					l.start(c)
				}
			default:
				l.update(msg)
			}
		case <-deadline:
			l.t.Fatal("the commands did not get there within 10s")
		}
	}
}

// TestPreview_ResultsArriveThroughTheProgramsCommands covers the receive
// command Update returns: settlePreview reads results itself, so without
// this a receiver that never fired or was never armed again would pass
// every test while formulas stayed "calculating…" in the program. Two
// quick edits make the first result arrive stale.
func TestPreview_ResultsArriveThroughTheProgramsCommands(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	loop := newEventLoop(t, m)
	shows := func(want string) func() bool {
		return func() bool {
			v, _ := m.cellValue(1, 1)
			return v == want
		}
	}
	loop.update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+1"})
	loop.update(editorFinishedMsg{row: 1, col: 1, original: "=B1+1", value: "=B1+2"})
	loop.until(shows("102"))
	loop.update(editorFinishedMsg{row: 1, col: 1, original: "=B1+2", value: "=B1+3"})
	loop.until(shows("103"))
}

// TestPreview_LatestCopyWins covers y pressed again while an earlier y
// waits for a formula: the earlier copy landed last and replaced the
// newer one on the clipboard.
func TestPreview_LatestCopyWins(t *testing.T) {
	var copied []string
	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error {
		copied = append(copied, text)
		return nil
	}
	t.Cleanup(func() { clipboardWrite = old })

	m := newTestWorkbookModelWithFormula(t) // B1 = 100
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})
	m.row, m.col = 1, 1
	m.copyCellToClipboard() // waits
	m.row = 0
	runClipboardCmd(t, m, m.copyCellToClipboard()) // B1, copied at once
	runClipboardCmd(t, m, settlePreview(t, m))     // a copy left waiting runs here
	if len(copied) != 1 || copied[0] != "100" {
		t.Errorf("clipboard writes = %q, want only [100]", copied)
	}
}

// TestPreview_ResultKeepsTheCursorsColumn covers a result arriving while
// the cursor sits in a column only an off-screen row has (xlsx trims
// trailing empty cells, so rows differ in length): taking the result in
// forgot the widest row seen, View sliced columns past the end, and the
// program crashed with the unsaved edits.
func TestPreview_ResultKeepsTheCursorsColumn(t *testing.T) {
	rows := [][]string{{"h"}, {"a", "b", "c", "d"}}
	for range 40 {
		rows = append(rows, []string{"x"})
	}
	m := newTestWorkbookModel(t, map[string][][]string{"one": rows}, []string{"one"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "=1+1"})
	_ = m.View()
	for _, k := range []string{"l", "l", "l", "G"} {
		m.Update(key(k))
		_ = m.View()
	}
	settlePreview(t, m)
	_ = m.View()
	if m.col != 3 {
		t.Errorf("cursor column = %d, want 3", m.col)
	}
}

// TestPreview_VisitingASheetCalculatesNothing covers the first visit to
// another sheet: it gets an empty set of edits, which changed the edits'
// key, so the whole workbook was calculated again and the formulas read
// "calculating…" on coming back.
func TestPreview_VisitingASheetCalculatesNothing(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"1"}},
		"two": {{"h"}, {"2"}},
	}, []string{"one", "two"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: "=1+1"})
	settlePreview(t, m)
	gen := m.previewGen
	m.switchSheet(1)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.switchSheet(-1)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	if m.previewGen != gen {
		t.Errorf("visiting another sheet requested %d previews", m.previewGen-gen)
	}
	if got, _ := m.cellValue(0, 0); got != "2" {
		t.Errorf("back on the first sheet the formula reads %q, want 2", got)
	}
}

// TestPreview_UndoBeforeTheResultForgetsThePlaceholdersWidth covers U on
// a formula still being calculated: nothing is left to calculate, but the
// column stayed as wide as "calculating…".
func TestPreview_UndoBeforeTheResultForgetsThePlaceholdersWidth(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: "=1+1"})
	_ = m.View()
	m.row, m.col = 0, 0
	m.Update(key("U"))
	_ = m.View()
	if len(m.colWidthSeen) > 0 && m.colWidthSeen[0] >= len(previewPendingText)-2 {
		t.Errorf("column 0 is still %d cells wide after U", m.colWidthSeen[0])
	}
}

// TestPreview_EditKeepsTheColumnWidthsSeen covers widths after an edit:
// taking a preview in forgot every column's widest content seen, so
// columns widened by rows scrolled past shrank back on any xlsx edit,
// even a plain value. Only a column showing the placeholder may differ,
// and it must not keep the placeholder's width.
func TestPreview_EditKeepsTheColumnWidthsSeen(t *testing.T) {
	rows := [][]string{{"id", "name", "f"}}
	for i := range 40 {
		rows = append(rows, []string{"1", "a", "1"})
		if i == 39 {
			rows[len(rows)-1][1] = "a-very-long-name"
		}
	}
	m := newTestWorkbookModel(t, map[string][][]string{"one": rows}, []string{"one"})
	_ = m.View()
	m.Update(key("G"))
	_ = m.View()
	m.Update(key("<"))
	_ = m.View()
	seen := slices.Clone(m.colWidthSeen)

	m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: "2"})
	settlePreview(t, m)
	_ = m.View()
	if !slices.Equal(m.colWidthSeen, seen) {
		t.Errorf("after a plain edit, widths seen = %v, want %v", m.colWidthSeen, seen)
	}

	m.Update(editorFinishedMsg{row: 1, col: 2, original: "1", value: "=1+1"})
	_ = m.View() // shows the placeholder in column 2
	settlePreview(t, m)
	_ = m.View()
	if m.colWidthSeen[1] != seen[1] || m.colWidthSeen[2] >= len(previewPendingText)-2 {
		t.Errorf("after a formula edit, widths seen = %v, want name's %d kept and f's narrow", m.colWidthSeen, seen[1])
	}
}

// TestPreview_SortOfAnotherColumnDoesNotWait covers s on a column without
// a pending formula: it waited for every formula on the sheet, though it
// reads only its own column.
func TestPreview_SortOfAnotherColumnDoesNotWait(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"a", "b"}, {"2", "x"}, {"1", "y"}}}, []string{"one"})
	for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("sheet never finished indexing")
		}
	}
	m.indexingDone = true
	m.Update(editorFinishedMsg{row: 0, col: 1, original: "x", value: "=1+1"})
	m.col = 0
	if cmd := m.toggleSort(); cmd == nil {
		t.Error("sorting column a waited for column b's formula")
	}
	if cmd := m.toggleSum(); cmd == nil {
		t.Error("profiling column a waited for column b's formula")
	}
}

// TestPreview_PendingColumnRemembersItsRealContent covers a column with a
// formula being calculated: its widths were not remembered at all
// meanwhile, so a long value scrolled past then was forgotten and the
// column narrowed again. Only the placeholder is left out.
func TestPreview_PendingColumnRemembersItsRealContent(t *testing.T) {
	rows := [][]string{{"id", "f"}}
	for range 40 {
		rows = append(rows, []string{"1", "x"})
	}
	rows[40][1] = "a-really-very-long-value-here"
	m := newTestWorkbookModel(t, map[string][][]string{"one": rows}, []string{"one"})
	_ = m.View()
	m.Update(editorFinishedMsg{row: 0, col: 1, original: "x", value: "=1+1"})
	m.Update(key("G"))
	_ = m.View()
	m.Update(key("<"))
	_ = m.View()
	settlePreview(t, m)
	_ = m.View()
	if want := len("a-really-very-long-value-here"); len(m.colWidthSeen) < 2 || m.colWidthSeen[1] < want {
		t.Errorf("widths seen = %v, want column f at least %d", m.colWidthSeen, want)
	}
}
