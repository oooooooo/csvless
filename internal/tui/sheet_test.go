package tui

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// ansiEscapePattern strips ANSI SGR codes (cursor reverse-video, column
// colors) from a rendered View so tests can locate cell text by plain
// string offset without the escape sequences shifting positions.
var ansiEscapePattern = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string {
	return ansiEscapePattern.ReplaceAllString(s, "")
}

// writeTestWorkbook builds an .xlsx file with sheets named (in order) and
// containing the given rows, returning its path.
func writeTestWorkbook(t *testing.T, sheets map[string][][]string, order []string) string {
	t.Helper()

	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })

	for i, name := range order {
		if i == 0 {
			if err := xf.SetSheetName("Sheet1", name); err != nil {
				t.Fatalf("SetSheetName: %v", err)
			}
		} else if _, err := xf.NewSheet(name); err != nil {
			t.Fatalf("NewSheet(%q): %v", name, err)
		}
		for r, row := range sheets[name] {
			for c, val := range row {
				cell, err := excelize.CoordinatesToCellName(c+1, r+1)
				if err != nil {
					t.Fatalf("CoordinatesToCellName: %v", err)
				}
				if err := xf.SetCellStr(name, cell, val); err != nil {
					t.Fatalf("SetCellStr(%q,%q): %v", name, cell, err)
				}
			}
		}
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	return path
}

func newTestWorkbookModel(t *testing.T, sheets map[string][][]string, order []string) *Model {
	t.Helper()
	path := writeTestWorkbook(t, sheets, order)
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	// Sheet 0 is guaranteed ready synchronously by xlsxindex.Open, but the
	// rest load in the background (see its doc) — wait for all of them so
	// tests that press gt/gT right away exercise the immediate-switch
	// path deterministically. Wait for their indexes too: a sort, a filter
	// or a profile is refused before that. TestUpdate_TickMsgCompletesPendingSheetSwitch
	// covers the still-loading case separately.
	deadline := time.Now().Add(2 * time.Second * raceSlowdown)
	for i := range wb.Len() {
		for {
			f, ready, err := wb.Sheet(i)
			if err != nil {
				t.Fatalf("loading sheet %d: %v", i, err)
			}
			if ready && f.Indexed() {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("sheet %d never finished loading", i)
			}
			time.Sleep(time.Millisecond)
		}
	}

	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest) // before wb.Close: cleanups run last-registered first
	m.width, m.height = 80, 10
	return m
}

func TestSwitchSheet_NextAndPrevCycleViaGtGT(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}, {"b"}},
		"two": {{"h"}, {"x"}},
	}, []string{"one", "two"})

	if m.sheetIndex != 0 {
		t.Fatalf("sheetIndex = %d, want 0", m.sheetIndex)
	}

	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 1 {
		t.Fatalf("after gt, sheetIndex = %d, want 1", m.sheetIndex)
	}

	// gt wraps around past the last sheet.
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 0 {
		t.Fatalf("after second gt (wrap), sheetIndex = %d, want 0", m.sheetIndex)
	}

	m.handleKey(key("g"))
	m.handleKey(key("T"))
	if m.sheetIndex != 1 {
		t.Fatalf("after gT (wrap backward), sheetIndex = %d, want 1", m.sheetIndex)
	}
}

// TestSwitchSheet_CountedGtJumpsDirectly covers "<n>gt": vim's own
// {count}gt semantics, an absolute jump to the n-th (1-based) sheet rather
// than a step relative to the current one — unlike a bare "gt", which
// TestSwitchSheet_NextAndPrevCycleViaGtGT already covers.
func TestSwitchSheet_CountedGtJumpsDirectly(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"b"}},
		"three": {{"h"}, {"c"}},
	}, []string{"one", "two", "three"})

	m.handleKey(key("3"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 2 {
		t.Fatalf("after 3gt, sheetIndex = %d, want 2 (\"three\")", m.sheetIndex)
	}

	// From "three", jump straight to "one" — not a relative step, and not
	// wrapping the way a bare "gt" would.
	m.handleKey(key("1"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 0 {
		t.Fatalf("after 1gt, sheetIndex = %d, want 0 (\"one\")", m.sheetIndex)
	}
}

// TestSwitchSheet_CountedGtOutOfRangeClamps matches <n>G's own
// clamp-not-error convention for an out-of-bounds count.
func TestSwitchSheet_CountedGtOutOfRangeClamps(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	m.handleKey(key("9"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 1 {
		t.Fatalf("after 9gt (only 2 sheets), sheetIndex = %d, want 1 (clamped to the last sheet)", m.sheetIndex)
	}

	// A count can never actually reach 0 through real keystrokes — vi
	// convention treats a bare leading "0" as LineStart, not the start of a
	// count (see handleKey's digit-accumulation guard), so "0gt" isn't a
	// reachable key sequence any more than "0G" is. switchToSheet's clamp
	// is exercised directly instead, as the defensive lower bound it is.
	m.sheetIndex = 1
	m.switchToSheet(0)
	if m.sheetIndex != 0 {
		t.Fatalf("switchToSheet(0), sheetIndex = %d, want 0 (clamped to the first sheet)", m.sheetIndex)
	}
}

// TestSwitchSheet_CountedGtCountsOnlyVisibleSheets covers <n>gt agreeing
// with the numbering the tab strip itself shows (see visibleSheetsForTabs):
// a hidden sheet has no number of its own, so counting it would make "2gt"
// name a different sheet than "2:..." in the tab strip.
func TestSwitchSheet_CountedGtCountsOnlyVisibleSheets(t *testing.T) {
	path := writeTestWorkbookWithHidden(t, map[string]bool{"two": true}, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"x"}},
		"three": {{"h"}, {"y"}},
	}, []string{"one", "two", "three"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for i := 1; i < wb.Len(); i++ {
		for {
			if _, ready, _ := wb.Sheet(i); ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("sheet %d never finished loading", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	// "2gt" should land on the 2nd VISIBLE sheet ("three", real index 2),
	// not the 2nd sheet overall (the hidden "two", real index 1).
	m.handleKey(key("2"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 2 {
		t.Fatalf("after 2gt, sheetIndex = %d, want 2 (\"three\", the 2nd visible sheet)", m.sheetIndex)
	}
}

// TestSwitchSheet_CountedGtReachesSheetOutsideTabWindow covers a real
// report's underlying need: with enough sheets that the tab strip's own
// windowing (footerSheetTabs) can't show them all even at the real
// terminal width View now gives it (see the "g"-pending case in View's
// switch), a sheet nowhere in that visible window must still be directly
// reachable by number. switchToSheet reads visibleSheetsForTabs' indices
// straight from the workbook, never from what footerSheetTabs decided to
// render, so this was already true before the tab strip's width grew —
// this test just pins it down explicitly at a width narrow enough to
// force the windowing to kick in.
func TestSwitchSheet_CountedGtReachesSheetOutsideTabWindow(t *testing.T) {
	const n = 20
	sheets := make(map[string][][]string, n)
	order := make([]string, n)
	for i := range n {
		name := fmt.Sprintf("Sheet%d", i+1)
		order[i] = name
		sheets[name] = [][]string{{"h"}, {"a"}}
	}
	m := newTestWorkbookModel(t, sheets, order)
	m.width, m.height = 40, 10

	m.handleKey(key("g"))
	tabs := footerOf(t, m)
	if strings.Contains(tabs, "Sheet20") {
		t.Fatalf("tab strip = %q, want Sheet20 outside the narrow window (test assumption broken)", tabs)
	}
	// That lone "g" left m.pending = "g", buffered toward "gg"/"gt"/"gT" —
	// clear it before starting the real "20gt" sequence below, or the
	// first digit's "g" would complete a stray "gg" instead of following
	// the count.
	m.pending = ""

	m.handleKey(key("2"))
	m.handleKey(key("0"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != n-1 {
		t.Errorf("after 20gt, sheetIndex = %d, want %d (\"Sheet20\"), even though it wasn't shown in the tab strip", m.sheetIndex, n-1)
	}
}

// TestSwitchSheet_CountedGTStepsBackwardRelative covers real vim's own
// gt/gT asymmetry: unlike {count}gt (an absolute jump), {count}gT moves
// backward count tab pages — relative to wherever the cursor already is.
func TestSwitchSheet_CountedGTStepsBackwardRelative(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"b"}},
		"three": {{"h"}, {"c"}},
		"four":  {{"h"}, {"d"}},
	}, []string{"one", "two", "three", "four"})
	file, ready, err := m.workbook.Sheet(3) // start on "four"
	if !ready {
		t.Fatal("sheet 3 (\"four\") not ready — newTestWorkbookModel should have waited for it")
	}
	m.applySheet(3, file, err)

	m.handleKey(key("2"))
	m.handleKey(key("g"))
	m.handleKey(key("T"))
	if m.sheetIndex != 1 {
		t.Fatalf("after 2gT from \"four\", sheetIndex = %d, want 1 (\"two\", two steps back)", m.sheetIndex)
	}

	// Backward relative also wraps, same as an uncounted gT.
	m.handleKey(key("3"))
	m.handleKey(key("g"))
	m.handleKey(key("T"))
	if m.sheetIndex != 2 {
		t.Fatalf("after 3gT from \"two\" (wrapping), sheetIndex = %d, want 2 (\"three\")", m.sheetIndex)
	}
}

// TestSwitchSheet_CountedGtGTNoopOnPlainCSVAndSingleSheet covers <n>gt/<n>gT
// falling back to switchSheet/switchToSheet's own existing no-op-with-
// status-message guards, and confirms the buffered count doesn't leak into
// a later, unrelated keypress the same way TestHandleKey_UnconsumedCountIsDropped
// guards MoveDown/GoToBottom.
func TestSwitchSheet_CountedGtGTNoopOnPlainCSVAndSingleSheet(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n4\n5\n")
	m.handleKey(key("2"))
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if !strings.Contains(m.statusMsg, "not a multi-sheet file") {
		t.Errorf("statusMsg = %q, want the plain-CSV no-op message", m.statusMsg)
	}

	m.handleKey(key("G"))
	if m.row != m.maxRow() {
		t.Errorf("after 2gt then a bare G, row = %d, want maxRow() = %d (stale count from 2gt must not leak in)", m.row, m.maxRow())
	}

	single := newTestWorkbookModel(t, map[string][][]string{
		"only": {{"h"}, {"a"}},
	}, []string{"only"})
	single.handleKey(key("2"))
	single.handleKey(key("g"))
	single.handleKey(key("t"))
	if !strings.Contains(single.statusMsg, "only one sheet") {
		t.Errorf("statusMsg = %q, want the single-sheet no-op message", single.statusMsg)
	}
}

// writeTestWorkbookWithHidden is writeTestWorkbook plus the ability to
// hide some sheets by name, for TestSwitchSheet_SkipsHiddenSheets.
func writeTestWorkbookWithHidden(t *testing.T, hidden map[string]bool, sheets map[string][][]string, order []string) string {
	t.Helper()

	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })

	for i, name := range order {
		if i == 0 {
			if err := xf.SetSheetName("Sheet1", name); err != nil {
				t.Fatalf("SetSheetName: %v", err)
			}
		} else if _, err := xf.NewSheet(name); err != nil {
			t.Fatalf("NewSheet(%q): %v", name, err)
		}
		for r, row := range sheets[name] {
			for c, val := range row {
				cell, err := excelize.CoordinatesToCellName(c+1, r+1)
				if err != nil {
					t.Fatalf("CoordinatesToCellName: %v", err)
				}
				if err := xf.SetCellStr(name, cell, val); err != nil {
					t.Fatalf("SetCellStr(%q,%q): %v", name, cell, err)
				}
			}
		}
	}
	for i, name := range order {
		if !hidden[name] {
			continue
		}
		// See cmd/csvless's openTestWorkbookWithHidden for why the active
		// tab has to move off whichever sheet is about to be hidden first
		// (SetSheetVisible silently no-ops on the active tab otherwise).
		safe := 0
		if i == 0 {
			safe = 1
		}
		xf.SetActiveSheet(safe)
		if err := xf.SetSheetVisible(name, false); err != nil {
			t.Fatalf("SetSheetVisible(%q): %v", name, err)
		}
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	return path
}

func TestSwitchSheet_SkipsHiddenSheets(t *testing.T) {
	path := writeTestWorkbookWithHidden(t, map[string]bool{"two": true}, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"x"}},
		"three": {{"h"}, {"y"}},
	}, []string{"one", "two", "three"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for i := 1; i < wb.Len(); i++ {
		for {
			if _, ready, _ := wb.Sheet(i); ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("sheet %d never finished loading", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	if m.sheetIndex != 0 {
		t.Fatalf("sheetIndex = %d, want 0 (\"one\")", m.sheetIndex)
	}

	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 2 {
		t.Fatalf("after gt, sheetIndex = %d, want 2 (\"three\" — \"two\" is hidden)", m.sheetIndex)
	}

	// Wrapping past the end skips the hidden sheet again on the way back
	// to "one".
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 0 {
		t.Fatalf("after second gt (wrap), sheetIndex = %d, want 0 (\"one\")", m.sheetIndex)
	}

	m.handleKey(key("g"))
	m.handleKey(key("T"))
	if m.sheetIndex != 2 {
		t.Fatalf("after gT (wrap backward), sheetIndex = %d, want 2 (\"three\")", m.sheetIndex)
	}
}

func TestSwitchSheet_OnPlainCSVIsNoop(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.statusMsg != "not a multi-sheet file" {
		t.Errorf("statusMsg = %q, want %q", m.statusMsg, "not a multi-sheet file")
	}
}

func TestSwitchSheet_SingleSheetWorkbookIsNoop(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"only": {{"h"}, {"a"}},
	}, []string{"only"})

	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 0 {
		t.Fatalf("sheetIndex = %d, want 0", m.sheetIndex)
	}
	if m.statusMsg != "only one sheet" {
		t.Errorf("statusMsg = %q, want %q", m.statusMsg, "only one sheet")
	}
}

func TestSwitchSheet_ResetsPerSheetViewState(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"3"}, {"1"}, {"2"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.row, m.col = 2, 0
	if cmd := m.toggleSort(); cmd != nil {
		runCmd(t, m, cmd)
	}
	if m.sortCol != 0 {
		t.Fatalf("sortCol = %d, want 0 before switching", m.sortCol)
	}

	m.switchSheet(1, 1)
	if m.sheetIndex != 1 {
		t.Fatalf("sheetIndex = %d, want 1", m.sheetIndex)
	}
	if m.row != 0 || m.col != 0 {
		t.Errorf("row/col = %d/%d, want 0/0 after switching sheets", m.row, m.col)
	}
	if m.sortCol != -1 {
		t.Errorf("sortCol = %d, want -1 (reset) after switching sheets", m.sortCol)
	}
}

func TestSwitchSheet_PreservesOverlayAcrossSwitchAndBack(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.overlay.Set(0, 0, "edited")
	m.dirty = true

	m.switchSheet(1, 1)
	if m.sheetIndex != 1 {
		t.Fatalf("sheetIndex = %d, want 1", m.sheetIndex)
	}
	if _, ok := m.overlay.Get(0, 0); ok {
		t.Error("sheet two's fresh overlay unexpectedly already has an edit")
	}

	m.switchSheet(-1, 1)
	if m.sheetIndex != 0 {
		t.Fatalf("sheetIndex = %d, want 0", m.sheetIndex)
	}
	if v, ok := m.overlay.Get(0, 0); !ok || v != "edited" {
		t.Errorf("overlay.Get(0,0) = (%q, %v), want (\"edited\", true) after switching back", v, ok)
	}
}

func TestAnyDirty_ReflectsEditsOnOtherSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.overlay.Set(0, 0, "edited")
	m.dirty = true
	m.switchSheet(1, 1) // banks sheet one's dirty=true into sheetDirty

	if m.dirty {
		t.Fatal("current sheet (two) should not itself be dirty")
	}
	if !m.anyDirty() {
		t.Error("anyDirty() = false, want true: sheet one still has an unsaved edit")
	}
}

func TestHandleKey_QuitAsksForConfirmationForEditOnAnotherSheet(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.overlay.Set(0, 0, "edited")
	m.dirty = true
	m.switchSheet(1, 1)

	_, cmd := m.handleKey(key("q"))
	if cmd != nil {
		t.Fatal("expected quit to be intercepted by the confirmation prompt, not dispatched")
	}
	if m.mode != modeConfirmQuit {
		t.Errorf("mode = %v, want modeConfirmQuit", m.mode)
	}
}

func TestUpdate_TickMsgCompletesPendingSheetSwitch(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}, {"c"}},
	}, []string{"one", "two"})

	// Simulate a gt that landed while sheet two was still loading in the
	// background (see xlsxindex.Workbook): pendingSheet is set directly,
	// bypassing switchSheet's own immediate-ready fast path, so this
	// exercises tickMsg's completion branch specifically rather than
	// racing to catch the real background loader mid-flight.
	m.pendingSheet = 1

	deadline := time.Now().Add(2 * time.Second)
	for m.sheetIndex != 1 {
		m.Update(tickMsg(time.Now()))
		if time.Now().After(deadline) {
			t.Fatalf("pending sheet switch never completed; sheetIndex=%d pendingSheet=%d", m.sheetIndex, m.pendingSheet)
		}
	}
	if m.pendingSheet != -1 {
		t.Errorf("pendingSheet = %d, want -1 once the switch completes", m.pendingSheet)
	}
	if got := m.file.RowCount(); got != 3 {
		t.Errorf("RowCount() = %d, want 3 (sheet two's rows)", got)
	}
}

// TestHandleConfirmQuitKey_WSavesEveryDirtySheetThenQuits covers the quit
// confirmation's "w" path for a workbook: since a workbook has a default
// save path (its own — see NewWorkbook) and "w" rewrites the whole file,
// every sheet's edits included (see startSaveWorkbook), not just the one
// on screen, editing two different sheets and then quitting with "w"
// should persist both and proceed straight to quitting, with nothing left
// dirty anywhere.
func TestHandleConfirmQuitKey_WSavesEveryDirtySheetThenQuits(t *testing.T) {
	path := writeTestWorkbook(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ready, _ := wb.Sheet(1); ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sheet 1 never finished loading")
		}
		time.Sleep(time.Millisecond)
	}

	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	// Edit sheet one, leave it unsaved, switch to sheet two, edit it too —
	// two sheets each with a banked/live unsaved edit.
	m.overlay.Set(0, 0, "one-edit")
	m.dirty = true
	m.switchSheet(1, 1)
	m.overlay.Set(0, 0, "two-edit")
	m.dirty = true

	m.mode = modeConfirmQuit
	_, saveCmd := m.handleConfirmQuitKey(key("w"))
	if m.mode != modeNormal {
		t.Fatalf("mode = %v, want modeNormal: a workbook has a default save path, so \"w\" shouldn't need to prompt", m.mode)
	}
	if saveCmd == nil {
		t.Fatal("expected a save Cmd")
	}
	if m.saveRunning == nil || !m.saveRunning.quit {
		t.Fatal("expected the running save to carry the quit")
	}

	saveMsg := saveCmd()
	_, quitCmd := m.Update(saveMsg)
	if quitCmd == nil {
		t.Fatal("expected a quit Cmd: the whole workbook was just saved, so nothing should be left dirty")
	}
	if m.anyDirty() {
		t.Error("anyDirty() = true, want false: both sheets' edits were saved")
	}

	// Confirm both sheets' edits actually landed in the saved file, not
	// just that the in-memory dirty bookkeeping cleared.
	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	defer func() { _ = saved.Close() }()
	deadline = time.Now().Add(2 * time.Second)
	for {
		if _, ready, _ := saved.Sheet(1); ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sheet 1 of saved workbook never finished loading")
		}
		time.Sleep(time.Millisecond)
	}
	oneFile, _, _ := saved.Sheet(0)
	if got, err := oneFile.Row(1); err != nil || got[0] != "one-edit" {
		t.Errorf("sheet one row 1 = %v, %v; want [one-edit]", got, err)
	}
	twoFile, _, _ := saved.Sheet(1)
	if got, err := twoFile.Row(1); err != nil || got[0] != "two-edit" {
		t.Errorf("sheet two row 1 = %v, %v; want [two-edit]", got, err)
	}
}

// TestUpdate_EditorFinishedMsg_XlsxEditPersistsOnQuitSave is the positive
// half of TestUpdate_EditorFinishedMsg_NoAutosaveForWorkbook (model_test.go):
// that test only proves an xlsx edit's automatic save trigger is gone: it
// checks Update returns a nil Cmd. On its own that leaves the more
// important half unverified — that the edit isn't simply lost, and "w"
// (here via the quit-confirmation's "w" — see
// TestHandleConfirmQuitKey_WSavesEveryDirtySheetThenQuits for the same
// path exercised without editorFinishedMsg in front of it) still persists
// it to disk. Also exercises a state that's newly reachable now that xlsx
// edits no longer autosave: an xlsx session sitting dirty long enough to
// hit "q"'s confirmation prompt at all, which never happened before an
// edit's own autosave would have cleared dirty almost immediately.
func TestUpdate_EditorFinishedMsg_XlsxEditPersistsOnQuitSave(t *testing.T) {
	path := writeTestWorkbook(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
	}, []string{"one"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	// startSaveOrPrompt (behind the quit confirmation's "w") refuses to
	// save until indexing finishes — sheet 0's own csvindex.File builds its
	// index in a background goroutine even for a two-row sheet (see
	// csvindex.OpenBytes), so without this wait the save below is racy:
	// fast enough runs see it finish in time, slower ones don't.
	deadline := time.Now().Add(2 * time.Second)
	for !m.file.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for sheet 0 to finish indexing")
		}
		time.Sleep(time.Millisecond)
	}

	m.Update(editorFinishedMsg{row: 0, col: 0, value: "edited"})
	if m.saveRunning != nil {
		t.Fatal("expected no autosave right after the xlsx edit")
	}
	if !m.dirty {
		t.Fatal("expected dirty after the edit, with nothing having cleared it yet")
	}

	// "q" now needs to confirm, a state an autosaving edit would never have
	// left behind before.
	m.mode = modeConfirmQuit
	_, saveCmd := m.handleConfirmQuitKey(key("w"))
	if saveCmd == nil {
		t.Fatal("expected a save Cmd from the quit confirmation's \"w\"")
	}
	saveMsg := saveCmd()
	_, quitCmd := m.Update(saveMsg)
	if quitCmd == nil {
		t.Fatal("expected a quit Cmd once the save completes")
	}
	if m.anyDirty() {
		t.Error("anyDirty() = true, want false after the save")
	}

	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	defer func() { _ = saved.Close() }()
	oneFile, _, _ := saved.Sheet(0)
	if got, err := oneFile.Row(1); err != nil || got[0] != "edited" {
		t.Errorf("row 1 = %v, %v; want [edited] — the edit must survive on disk, not just clear the dirty flag", got, err)
	}
}

// TestUpdate_EditorFinishedMsg_UnchangedXlsxFormulaCellSurvives covers a
// real report: before editSeedValue existed, opening a formula cell in
// $EDITOR seeded it with cellValue's computed result ("150"), not the
// formula behind it ("=B1+50" — only FormulaAt knows that), so quitting
// without changing anything still committed that computed value as an
// overlay entry. Save always writes a plain overlay value via SetCellStr
// (see Workbook.Save's doc), so the very next "w" replaced the formula
// with a plain number — gone even though the cell was never actually
// edited. This test drives editorFinishedMsg directly (bypassing
// startExternalEdit/editSeedValue, which TestStartExternalEdit_SeedsFormulaForFormulaCell
// covers instead) to pin the handler's own msg.value == msg.original guard
// against a regression, independent of whichever value ends up seeding
// the editor.
func TestUpdate_EditorFinishedMsg_UnchangedXlsxFormulaCellSurvives(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	path := m.filename

	// B2 (data row 1, col 1) holds "=B1+50", computed value "150".
	dr, col := 1, 1
	value, ok := m.cellValue(dr, col)
	if !ok || value != "150" {
		t.Fatalf("cellValue(B2) = (%q, %v), want (\"150\", true)", value, ok)
	}

	_, cmd := m.Update(editorFinishedMsg{row: dr, col: col, value: value, original: value})
	if cmd != nil {
		t.Error("expected no save Cmd for an unchanged cell")
	}
	if m.dirty {
		t.Error("dirty = true, want false: the cell was never actually edited")
	}
	if _, ok := m.overlay.Get(dr, col); ok {
		t.Error("overlay has an entry for the untouched formula cell, want none")
	}

	saveMsg := m.startSaveWorkbook(path, nil)()
	if result, ok := saveMsg.(saveResultMsg); !ok || result.err != nil {
		t.Fatalf("startSaveWorkbook result = %#v, want a successful saveResultMsg", saveMsg)
	}

	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	defer func() { _ = saved.Close() }()
	if formula, ok := saved.FormulaAt(0, dr, col, 0); !ok || formula != "=B1+50" {
		t.Errorf("FormulaAt(B2) after save = (%q, %v), want (\"=B1+50\", true) — the formula must survive an untouched edit", formula, ok)
	}
}

// editSeed is what v gives the editor for a cell, which must be readable.
func editSeed(t *testing.T, m *Model, dr, col int) string {
	t.Helper()
	value, ok := m.editSeedValue(dr, col)
	if !ok {
		t.Fatalf("v can't read row %d, column %d", dr, col)
	}
	return value
}

// TestStartExternalEdit_SeedsFormulaForFormulaCell covers editSeedValue
// directly: a formula cell must be seeded with the formula text itself
// ("=B1+50"), not cellValue's computed result ("150") — otherwise there's
// no way to see or edit the formula via "v" at all, only the number it
// last evaluated to.
func TestStartExternalEdit_SeedsFormulaForFormulaCell(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	if got := editSeed(t, m, 1, 1); got != "=B1+50" { // B2: the formula cell
		t.Errorf("editSeedValue(B2) = %q, want the formula %q", got, "=B1+50")
	}
	if got := editSeed(t, m, 0, 0); got != "x" { // A1: a plain value cell
		t.Errorf("editSeedValue(A1) = %q, want the plain value %q", got, "x")
	}
}

// TestUpdate_EditorFinishedMsg_EditedFormulaSavesAsLiveFormula is the
// positive counterpart to the "unchanged" test above: actually changing a
// formula cell's content (as editSeedValue would have seeded it, i.e. the
// formula text) and saving must write back a real, still-computing
// formula — not the literal string "=B1+999" sitting inert in the cell,
// which is what Workbook.Save's old unconditional SetCellStr would have
// produced.
func TestUpdate_EditorFinishedMsg_EditedFormulaSavesAsLiveFormula(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	path := m.filename

	dr, col := 1, 1 // B2: "=B1+50"
	original := editSeed(t, m, dr, col)
	if original != "=B1+50" {
		t.Fatalf("editSeedValue(B2) = %q, want \"=B1+50\"", original)
	}

	m.Update(editorFinishedMsg{row: dr, col: col, value: "=B1+999", original: original})
	if m.saveRunning != nil || len(m.saveQueue) > 0 {
		t.Error("xlsx edits don't autosave; expected no save started")
	}
	if !m.dirty {
		t.Fatal("expected dirty after an actual formula edit")
	}

	saveMsg := m.startSaveWorkbook(path, nil)()
	if result, ok := saveMsg.(saveResultMsg); !ok || result.err != nil {
		t.Fatalf("startSaveWorkbook result = %#v, want a successful saveResultMsg", saveMsg)
	}

	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	defer func() { _ = saved.Close() }()
	if formula, ok := saved.FormulaAt(0, dr, col, 0); !ok || formula != "=B1+999" {
		t.Errorf("FormulaAt(B2) after save = (%q, %v), want (\"=B1+999\", true) — the edited formula must be written as a live formula, not literal text", formula, ok)
	}
	file, _, err := saved.Sheet(0)
	if err != nil {
		t.Fatalf("Sheet(0): %v", err)
	}
	row, err := file.Row(dr)
	if err != nil {
		t.Fatalf("Row(%d): %v", dr, err)
	}
	if len(row) < 2 || row[1] != "1099" {
		t.Errorf("Row(%d) = %v, want col 1 = \"1099\" (B1=100 + 999, actually computed)", dr, row)
	}
}

// TestCellValue_PendingFormulaEditShowsComputedResult covers a direct
// report: typing a new formula into a cell (B2, edited from "=B1+50" to
// "=B1+999") and looking at the grid before saving used to show the raw
// "=B1+999" text sitting there, unevaluated — there was no way to tell it
// had "become a calculation" at all short of saving and reopening.
// cellValue now runs it through Workbook.PreviewFormula and shows the
// live result (1099, since B1=100) instead.
func TestCellValue_PendingFormulaEditShowsComputedResult(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	dr, col := 1, 1 // B2: "=B1+50" -> edited to "=B1+999"
	original := editSeed(t, m, dr, col)
	m.Update(editorFinishedMsg{row: dr, col: col, value: "=B1+999", original: original})
	settlePreview(t, m)

	got, ok := m.cellValue(dr, col)
	if !ok || got != "1099" {
		t.Errorf("cellValue(B2) after editing to \"=B1+999\" = (%q, %v), want (\"1099\", true) — a live computed preview, not the raw formula text", got, ok)
	}
}

// TestPreparedRow_PendingFormulaEditShowsComputedResult covers what the
// grid actually renders: a real report said typing "=E5" into a formula
// cell still showed "=E5" on screen, not the computed "200" — despite
// cellValue already resolving a pending formula edit correctly (see
// TestCellValue_PendingFormulaEditShowsComputedResult). The grid never
// calls cellValue at all: preparedRow, its own row-decoding-and-caching
// path, applies the overlay via Overlay.Apply directly, which has no idea
// formulas exist and just echoes the raw "=..." text into the row. This
// pins preparedRow's own resolution once it's taught the same trick.
func TestPreparedRow_PendingFormulaEditShowsComputedResult(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	dr, col := 1, 1 // B2: "=B1+50" -> edited to "=B1+999"
	original := editSeed(t, m, dr, col)
	m.Update(editorFinishedMsg{row: dr, col: col, value: "=B1+999", original: original})
	settlePreview(t, m)

	row, err := m.preparedFields(dr)
	if err != nil {
		t.Fatalf("preparedRow(%d): %v", dr, err)
	}
	if len(row) <= col || row[col] != "1099" {
		t.Errorf("preparedRow(%d) = %v, want col %d = \"1099\" (the grid must show the computed result, not the raw \"=B1+999\" formula text)", dr, row, col)
	}
}

// TestCellFormula_ReeditingShowsThePendingFormula ensures the formula an
// unsaved edit just committed — not the stale on-disk one — is what a
// second "v" (via editSeedValue) or "V" (via expandedFormulaLine) would
// show: cellFormula must consult the overlay before falling back to
// Workbook.FormulaAt.
func TestCellFormula_ReeditingShowsThePendingFormula(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	dr, col := 1, 1 // B2: "=B1+50" -> edited to "=B1+999"
	original := editSeed(t, m, dr, col)
	m.Update(editorFinishedMsg{row: dr, col: col, value: "=B1+999", original: original})

	if got := editSeed(t, m, dr, col); got != "=B1+999" {
		t.Errorf("editSeedValue(B2) after edit = %q, want the pending formula %q, not the stale on-disk one", got, "=B1+999")
	}

	m.row, m.col = 1, 1
	if got := m.expandedFormulaLine(); got != "formula: =B1+999" {
		t.Errorf("expandedFormulaLine() after edit = %q, want %q", got, "formula: =B1+999")
	}
}

// TestUndoCell_XlsxFormulaEditLeavesOriginalUnaffectedOnSave is the
// safety net PreviewFormula's own doc calls out by name: PreviewFormula
// runs a mutate-then-restore round trip against the live in-memory
// workbook on every render of a pending formula edit, specifically so it
// never leaves wb.xf holding anything other than what was there before
// the call. If it ever regressed into leaving the edited formula behind,
// "U" (undoCell) — which only ever drops the overlay entry, trusting the
// underlying workbook was never actually touched — would silently stop
// being a real undo: saving afterward would persist the "undone" edit
// anyway. This drives exactly that sequence (edit, undo, save) and checks
// the original formula, not the edited one, survives.
func TestUndoCell_XlsxFormulaEditLeavesOriginalUnaffectedOnSave(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	path := m.filename

	dr, col := 1, 1 // B2: "=B1+50"
	original := editSeed(t, m, dr, col)
	m.Update(editorFinishedMsg{row: dr, col: col, value: "=B1+999", original: original})

	// Render the pending edit (exercising PreviewFormula's mutate/restore)
	// before undoing it, the way the grid actually would.
	if _, ok := m.cellValue(dr, col); !ok {
		t.Fatal("cellValue(B2) failed while the edit was still pending")
	}

	m.row, m.col = dr, col
	m.undoCell()
	if _, ok := m.overlay.Get(dr, col); ok {
		t.Fatal("overlay still has an entry after undoCell()")
	}

	saveMsg := m.startSaveWorkbook(path, nil)()
	if result, ok := saveMsg.(saveResultMsg); !ok || result.err != nil {
		t.Fatalf("startSaveWorkbook result = %#v, want a successful saveResultMsg", saveMsg)
	}

	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	defer func() { _ = saved.Close() }()
	if formula, ok := saved.FormulaAt(0, dr, col, 0); !ok || formula != "=B1+50" {
		t.Errorf("FormulaAt(B2) after undo+save = (%q, %v), want the original (\"=B1+50\", true), not the undone edit", formula, ok)
	}
}

func TestTotalUnsavedEdits_CountsAcrossSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.overlay.Set(0, 0, "edited")
	m.dirty = true
	m.switchSheet(1, 1) // banks sheet one's 1-edit overlay

	if got := m.totalUnsavedEdits(); got != 1 {
		t.Errorf("totalUnsavedEdits() = %d, want 1 (sheet one's banked edit)", got)
	}

	m.overlay.Set(0, 0, "also edited")
	if got := m.totalUnsavedEdits(); got != 2 {
		t.Errorf("totalUnsavedEdits() = %d, want 2 (banked sheet one + current sheet two)", got)
	}
}

func TestNewWorkbook_FooterShowsSheetSegmentOnlyWithMultipleSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	// Folded into the file name as "file:one", not a separate segment or
	// the full tab strip — that only appears while "g" is pending (see
	// below).
	footer := m.renderFooter(200)
	if !strings.Contains(footer, ":one") {
		t.Errorf("footer = %q, want the current sheet name appended as \":one\"", footer)
	}
	if strings.Contains(footer, "[one]") || strings.Contains(footer, "two") {
		t.Errorf("footer = %q, want no full tab strip outside of a pending \"g\"", footer)
	}

	single := newTestWorkbookModel(t, map[string][][]string{
		"only": {{"h"}, {"a"}},
	}, []string{"only"})
	singleFooter := single.renderFooter(200)
	if strings.Contains(singleFooter, "only") {
		t.Errorf("single-sheet footer = %q, should not mention a sheet segment at all", singleFooter)
	}
}

// TestNewWorkbook_FooterSheetNameIsBoundedWhenLong covers the sheet name's
// width bound now that it's folded directly into the file name segment as
// "file:Sheet" (see footerSegments) rather than a separate, independently
// bounded segment: the combined string still can't grow unbounded, since
// it goes through the same footerName front-truncation the file name alone
// always did. Excel itself caps real sheet names at 31 characters, so a
// workbook excelize would actually produce can never exercise this — the
// name is overwritten directly on the model instead, to exercise this
// bound rather than depend on that external limit.
func TestNewWorkbook_FooterSheetNameIsBoundedWhenLong(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	long := strings.Repeat("x", 50)
	m.sheetNames[0] = long

	footer := m.renderFooter(200)
	if strings.Contains(footer, long) {
		t.Errorf("footer = %q, want the long sheet name bounded, not shown whole", footer)
	}
	if want := footerName(m.filename + ":" + long); !strings.Contains(footer, want) {
		t.Errorf("footer = %q, want the bounded name+sheet %q", footer, want)
	}
}

// TestFooter_PendingGExpandsToFullSheetTabStrip covers the "g" preview:
// buffering "g" (en route to "gt"/"gT"/"gg") takes over the whole footer
// line with the full Excel-style tab strip, the same way "/" and "&" take
// over the line for their own prompts (see View's switch) — so a real
// report's request to preview all the sheets "g" could jump to gets the
// full terminal width rather than sharing room with name/delimiter.
// Exercised through View(), not renderFooter directly: the takeover lives
// in View's switch now, upstream of where renderFooter/footerSegments
// would otherwise run.
func TestFooter_PendingGExpandsToFullSheetTabStrip(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	m.handleKey(key("g"))
	if m.pending != "g" {
		t.Fatalf("pending = %q, want \"g\" buffered after a single g press", m.pending)
	}
	footer := footerOf(t, m)
	if !strings.Contains(footer, "[1:one] 2:two") {
		t.Errorf("footer = %q, want the full, numbered tab strip while \"g\" is pending", footer)
	}
}

// TestHandleKey_BareGDoesNotTimeOutWithMultipleSheets covers a direct
// request: the tab strip TestFooter_PendingGExpandsToFullSheetTabStrip
// pins used to vanish again after keySeqTimeout (~400ms), too brief to
// read the sheet names and decide which one to jump to. For a multi-sheet
// workbook, handleKey must not arm that timeout at all (no Cmd) — "g"
// stays pending (and the tab strip stays on screen) until something else
// resolves it. With no Cmd ever returned, bubbletea never produces a
// keySeqTimeoutMsg for this gen in real operation, so there's nothing
// that would fire GoToTop out from under the still-open strip.
func TestHandleKey_BareGDoesNotTimeOutWithMultipleSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	_, cmd := m.handleKey(key("g"))
	if cmd != nil {
		t.Error("expected no Cmd (no timeout armed) for a lone \"g\" with multiple sheets")
	}
	if m.pending != "g" {
		t.Fatalf("pending = %q, want \"g\" still buffered", m.pending)
	}
}

// TestHandleKey_BareGDeadEndsIntoMovementWithMultipleSheets covers the
// other half of the same request: "g" should keep showing the tab strip
// only until the cursor moves. A movement key isn't part of any
// gt/gT/gg continuation, so it dead-ends the buffered sequence — handled
// immediately as its own action (moving the cursor) in the same
// keystroke that dismisses the strip, rather than needing a separate key
// to back out first.
func TestHandleKey_BareGDeadEndsIntoMovementWithMultipleSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}, {"b"}},
		"two": {{"h"}, {"x"}},
	}, []string{"one", "two"})

	m.handleKey(key("g"))
	m.handleKey(key("j"))
	if m.pending != "" {
		t.Errorf("pending = %q, want cleared once \"j\" dead-ends the buffered \"g\"", m.pending)
	}
	if m.row != 1 {
		t.Errorf("row = %d, want 1 (the dead-ending key should still act as MoveDown)", m.row)
	}
}

// TestSwitchSheet_NumberedJumpAfterPendingG covers typing a sheet number
// after seeing the tab strip's own numbering ("g" then "<n>" then "t"),
// not just before it ("<n>gt") — convenient now that the strip stays on
// screen long enough to read the numbers and react, per the same request
// TestHandleKey_BareGDoesNotTimeOutWithMultipleSheets covers.
func TestSwitchSheet_NumberedJumpAfterPendingG(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"b"}},
		"three": {{"h"}, {"c"}},
	}, []string{"one", "two", "three"})

	m.handleKey(key("g"))
	m.handleKey(key("3"))
	m.handleKey(key("t"))
	if m.sheetIndex != 2 {
		t.Errorf("after g 3 t, sheetIndex = %d, want 2 (\"three\")", m.sheetIndex)
	}
}

// manySheetTestWorkbookModel builds a workbook of n sheets named "s1".."sn"
// (in order, so sheet i is at 1-based position i) via newTestWorkbookModel,
// for tests that need enough sheets to exercise sheetJumpDigit's
// wait-for-a-second-digit path (n >= 10).
func manySheetTestWorkbookModel(t *testing.T, n int) *Model {
	t.Helper()
	sheets := make(map[string][][]string, n)
	order := make([]string, n)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("s%d", i)
		sheets[name] = [][]string{{"h"}, {"a"}, {"b"}, {"c"}}
		order[i-1] = name
	}
	return newTestWorkbookModel(t, sheets, order)
}

// TestHandleKey_PendingGDigitJumpsImmediately covers sheetJumpDigit's fast
// path: with 9 or fewer sheets, no single digit can ever be the prefix of a
// longer valid sheet number, so it jumps the instant it's typed — no
// trailing "t" required (see TestSwitchSheet_NumberedJumpAfterPendingG for
// the still-supported "t"-terminated form).
func TestHandleKey_PendingGDigitJumpsImmediately(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 3)

	m.handleKey(key("g"))
	m.handleKey(key("2"))
	if m.sheetIndex != 1 {
		t.Errorf("after g 2, sheetIndex = %d, want 1 (\"s2\", jumped without a trailing t)", m.sheetIndex)
	}
	if m.pending != "" {
		t.Errorf("pending = %q, want cleared once the jump fires", m.pending)
	}
}

// TestHandleKey_PendingGDigitWaitsForSecondDigitWhenTenOrMoreSheets covers
// the other half of sheetJumpDigit: with 10+ sheets, a first digit that
// could still be the prefix of a longer valid number (here "1", a prefix
// of 10-12) must not jump on its own — only once a second digit makes the
// number unambiguous (or too large to extend further) does it fire.
func TestHandleKey_PendingGDigitWaitsForSecondDigitWhenTenOrMoreSheets(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 12)

	m.handleKey(key("g"))
	m.handleKey(key("1"))
	if m.sheetIndex != 0 {
		t.Errorf("after g 1 (with 12 sheets), sheetIndex = %d, want 0 (still waiting, \"1\" could extend to 10-12)", m.sheetIndex)
	}
	if m.mode != modeNormal || m.pending != "g" {
		t.Errorf("pending = %q, want still \"g\" (tab strip still up) while waiting for a second digit", m.pending)
	}

	m.handleKey(key("2"))
	if m.sheetIndex != 11 {
		t.Errorf("after g 1 2, sheetIndex = %d, want 11 (\"s12\")", m.sheetIndex)
	}
	if m.pending != "" {
		t.Errorf("pending = %q, want cleared once the jump fires", m.pending)
	}
}

// TestHandleKey_PendingGDigitCancelledByUnrelatedKey covers the other
// resolution of a still-buffered digit: a key that isn't a digit or a
// continuation of "gt"/"gT"/"gg" abandons the buffered sheet number
// (rather than leaking it into that key's own action — see the dead-end
// retry's m.pending == "g" guard) and handles the key normally.
func TestHandleKey_PendingGDigitCancelledByUnrelatedKey(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 12)
	startRow := m.row

	m.handleKey(key("g"))
	m.handleKey(key("1")) // buffered, waiting (could extend to 10-12)
	m.handleKey(key("j")) // unrelated: cancels the buffered "1", moves down instead

	if m.sheetIndex != 0 {
		t.Errorf("sheetIndex = %d, want 0 (no jump — the buffered digit was cancelled)", m.sheetIndex)
	}
	if m.row != startRow+1 {
		t.Errorf("row = %d, want %d (the cancelling key still acts as MoveDown)", m.row, startRow+1)
	}
	if m.pending != "" || m.count != "" {
		t.Errorf("pending = %q, count = %q, want both cleared", m.pending, m.count)
	}
}

// TestHandleKey_HelpDigitJumpsAndCloses covers "H"'s new digit-jump: typing
// a sheet number while the help screen's sheet list is open jumps the same
// way "g" pending does (sheetJumpDigit), and — unlike "g", which just lets
// the tab strip disappear on its own next render — explicitly closes "H"
// back to the grid once the jump actually fires.
func TestHandleKey_HelpDigitJumpsAndCloses(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 3)
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	m.handleKey(key("2"))

	if m.sheetIndex != 1 {
		t.Errorf("sheetIndex = %d, want 1 (\"s2\")", m.sheetIndex)
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (H closes once the jump fires)", m.mode)
	}
}

// TestHandleKey_HelpDigitWaitsThenJumps mirrors
// TestHandleKey_PendingGDigitWaitsForSecondDigitWhenTenOrMoreSheets for
// "H": a first digit that could still extend to a longer valid number
// keeps "H" open; a second digit that resolves it jumps and closes.
func TestHandleKey_HelpDigitWaitsThenJumps(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 12)
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	m.handleKey(key("1"))
	if m.mode != modeHelp {
		t.Errorf("mode = %v, want still modeHelp (waiting for a second digit)", m.mode)
	}
	if m.sheetIndex != 0 {
		t.Errorf("sheetIndex = %d, want 0 (no jump yet)", m.sheetIndex)
	}

	m.handleKey(key("2"))
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal once the jump fires", m.mode)
	}
	if m.sheetIndex != 11 {
		t.Errorf("sheetIndex = %d, want 11 (\"s12\")", m.sheetIndex)
	}
}

// TestHandleKey_HelpNonDigitStillDismisses covers the unchanged fallback:
// any non-digit key (or a digit when there's only one sheet to jump
// between) still just dismisses "H", exactly as before this feature
// existed.
func TestHandleKey_HelpNonDigitStillDismisses(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 3)
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	m.handleKey(key("x"))

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
	if m.sheetIndex != 0 {
		t.Errorf("sheetIndex = %d, want 0 (unchanged — \"x\" isn't a sheet number)", m.sheetIndex)
	}
}

// TestHandleKey_HelpDigitDismissesPlainlyWithoutMultipleSheets covers the
// same guard sheetJumpDigit's callers share elsewhere (len(m.sheetNames) >
// 1): a plain CSV or single-sheet workbook has no sheets to jump between,
// so a digit while "H" is open is just an ordinary dismiss key, same as
// any other.
func TestHandleKey_HelpDigitDismissesPlainlyWithoutMultipleSheets(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	m.handleKey(key("2"))

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (a digit is just a dismiss key here)", m.mode)
	}
}

// TestFooter_PendingGTabStripExcludesHiddenSheets covers the "g" preview
// agreeing with what gt/gT actually does (see nextVisibleSheet): a sheet
// Excel itself hides shouldn't appear in the tab strip either.
func TestFooter_PendingGTabStripExcludesHiddenSheets(t *testing.T) {
	path := writeTestWorkbookWithHidden(t, map[string]bool{"two": true}, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"x"}},
		"three": {{"h"}, {"y"}},
	}, []string{"one", "two", "three"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for i := 1; i < wb.Len(); i++ {
		for {
			if _, ready, _ := wb.Sheet(i); ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("sheet %d never finished loading", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	m.handleKey(key("g"))
	footer := footerOf(t, m)
	if !strings.Contains(footer, "[1:one] 2:three") {
		t.Errorf("footer = %q, want the tab strip to skip the hidden sheet \"two\", numbering only the visible ones", footer)
	}
	if strings.Contains(footer, "two") {
		t.Errorf("footer = %q, want no mention of the hidden sheet at all", footer)
	}
}

// TestHelp_ListsAllSheetsOneLineEach covers the request behind
// helpSheetList: unlike the footer's "g"-pending tab strip (one line,
// windowed down on a narrow terminal, and only visible for the brief
// keySeqTimeout before a lone "g" fires GoToTop), "H" stays open and lists
// every sheet on its own line, so a many-sheet workbook or a narrow
// terminal never hides any of them.
func TestHelp_ListsAllSheetsOneLineEach(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one":   {{"h"}, {"a"}},
		"two":   {{"h"}, {"b"}},
		"three": {{"h"}, {"c"}},
	}, []string{"one", "two", "three"})
	m.width = 10 // narrow enough that the footer's own tab strip would have to window
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	view := m.View().Content
	if !strings.Contains(view, helpSectionStyle.Render("Sheets")) {
		t.Errorf("help = %q, want a \"Sheets\" section", view)
	}
	for _, want := range []string{"* 1:one", "2:two", "3:three"} {
		if !strings.Contains(view, want) {
			t.Errorf("help = %q, want it to list %q", view, want)
		}
	}
	if strings.Contains(view, "* 2:two") || strings.Contains(view, "* 3:three") {
		t.Errorf("help = %q, want only the current sheet (\"one\") marked with \"* \"", view)
	}
}

// TestHelp_OmitsSheetListForSingleSheetWorkbook covers helpSheetList's
// no-op guard: a single-sheet workbook has nothing gt/gT could switch to,
// so the "Sheets" section would be pure noise.
func TestHelp_OmitsSheetListForSingleSheetWorkbook(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"only": {{"h"}, {"a"}},
	}, []string{"only"})
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	view := m.View().Content
	if strings.Contains(view, helpSectionStyle.Render("Sheets")) {
		t.Errorf("help = %q, want no \"Sheets\" section for a single-sheet workbook", view)
	}
}

// TestHelp_OmitsSheetListForPlainCSV covers helpSheetList's m.workbook
// == nil guard directly (not just via len(sheetNames), which is also 0 for
// a plain CSV, but that's incidental — the real guard is workbook-ness).
func TestHelp_OmitsSheetListForPlainCSV(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen

	view := m.View().Content
	if strings.Contains(view, helpSectionStyle.Render("Sheets")) {
		t.Errorf("help = %q, want no \"Sheets\" section for a plain CSV", view)
	}
}

func TestFooterSheetTabs_AllFitBracketsCurrent(t *testing.T) {
	got := footerSheetTabs([]string{"Sheet1", "Sheet2", "Sheet3"}, 1, 40)
	want := "1:Sheet1 [2:Sheet2] 3:Sheet3  " + helpMoreHint
	if got != want {
		t.Errorf("footerSheetTabs() = %q, want %q", got, want)
	}
}

// TestFooterSheetTabs_TruncatesMidWordWhenTooNarrow pins the many-sheets
// case as it works now: footerSheetTabs no longer windows around the
// current sheet (dropping whole names, never chopping one) — it builds
// the full tab strip and bounds it via truncateWithHint instead, which
// always keeps helpMoreHint intact and truncates the tab strip itself if
// that's what it takes, mid-sheet-name included. See truncateWithHint's
// doc for why that's fine now (every sheet name is always available whole
// via "H", one per line — helpSheetList).
func TestFooterSheetTabs_TruncatesMidWordWhenTooNarrow(t *testing.T) {
	names := []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct"}
	got := footerSheetTabs(names, 5, 20) // current = "Jun", the 6th (1-based)

	if !strings.Contains(got, helpMoreHint) {
		t.Errorf("footerSheetTabs() = %q, want the %q hint kept even at this width", got, helpMoreHint)
	}
	if layout.Width(got) > 20 {
		t.Errorf("footerSheetTabs() = %q is %d cells wide, want <= 20", got, layout.Width(got))
	}
}

func TestFooterSheetTabs_SingleSheetIsEmpty(t *testing.T) {
	if got := footerSheetTabs([]string{"only"}, 0, 40); got != "" {
		t.Errorf("footerSheetTabs() = %q, want empty for a single sheet", got)
	}
}

// TestFooterSheetTabs_HintSurvivesEvenNarrowerThanOneName covers the
// extreme case an earlier design specifically avoided (a sheet name never
// truncated mid-word, even over budget): now the hint always wins instead,
// truncating into the tab strip — even a single long sheet name — as far
// as it has to.
func TestFooterSheetTabs_HintSurvivesEvenNarrowerThanOneName(t *testing.T) {
	got := footerSheetTabs([]string{"Q1 2026 Sales Figures", "Q2"}, 0, 10)
	if !strings.Contains(got, helpMoreHint) {
		t.Errorf("footerSheetTabs() = %q, want the %q hint kept even at this width", got, helpMoreHint)
	}
	if layout.Width(got) > 10 {
		t.Errorf("footerSheetTabs() = %q is %d cells wide, want <= 10", got, layout.Width(got))
	}
}

// TestNumericColumns_XlsxNumericColumnRightAligned covers numericColumns'
// use in View: a workbook sheet's column that's entirely numeric on screen
// right-aligns its data cells, while a non-numeric column stays
// left-aligned as always.
func TestNumericColumns_XlsxNumericColumnRightAligned(t *testing.T) {
	path := writeTestWorkbook(t, map[string][][]string{
		"s": {{"name", "amount"}, {"alice", "1"}, {"bob", "22"}},
	}, []string{"s"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	m := NewWorkbook(path, wb, 0, false, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	lines := strings.Split(stripANSI(m.View().Content), "\n")
	header, aliceRow, bobRow := lines[0], lines[1], lines[2]

	nameCol := strings.Index(header, "name")
	if !strings.HasPrefix(aliceRow[nameCol:], "alice") {
		t.Errorf("row = %q, want the non-numeric \"name\" column to stay left-aligned at column %d", aliceRow, nameCol)
	}

	amountCol := strings.Index(header, "amount")
	aliceEnd := strings.LastIndex(aliceRow, "1") + 1
	bobEnd := strings.LastIndex(bobRow, "22") + 2
	if aliceEnd != amountCol+len("amount") || bobEnd != amountCol+len("amount") {
		t.Errorf("alice row = %q, bob row = %q, want the numeric \"amount\" column right-aligned so both values end at column %d", aliceRow, bobRow, amountCol+len("amount"))
	}
	if strings.HasPrefix(aliceRow[amountCol:], "1 ") {
		t.Errorf("row = %q, want the numeric column right-aligned, not left-aligned", aliceRow)
	}
}

// TestNumericColumns_XlsxAlignsOnDecimalPoint covers the decimal-alignment
// generalization of numericColumns/renderRow: a column mixing an
// all-integer value ("999") with a decimal one ("1.55") lines up the
// decimal point (or, for the integer value, where one would go — right
// after its last digit) at the same screen column for both rows, rather
// than merely right-aligning both values' raw text. "999" and "1.55" are
// deliberately chosen so neither value's own length (3 and 4) is wide
// enough to fit both aligned — the column needs its integer part (3, from
// "999") plus its fractional part (".55", 3, from "1.55") = 6 columns,
// wider than any single value — pinning that the column is widened for
// this before layout.Allocate runs, not just sized off the widest raw
// value.
func TestNumericColumns_XlsxAlignsOnDecimalPoint(t *testing.T) {
	path := writeTestWorkbook(t, map[string][][]string{
		"s": {{"amt"}, {"999"}, {"1.55"}},
	}, []string{"s"})
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	m := NewWorkbook(path, wb, 0, false, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10

	lines := strings.Split(stripANSI(m.View().Content), "\n")
	row999, row155 := lines[1], lines[2]

	intEnd999 := strings.Index(row999, "999") + len("999")
	dot155 := strings.Index(row155, ".")
	if dot155 < 0 {
		t.Fatalf("row = %q, want a literal \".\" for 1.55", row155)
	}
	if intEnd999 != dot155 {
		t.Errorf("row(999) = %q (integer part ends at column %d), row(1.55) = %q (decimal point at column %d), want them to match", row999, intEnd999, row155, dot155)
	}
	if !strings.HasPrefix(row155[dot155:], ".55") {
		t.Errorf("row = %q, want \".55\" to immediately follow the aligned decimal point", row155)
	}
}

// TestNumericColumns_PlainCSVStaysLeftAligned covers numericColumns' m.workbook
// == nil guard in View: a plain CSV's numeric-looking column stays
// left-aligned, since a CSV field is an untyped string that could just as
// easily be a code (see numericColumns' doc).
func TestNumericColumns_PlainCSVStaysLeftAligned(t *testing.T) {
	m := newTestModel(t, "name,amount\nalice,1\nbob,22\n")

	lines := strings.Split(stripANSI(m.View().Content), "\n")
	header, aliceRow := lines[0], lines[1]

	amountCol := strings.Index(header, "amount")
	if !strings.HasPrefix(aliceRow[amountCol:], "1") {
		t.Errorf("row = %q, want the numeric-looking column to stay left-aligned (no right-align for plain CSV)", aliceRow)
	}
}

// newTestWorkbookModelWithFormula builds a single-sheet, no-header workbook
// (A1="x", B1=100, A2="y", B2 the formula "=B1+50") for
// TestRenderExpandedCell_ShowsFormulaForXlsxFormulaCell: writeTestWorkbook
// only ever writes plain strings via SetCellStr, with no way to ask for a
// formula cell, so this builds the file directly with excelize instead.
// noHeader is forced on (headerRows=0) so data row indices line up with
// worksheet rows without depending on header auto-detection.
func newTestWorkbookModelWithFormula(t *testing.T) *Model {
	t.Helper()

	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetCellStr(sheet, "A1", "x"); err != nil {
		t.Fatalf("SetCellStr(A1): %v", err)
	}
	if err := xf.SetCellValue(sheet, "B1", 100); err != nil {
		t.Fatalf("SetCellValue(B1): %v", err)
	}
	if err := xf.SetCellStr(sheet, "A2", "y"); err != nil {
		t.Fatalf("SetCellStr(A2): %v", err)
	}
	if err := xf.SetCellFormula(sheet, "B2", "=B1+50"); err != nil {
		t.Fatalf("SetCellFormula(B2): %v", err)
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	m := NewWorkbook(path, wb, 0, true, false, true, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	return m
}

// TestRenderExpandedCell_ShowsFormulaForXlsxFormulaCell covers the new
// formula banner: a formula cell's "V" view shows "formula: =B1+50" above
// its value, a plain value cell's doesn't, and neither does a plain CSV
// session (m.workbook == nil, so there's no spreadsheet cell to ask about).
func TestRenderExpandedCell_ShowsFormulaForXlsxFormulaCell(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	// Move from A1 ("x", the initial cursor position) to B2, the formula
	// cell: one row down, one column right.
	m.handleKey(key("j"))
	m.handleKey(key("l"))
	m.handleKey(key("V"))

	view := m.renderExpandedCell()
	if !strings.Contains(view, "formula: =B1+50") {
		t.Errorf("renderExpandedCell() = %q, want a %q line", view, "formula: =B1+50")
	}
}

// TestRenderExpandedCell_NoFormulaLineForPlainValueCell is the negative
// half of TestRenderExpandedCell_ShowsFormulaForXlsxFormulaCell: A1 holds a
// plain string, not a formula, so no banner should appear.
func TestRenderExpandedCell_NoFormulaLineForPlainValueCell(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)

	m.handleKey(key("V")) // cursor starts on A1 ("x")

	view := m.renderExpandedCell()
	if strings.Contains(view, "formula:") {
		t.Errorf("renderExpandedCell() = %q, want no formula banner for a plain value cell", view)
	}
}

// TestRenderExpandedCell_NoFormulaLineForPlainCSV covers m.workbook == nil:
// a plain CSV session has no spreadsheet cell behind any value, so
// expandedFormulaLine must short-circuit rather than trying to reach a nil
// Workbook.
func TestRenderExpandedCell_NoFormulaLineForPlainCSV(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.handleKey(key("V"))

	view := m.renderExpandedCell()
	if strings.Contains(view, "formula:") {
		t.Errorf("renderExpandedCell() = %q, want no formula banner for a plain CSV session", view)
	}
}

// TestFooterPosition_ShowsExcelRefForXlsx covers a direct request: the
// footer's numeric "<row>/<rows>:<col>" pin says nothing about which
// worksheet cell it names without counting columns by hand, so an
// Excel-style reference ("B2") is appended for an xlsx session.
func TestFooterPosition_ShowsExcelRefForXlsx(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	m.handleKey(key("j")) // A1 -> A2
	m.handleKey(key("l")) // A2 -> B2

	if got := m.footerPosition(); !strings.HasSuffix(got, " B2") {
		t.Errorf("footerPosition() = %q, want it to end in \" B2\"", got)
	}
}

// TestFooterPosition_ShowsExcelRefForPlainCSVToo covers a follow-up
// request: the Excel-style ref isn't only useful for an actual xlsx
// workbook — a plain CSV is just as much a table with columns and rows,
// and xlsxindex.CellRef is pure column-letter arithmetic with no file
// access behind it, so there's no reason to withhold it just because
// m.workbook happens to be nil.
func TestFooterPosition_ShowsExcelRefForPlainCSVToo(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	if got := m.footerPosition(); got != "1/1:1 A2" {
		t.Errorf("footerPosition() = %q, want \"1/1:1 A2\" (Excel-style ref included for CSV too)", got)
	}
}

// TestScans_SeeFormulaResults covers an xlsx cell edited to a formula: the
// grid shows its result, but sort, filter, search and profile read the
// formula text, so "=1+8" sorted as text and summed as nothing.
func TestScans_SeeFormulaResults(t *testing.T) {
	newModel := func(t *testing.T) *Model {
		m := newTestWorkbookModel(t, map[string][][]string{
			"one": {{"h"}, {"1"}, {"20"}},
		}, []string{"one"})
		for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("sheet never finished indexing")
			}
		}
		m.indexingDone = true
		m.overlay.Set(0, 0, "=1+8") // shows 9, 20; as text "=1+8" sorts after "20"
		settlePreview(t, m)
		return m
	}

	t.Run("sort", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.toggleSort()())
		if got := m.order.sort; len(got) != 2 || got[0] != 0 {
			t.Errorf("ascending order = %v, want [0 1] (9 before 20)", got)
		}
	})
	t.Run("profile", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.toggleSum()())
		if m.sumResult.sum != 29 {
			t.Errorf("sum = %v, want 29", m.sumResult.sum)
		}
	})
	t.Run("filter", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.startFilterScan("<10", true, nil)())
		if got := m.order.filter; len(got) != 1 || got[0] != 0 {
			t.Errorf("&/<10 kept %v, want [0]", got)
		}
	})
}

// fakeSheets is a sheetSource whose sheets become ready only when a test
// says so, standing in for a source still loading in the background.
type fakeSheets struct {
	mu    sync.Mutex
	files []*csvindex.File
	ready []bool
}

func (f *fakeSheets) Visible(int) bool { return true }

func (f *fakeSheets) Sheet(i int) (*csvindex.File, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[i], f.ready[i], nil
}

func (f *fakeSheets) setReady(i int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready[i] = true
}

// TestHandleKey_SwitchToLoadingSheetRestartsIndexPolling covers a gt that
// lands on a sheet still loading after the first sheet has finished
// indexing. The tickMsg loop stops once the current sheet is indexed and
// nothing is pending, and only tickMsg completes a pending switch, so
// unless the switch starts the loop again the footer says "loading
// sheet..." forever and the sheet never appears.
func TestHandleKey_SwitchToLoadingSheetRestartsIndexPolling(t *testing.T) {
	m := newTestModel(t, "h\na\n")
	src := &fakeSheets{
		files: []*csvindex.File{m.file, openTestFile(t, "h\nb\nc\n")},
		ready: []bool{true, false},
	}
	m.sheets, m.sheetNames = src, []string{"one", "two"}

	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil {
		t.Fatal("precondition: polling stops once the current sheet is indexed and nothing is pending")
	}

	m.handleKey(key("g"))
	_, cmd := m.handleKey(key("t"))
	if m.pendingSheet != 1 {
		t.Fatalf("pendingSheet = %d, want 1", m.pendingSheet)
	}
	if cmd == nil {
		t.Fatal("gt onto a loading sheet returned no command; index polling is never restarted")
	}

	src.setReady(1)
	m.Update(tickMsg(time.Now()))
	if m.sheetIndex != 1 {
		t.Errorf("sheetIndex = %d, want 1 once the sheet is ready", m.sheetIndex)
	}
}

// TestTotalUnsavedEdits_RevisitedSheetCountedOnce covers the quit prompt's
// "N unsaved edit(s)" after leaving a sheet with an edit and coming back:
// applySheet restored the sheet's banked overlay as the current one but
// left the banked copy in sheetOverlays too, so totalUnsavedEdits counted
// the same edit twice.
func TestTotalUnsavedEdits_RevisitedSheetCountedOnce(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"z"}},
	}, []string{"one", "two"})

	m.overlay.Set(0, 0, "edited")
	m.dirty = true
	m.switchSheet(1, 1)
	m.switchSheet(-1, 1)

	if got := m.totalUnsavedEdits(); got != 1 {
		t.Errorf("totalUnsavedEdits() = %d, want 1", got)
	}
}

// TestUpdate_ResultFromPreviousSheetIsIgnored covers sort, filter, search
// and profile results that arrive after the sheet they were computed on
// has been switched away from. Each job captured the old sheet's rows, so
// applying its result to the new sheet meant a sort permutation or row
// numbers that don't exist there (sheet "two" has two data rows, the
// results below point at up to five). A job started after the switch must
// still be applied: dropping by generation would otherwise also hide a
// job that forgot to record its generation.
func TestUpdate_ResultFromPreviousSheetIsIgnored(t *testing.T) {
	cases := []struct {
		name    string
		start   func(m *Model) tea.Cmd
		check   func(t *testing.T, m *Model)
		applied func(m *Model) bool
	}{
		{"sort", func(m *Model) tea.Cmd { return m.toggleSort() }, func(t *testing.T, m *Model) {
			if m.order.sort != nil || m.sortCol != -1 {
				t.Errorf("sort applied to the new sheet: sortCol=%d order=%v", m.sortCol, m.order.sort)
			}
		}, func(m *Model) bool { return m.sortCol == 0 }},
		{"filter", func(m *Model) tea.Cmd { return m.startFilterScan("e", false, nil) }, func(t *testing.T, m *Model) {
			if m.order.filter != nil || m.filterQuery != "" {
				t.Errorf("filter applied to the new sheet: query=%q rows=%v", m.filterQuery, m.order.filter)
			}
		}, func(m *Model) bool { return m.filterQuery == "e" }},
		{"search", func(m *Model) tea.Cmd { return m.startSearch(regexp.MustCompile("e"), "e", true) }, func(t *testing.T, m *Model) {
			if m.row != 0 {
				t.Errorf("search moved the cursor on the new sheet to row %d", m.row)
			}
		}, func(m *Model) bool { return m.row == 1 }},
		{"profile", func(m *Model) tea.Cmd { return m.toggleSum() }, func(t *testing.T, m *Model) {
			if m.sumCol != -1 {
				t.Errorf("profile applied to the new sheet: sumCol=%d", m.sumCol)
			}
		}, func(m *Model) bool { return m.sumCol == 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestWorkbookModel(t, map[string][][]string{
				"one": {{"h"}, {"a"}, {"b"}, {"c"}, {"d"}, {"e"}},
				"two": {{"h"}, {"z"}, {"e"}},
			}, []string{"one", "two"})
			m.indexingDone = true

			cmd := tc.start(m)
			if cmd == nil {
				t.Fatal("expected the job to start")
			}
			m.switchSheet(1, 1)
			m.Update(cmd())
			tc.check(t, m)

			cmd = tc.start(m)
			if cmd == nil {
				t.Fatal("expected the job to start on the new sheet")
			}
			m.Update(cmd())
			if !tc.applied(m) {
				t.Error("a job started after the switch was not applied")
			}
		})
	}
}

// TestEditorDone_RecordsTheSheetEdited covers what an $EDITOR result has
// to carry: the sheet the edit started on, since another sheet may be on
// screen by the time the editor exits (see
// TestUpdate_EditorResultAfterSwitchStaysOnItsSheet).
func TestEditorDone_RecordsTheSheetEdited(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})
	m.switchSheet(1, 1)

	path, err := writeEditTempFile("b")
	if err != nil {
		t.Fatal(err)
	}
	msg := m.editorDone(path, 0, 0, "b")(nil).(editorFinishedMsg)
	if msg.sheet != 1 {
		t.Errorf("editorFinishedMsg.sheet = %d, want 1", msg.sheet)
	}
}

// TestUpdate_EditorResultAfterSwitchStaysOnItsSheet covers gt onto a sheet
// still loading, then v before it loads. The editor runs on the old sheet's
// cell; the switch completes while it is open, and bubbletea can deliver
// the waiting tick before the editor's result. The edit then landed on the
// new sheet at the old sheet's row and column, and a CSV autosaved it into
// the wrong file.
func TestUpdate_EditorResultAfterSwitchStaysOnItsSheet(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})
	m.switchSheet(1, 1)

	m.Update(editorFinishedMsg{sheet: 0, row: 0, col: 0, original: "a", value: "EDIT"})

	if m.overlay.Len() != 0 || m.dirty {
		t.Errorf("edit made on sheet one landed on sheet two: overlay len=%d dirty=%v", m.overlay.Len(), m.dirty)
	}
	m.switchSheet(-1, 1)
	if v, ok := m.overlay.Get(0, 0); !ok || v != "EDIT" || !m.dirty {
		t.Errorf("sheet one after switching back: (0,0)=%q,%v dirty=%v, want the edit kept and unsaved", v, ok, m.dirty)
	}
}

// TestHandleKey_ColonNAndColonPSwitchSheets covers less's own ":n"/":p"
// (next/previous file) as aliases of gt/gT, for readers who reach for
// less's keys rather than vim's. ":" followed by anything else is not a
// sequence, so that key still does its own job.
func TestHandleKey_ColonNAndColonPSwitchSheets(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}, {"b"}},
		"two": {{"h"}, {"x"}, {"y"}},
	}, []string{"one", "two"})

	m.handleKey(key(":"))
	m.handleKey(key("n"))
	if m.sheetIndex != 1 {
		t.Fatalf("after :n, sheetIndex = %d, want 1", m.sheetIndex)
	}

	m.handleKey(key(":"))
	m.handleKey(key("p"))
	if m.sheetIndex != 0 {
		t.Fatalf("after :p, sheetIndex = %d, want 0", m.sheetIndex)
	}

	m.handleKey(key(":"))
	m.handleKey(key("j"))
	if m.sheetIndex != 0 || m.row != 1 {
		t.Errorf("after :j, sheetIndex = %d row = %d, want 0 and 1 (j moves down)", m.sheetIndex, m.row)
	}
}

// TestWorkbook_SaveUndoSaveWritesTheUndo is the session-level check of
// xlsxindex's save isolation: save an edit to the workbook's own path, U
// it, save again, and the file must hold the original value. Saves that
// built on the open workbook, or on the path (which the first save
// replaced), wrote the undone edit back.
func TestWorkbook_SaveUndoSaveWritesTheUndo(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"orig"}}}, []string{"one"})
	path := m.filename
	m.overlay.Set(0, 0, "EDIT")
	m.dirty = true
	m.Update(m.startSaveWorkbook(path, nil)())
	m.undoCell()
	if msg := m.startSaveWorkbook(path, nil)().(saveResultMsg); msg.err != nil {
		t.Fatalf("second save: %v", msg.err)
	}
	saved, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = saved.Close() }()
	f, _, _ := saved.Sheet(0)
	if got, _ := f.Row(1); len(got) == 0 || got[0] != "orig" {
		t.Errorf("row after save, U, save = %v, want [orig]", got)
	}
}

// TestWorkbook_FormulaPreviewSeesOtherEdits covers a formula typed into a
// cell that refers to another edited cell: the preview calculated it from
// the workbook as opened, ignoring the other edit (saved or not), so the
// grid showed 2 where the saved workbook calculates 10.
func TestWorkbook_FormulaPreviewSeesOtherEdits(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"1"}, {"2"}}}, []string{"one"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: "5"})
	m.Update(editorFinishedMsg{row: 1, col: 0, original: "2", value: "=A2*2"})
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 0); got != "10" {
		t.Errorf("A3 =A2*2 with A2 edited to 5 shows %q, want 10", got)
	}
}

// TestWorkbook_FormulaPreviewKeepsOtherCellsTypes covers the cells a
// formula preview sets for a moment and puts back: they were put back as
// text, so a numeric cell edited and then undone with U read as text
// afterwards, and =ISNUMBER on it showed FALSE where the saved workbook
// says TRUE.
func TestWorkbook_FormulaPreviewKeepsOtherCellsTypes(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t) // B1 = 100 (a number), B2 = =B1+50
	m.Update(editorFinishedMsg{row: 0, col: 1, original: "100", value: "200"})
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=ISNUMBER(B1)"})
	settlePreview(t, m) // previews with B1 at 200
	m.row, m.col = 0, 1
	m.undoCell()
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 1); got != "TRUE" {
		t.Errorf("=ISNUMBER(B1) with B1 back to 100 shows %q, want TRUE", got)
	}
}

// TestWorkbook_FormulaPreviewKeepsBigNumbersExact covers a number with
// more than 15 significant digits in a cell a formula preview set for a
// moment: it was put back through a float, which excelize rounds to 15
// digits, so after U the grid showed a different number from the saved
// workbook's.
func TestWorkbook_FormulaPreviewKeepsBigNumbersExact(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	for ref, v := range map[string]any{"A1": "x", "B1": int64(12345678901234567), "A2": "y"} {
		if err := xf.SetCellValue("Sheet1", ref, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := xf.SetCellFormula("Sheet1", "B2", "=B1"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "big.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	m := NewWorkbook(path, wb, 0, true, false, true, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	m.indexingDone = true
	before, _ := m.cellValue(1, 1)

	m.Update(editorFinishedMsg{row: 0, col: 1, original: "12345678901234567", value: "200"})
	m.Update(editorFinishedMsg{row: 1, col: 1, original: before, value: "=B1+0"})
	settlePreview(t, m) // previews with B1 at 200
	m.row, m.col = 0, 1
	m.undoCell()
	settlePreview(t, m)
	got, _ := m.cellValue(1, 1)
	runCmd(t, m, m.startSave(path))
	saved, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = saved.Close() }()
	disk, err := saved.CalcCellValue("Sheet1", "B2")
	if err != nil {
		t.Fatal(err)
	}
	if got != disk {
		t.Errorf("=B1+0 shows %q after the preview and U, but the saved workbook gives %q", got, disk)
	}
}

// TestWorkbook_FormulaPreviewLeavesErrorCellsAlone covers a cell holding
// an error value (#DIV/0!) that a formula preview set for a moment: it
// was put back as text, so after U the cell was no longer an error, and
// =ISERROR on it showed FALSE where the saved workbook says TRUE. A cell
// that can't be put back as it was is no longer set for a preview.
func TestWorkbook_FormulaPreviewLeavesErrorCellsAlone(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	for ref, v := range map[string]any{"A1": "x", "B1": "ERRCELL", "A2": "y"} {
		if err := xf.SetCellValue("Sheet1", ref, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := xf.SetCellFormula("Sheet1", "B2", "=B1+50"); err != nil {
		t.Fatal(err)
	}
	buf, err := xf.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	// excelize can't write an error value; turn B1 into one in the XML.
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "err.xlsx")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "xl/worksheets/sheet1.xml" {
			re := regexp.MustCompile(`<c r="B1"[^>]*>.*?</c>`)
			body = re.ReplaceAll(body, []byte(`<c r="B1" t="e"><v>#DIV/0!</v></c>`))
		}
		if f.Name == "xl/sharedStrings.xml" {
			body = bytes.ReplaceAll(body, []byte("ERRCELL"), []byte("unused"))
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	m := NewWorkbook(path, wb, 0, true, false, true, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	original, _ := m.cellValue(0, 1)

	m.Update(editorFinishedMsg{row: 0, col: 1, original: original, value: "200"})
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "", value: "=ISERROR(B1)"})
	settlePreview(t, m)
	m.row, m.col = 0, 1
	m.undoCell()
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 1); got != "TRUE" {
		t.Errorf("=ISERROR(B1) with B1 back to #DIV/0! shows %q, want TRUE", got)
	}
}

// TestWorkbook_FormulaRowFollowsAnotherCellsUndo covers a formula cell
// whose preview depends on another edited cell: undoing that other cell
// left the formula's row cached with the old result, so the grid kept
// showing FALSE while V and the saved workbook said TRUE.
func TestWorkbook_FormulaRowFollowsAnotherCellsUndo(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t) // B1 = 100, B2 = =B1+50; no header
	m.Update(editorFinishedMsg{row: 0, col: 1, original: "100", value: "200"})
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=ISNUMBER(B1)"})
	settlePreview(t, m)
	_ = m.View() // caches B2's row with B1 edited (text, so FALSE)
	m.row, m.col = 0, 1
	m.undoCell()
	settlePreview(t, m)
	if view := stripANSI(m.View().Content); !strings.Contains(view, "TRUE") {
		t.Errorf("the grid still shows the old result after undoing B1:\n%s", view)
	}
}

// TestWorkbook_FormulaPreviewKeepsSharedFormulas covers a shared formula
// (one formula filled over B1:B2) whose master cell B1 a preview set for a
// moment: putting B1 back restored its own formula but not B2's, which
// had been dropped with it, so B2 was empty for the rest of the session
// and a formula on it showed 1 where the saved workbook gives 22.
func TestWorkbook_FormulaPreviewKeepsSharedFormulas(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	for ref, v := range map[string]any{"A1": 10, "A2": 20, "C1": "c"} {
		if err := xf.SetCellValue("Sheet1", ref, v); err != nil {
			t.Fatal(err)
		}
	}
	shared, ref := excelize.STCellFormulaTypeShared, "B1:B2"
	if err := xf.SetCellFormula("Sheet1", "B1", "=A1+1", excelize.FormulaOpts{Type: &shared, Ref: &ref}); err != nil {
		t.Fatal(err)
	}
	if err := xf.SetCellFormula("Sheet1", "C2", "=B2"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shared.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	m := NewWorkbook(path, wb, 0, true, false, true, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	b1, _ := m.cellValue(0, 1)
	c2, _ := m.cellValue(1, 2)

	m.Update(editorFinishedMsg{row: 0, col: 1, original: b1, value: "99"})
	m.Update(editorFinishedMsg{row: 1, col: 2, original: c2, value: "=B2+1"})
	settlePreview(t, m)
	m.row, m.col = 0, 1
	m.undoCell()
	settlePreview(t, m)
	if got, _ := m.cellValue(1, 2); got != "22" {
		t.Errorf("=B2+1 with B2 = A2+1 = 21 shows %q, want 22", got)
	}
}

// TestWorkbook_FormulaPreviewSeesOtherSheetsEdits covers a formula that
// refers to a cell on another sheet that was edited: the preview only
// applied the edits of the sheet on screen.
func TestWorkbook_FormulaPreviewSeesOtherSheetsEdits(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"x"}},
		"two": {{"h"}, {"1"}},
	}, []string{"one", "two"})
	m.switchSheet(1, 1)
	m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "1", value: "5"})
	m.switchSheet(-1, 1)
	m.Update(editorFinishedMsg{sheet: 0, row: 0, col: 0, original: "x", value: "=two!A2*2"})
	settlePreview(t, m)
	if got, _ := m.cellValue(0, 0); got != "10" {
		t.Errorf("=two!A2*2 with two!A2 edited to 5 shows %q, want 10", got)
	}
}
