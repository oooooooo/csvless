package tui

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/keymap"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/sortview"
	"github.com/oooooooo/csvless/internal/testenv"
)

func openTestFile(t *testing.T, content string) *csvindex.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func newTestModel(t *testing.T, content string) *Model {
	t.Helper()
	f := openTestFile(t, content)
	m := New("test.csv", "test.csv", f, true, false, false, false)
	m.width, m.height = 80, 10 // simulate a WindowSizeMsg without needing a real terminal
	return m
}

// newTestModelNoHeader is newTestModel with --no-header on: file row 0 is
// treated as ordinary data instead of a pinned header.
func newTestModelNoHeader(t *testing.T, content string) *Model {
	t.Helper()
	f := openTestFile(t, content)
	m := New("test.csv", "test.csv", f, true, false, true, false)
	m.width, m.height = 80, 10
	return m
}

// newTestModelCaseInsensitive is newTestModel with -i on.
func newTestModelCaseInsensitive(t *testing.T, content string) *Model {
	t.Helper()
	f := openTestFile(t, content)
	m := New("test.csv", "test.csv", f, true, false, false, true)
	m.width, m.height = 80, 10
	return m
}

// newTestModelAt is newTestModel, but backed by a real file at a real path
// instead of the "test.csv" placeholder newTestModel's savePath uses.
// Needed by anything that exercises an actual save (autosave, "w", the
// same-path-as-mmap safety) and needs to read the result back afterward,
// or that cares that savePath genuinely points at the open csvindex.File.
func newTestModelAt(t *testing.T, name, content string) (path string, m *Model) {
	t.Helper()
	path = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	m = New(path, path, f, true, false, false, false)
	m.width, m.height = 80, 10
	return path, m
}

// key builds a single-rune key press, matching every call site in this file
// (none type more than one character in a single event).
func key(s string) tea.KeyPressMsg {
	r := []rune(s)[0]
	return tea.KeyPressMsg{Text: s, Code: r}
}

func keyEnter() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyEnter} }

// runCmd executes a tea.Cmd the way bubbletea's runtime would (in its own
// goroutine, feeding the resulting Msg back through Update) and returns any
// further Cmd that produced. Fails the test if cmd is nil where a result
// was expected.
func runCmd(t *testing.T, m *Model, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a non-nil tea.Cmd")
	}
	msg := cmd()
	_, next := m.Update(msg)
	return next
}

func TestHandleKey_UnboundKeyIsNoop(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n5,6\n")
	m.row, m.col = 1, 1

	m.handleKey(key("z"))

	if m.row != 1 || m.col != 1 {
		t.Errorf("row/col = %d/%d, want unchanged 1/1 (zero-value Action must not act as MoveLeft)", m.row, m.col)
	}
}

func TestHandleKey_HJKLNavigation(t *testing.T) {
	m := newTestModel(t, "a,b,c\n1,2,3\n4,5,6\n7,8,9\n")

	m.handleKey(key("j"))
	if m.row != 1 {
		t.Errorf("after j, row = %d, want 1", m.row)
	}
	m.handleKey(key("l"))
	if m.col != 1 {
		t.Errorf("after l, col = %d, want 1", m.col)
	}
	m.handleKey(key("h"))
	if m.col != 0 {
		t.Errorf("after h, col = %d, want 0", m.col)
	}
	m.handleKey(key("k"))
	if m.row != 0 {
		t.Errorf("after k, row = %d, want 0", m.row)
	}
}

func TestHandleKey_CursorClampedAtBounds(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key("h")) // already at col 0
	if m.col != 0 {
		t.Errorf("col = %d, want clamped to 0", m.col)
	}
	m.handleKey(key("k")) // already at row 0
	if m.row != 0 {
		t.Errorf("row = %d, want clamped to 0", m.row)
	}
}

func TestHandleKey_GGSequenceGoesToTop(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n4\n5\n")
	m.row = 3

	m.handleKey(key("g"))
	if m.row != 3 {
		t.Errorf("after first g, row should not have moved yet: got %d", m.row)
	}
	m.handleKey(key("g"))
	if m.row != 0 {
		t.Errorf("after gg, row = %d, want 0", m.row)
	}
}

func TestHandleKey_CapitalGGoesToBottom(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.handleKey(key("G"))
	if m.row != 2 {
		t.Errorf("after G, row = %d, want 2 (last data row)", m.row)
	}
}

// TestHandleKey_LessAliasesJumpTopAndBottom covers less's own "<"/">"
// synonyms for "g"/"G" (first/last row), added alongside vi's own gg/G.
func TestHandleKey_LessAliasesJumpTopAndBottom(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.row = 1
	m.handleKey(key(">"))
	if m.row != 2 {
		t.Errorf("after '>', row = %d, want 2 (last data row)", m.row)
	}
	m.handleKey(key("<"))
	if m.row != 0 {
		t.Errorf("after '<', row = %d, want 0 (first data row)", m.row)
	}
}

// TestHandleKey_BareGTimesOutToGoToTop covers less's own "g" (jump to
// first line): unlike "gg", a lone "g" with nothing following must still
// eventually fire GoToTop rather than waiting forever — see keySeqTimeout's
// doc. The real tea.Tick-based timer isn't exercised here (that would mean
// a real sleep in the test); keySeqTimeoutMsg is delivered directly, the
// same way other async result messages (sortResultMsg etc.) are tested
// elsewhere in this file.
func TestHandleKey_BareGTimesOutToGoToTop(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.row = 2

	_, cmd := m.handleKey(key("g"))
	if cmd == nil {
		t.Fatal("expected a Cmd (the armed timeout) from a lone 'g'")
	}
	if m.row != 2 {
		t.Errorf("row = %d, want unchanged 2 (GoToTop must not fire before the timeout)", m.row)
	}
	if m.pending != "g" {
		t.Fatalf("pending = %q, want \"g\" buffered", m.pending)
	}

	m.Update(keySeqTimeoutMsg{gen: m.pendingGen})
	if m.row != 0 {
		t.Errorf("row = %d, want 0 after the timeout fires GoToTop", m.row)
	}
	if m.pending != "" {
		t.Errorf("pending = %q, want cleared after the timeout dispatches", m.pending)
	}
}

// TestHandleKey_GtBeforeTimeoutPreventsStaleGoToTop covers the case the
// timeout exists to avoid misfiring in: completing "gt" before the timer
// elapses must dispatch NextSheet, not also (or instead) fire a stale
// GoToTop once the original timer eventually elapses.
func TestHandleKey_GtBeforeTimeoutPreventsStaleGoToTop(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
		"two": {{"h"}, {"b"}},
	}, []string{"one", "two"})

	m.handleKey(key("g"))
	gen := m.pendingGen
	m.handleKey(key("t"))
	if m.sheetIndex != 1 {
		t.Fatalf("after gt, sheetIndex = %d, want 1", m.sheetIndex)
	}

	// Switching sheets itself resets the cursor to the top (applySheet),
	// so row alone can't distinguish "reset by the sheet switch" from "reset
	// by a wrongly-late GoToTop" — move away from 0 first so a stale
	// GoToTop landing on top of it would be visible.
	m.row = 3

	// The timer armed for the original lone "g" is now stale: pendingGen
	// moved on when "t" completed the sequence. Delivering it late must be
	// a no-op, not a wrongly-late GoToTop.
	m.Update(keySeqTimeoutMsg{gen: gen})
	if m.row != 3 {
		t.Errorf("row = %d, want unchanged 3 (stale timeout must not fire GoToTop)", m.row)
	}
}

func TestHandleKey_NumericPrefixG(t *testing.T) {
	m := newTestModel(t, "a\n0\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n")
	m.handleKey(key("1"))
	m.handleKey(key("2"))
	m.handleKey(key("G"))
	if m.row != 11 {
		t.Errorf("after 12G, row = %d, want 11 (0-based row for 1-based line 12)", m.row)
	}
}

func TestHandleKey_NumericPrefixGClampsOutOfRange(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.handleKey(key("9"))
	m.handleKey(key("9"))
	m.handleKey(key("9"))
	m.handleKey(key("G"))
	if m.row != m.maxRow() {
		t.Errorf("after 999G on a 3-row file, row = %d, want clamped to maxRow() = %d", m.row, m.maxRow())
	}
}

func TestHandleKey_BareZeroIsLineStart(t *testing.T) {
	m := newTestModel(t, "a,b,c\n1,2,3\n")
	m.handleKey(key("l"))
	m.handleKey(key("l"))
	m.handleKey(key("0"))
	if m.col != 0 {
		t.Errorf("after 0 (no preceding digits), col = %d, want 0 (LineStart)", m.col)
	}
}

func TestHandleKey_UnconsumedCountIsDropped(t *testing.T) {
	// "5" then "j" (MoveDown, which ignores count): the buffered "5" must
	// not leak into a later, unrelated "G".
	m := newTestModel(t, "a\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
	m.handleKey(key("5"))
	m.handleKey(key("j"))
	if m.row != 1 {
		t.Fatalf("after 5j, row = %d, want 1 (count should not affect MoveDown)", m.row)
	}
	m.handleKey(key("G"))
	if m.row != m.maxRow() {
		t.Errorf("after a bare G following 5j, row = %d, want maxRow() = %d (stale count from 5j must not leak in)", m.row, m.maxRow())
	}
}

func TestHandleKey_CountDroppedAfterCancelledQuitConfirm(t *testing.T) {
	// "5" then "q" with unsaved edits opens the quit-confirm prompt; any
	// key other than y/w cancels it. The buffered "5" must not resurface
	// once back in modeNormal.
	m := newTestModel(t, "a\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
	m.dirty = true
	m.handleKey(key("5"))
	m.handleKey(key("q"))
	if m.mode != modeConfirmQuit {
		t.Fatalf("mode = %v, want modeConfirmQuit", m.mode)
	}
	m.handleConfirmQuitKey(key("x"))
	if m.mode != modeNormal {
		t.Fatalf("mode = %v, want modeNormal after cancelling", m.mode)
	}
	m.handleKey(key("G"))
	if m.row != m.maxRow() {
		t.Errorf("after G post-cancel, row = %d, want maxRow() = %d (stale count from before the quit prompt must not leak in)", m.row, m.maxRow())
	}
}

func TestCopyCellToClipboard(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 1

	var wrote string
	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error {
		wrote = text
		return nil
	}
	defer func() { clipboardWrite = old }()

	pressClipboardKey(t, m, "y")

	if wrote != "2" {
		t.Errorf("clipboard got %q, want %q", wrote, "2")
	}
	if m.statusMsg != "copied to clipboard" {
		t.Errorf("statusMsg = %q, want %q", m.statusMsg, "copied to clipboard")
	}
}

func TestCopyCellToClipboard_WriteErrorSetsStatusMsg(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.row, m.col = 0, 0

	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error { return errors.New("no clipboard backend") }
	defer func() { clipboardWrite = old }()

	pressClipboardKey(t, m, "y")

	if m.statusMsg != "copy failed: no clipboard backend" {
		t.Errorf("statusMsg = %q, want a copy-failed message", m.statusMsg)
	}
}

// TestPasteFromClipboard covers "p", the write counterpart to "y": it
// overwrites the current cell with whatever's on the clipboard.
func TestPasteFromClipboard(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 1

	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "pasted-value", nil }
	defer func() { clipboardRead = old }()

	pressClipboardKey(t, m, "p")

	if got, ok := m.cellValue(0, 1); !ok || got != "pasted-value" {
		t.Errorf("cellValue(0,1) = %q, %v, want %q, true", got, ok, "pasted-value")
	}
	if !m.dirty {
		t.Error("expected dirty = true after a paste")
	}
	if m.statusMsg != "pasted from clipboard" {
		t.Errorf("statusMsg = %q, want %q", m.statusMsg, "pasted from clipboard")
	}
}

func TestPasteFromClipboard_ReadErrorSetsStatusMsgAndLeavesCellUnchanged(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.row, m.col = 0, 0

	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "", errors.New("no clipboard backend") }
	defer func() { clipboardRead = old }()

	pressClipboardKey(t, m, "p")

	if m.statusMsg != "paste failed: no clipboard backend" {
		t.Errorf("statusMsg = %q, want a paste-failed message", m.statusMsg)
	}
	if m.dirty {
		t.Error("a failed paste must not mark the model dirty")
	}
	if got, ok := m.cellValue(0, 0); !ok || got != "1" {
		t.Errorf("cellValue(0,0) = %q, %v, want unchanged %q, true", got, ok, "1")
	}
}

// TestPasteFromClipboard_AutosavesWithDefaultPath covers the same
// same-path autosave rule an $EDITOR edit gets (see editorFinishedMsg's
// doc): a paste is just as deliberate a commit, so it shouldn't wait for
// an explicit "w".
func TestPasteFromClipboard_AutosavesWithDefaultPath(t *testing.T) {
	path, m := newTestModelAt(t, "paste.csv", "a,b\n1,2\n")
	m.row, m.col = 0, 1

	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "99", nil }
	defer func() { clipboardRead = old }()

	cmd := pressClipboardKey(t, m, "p")
	if cmd == nil {
		t.Fatal("expected a save Cmd from a paste with a default save path")
	}
	runCmd(t, m, cmd)

	if m.dirty {
		t.Error("expected dirty = false once the autosave succeeds")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "a,b\n1,99\n"; string(got) != want {
		t.Errorf("file after paste = %q, want %q", string(got), want)
	}
}

func TestHandleKey_DeadEndSequenceRetriesLastKey(t *testing.T) {
	// "g" then "j": "gj" isn't bound, so it should fall back to treating
	// the second key ("j") as a fresh, valid action (move down).
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.handleKey(key("g"))
	m.handleKey(key("j"))
	if m.row != 1 {
		t.Errorf("row = %d, want 1 (j should still work after a dead-end gj)", m.row)
	}
}

func TestHandleKey_QuitReturnsTeaQuitCmd(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	_, cmd := m.handleKey(key("q"))
	if cmd == nil {
		t.Fatal("expected a tea.Quit cmd, got nil")
	}
}

func TestHandleKey_QuitWithUnsavedEditsAsksForConfirmation(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.dirty = true

	_, cmd := m.handleKey(key("q"))
	if cmd != nil {
		t.Fatal("expected no tea.Quit cmd yet; should ask for confirmation first")
	}
	if m.mode != modeConfirmQuit {
		t.Errorf("mode = %v, want modeConfirmQuit", m.mode)
	}
}

// TestHandleKey_QuitAfterAutosavedEditNeedsNoConfirmation chains the full
// happy path together: edit a cell, let it autosave (a real file has a
// default path, so editorFinishedMsg's handling saves immediately), then
// quit -- since nothing is left unsaved, "q" must quit right away instead
// of asking for confirmation.
func TestHandleKey_QuitAfterAutosavedEditNeedsNoConfirmation(t *testing.T) {
	_, m := newTestModelAt(t, "chain.csv", "a,b\n1,2\n")

	_, saveCmd := m.Update(editorFinishedMsg{row: 0, col: 1, value: "99"})
	runCmd(t, m, saveCmd)
	if m.dirty {
		t.Fatal("expected dirty = false once the autosave succeeds")
	}

	_, cmd := m.handleKey(key("q"))
	if cmd == nil {
		t.Fatal("expected an immediate tea.Quit cmd; the edit is already saved")
	}
	if m.mode == modeConfirmQuit {
		t.Error("should not ask for confirmation when there's nothing unsaved")
	}
}

func TestHandleConfirmQuitKey_YConfirmsQuit(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.mode = modeConfirmQuit

	_, cmd := m.handleConfirmQuitKey(key("y"))
	if cmd == nil {
		t.Fatal("expected a tea.Quit cmd after confirming with 'y'")
	}
}

func TestHandleConfirmQuitKey_AnyOtherKeyCancels(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.mode = modeConfirmQuit

	_, cmd := m.handleConfirmQuitKey(key("n"))
	if cmd != nil {
		t.Error("expected no tea.Quit cmd when cancelling")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal after cancelling", m.mode)
	}
}

// TestHandleConfirmQuitKey_WSavesThenQuits exercises the full "w" flow at
// the unsaved-edits quit prompt: it must actually save before quitting,
// not just quit — so it needs a real file (not newTestModel's placeholder
// "test.csv" savePath, which doesn't point at the open csvindex.File) to
// verify the save really landed.
func TestHandleConfirmQuitKey_WSavesThenQuits(t *testing.T) {
	path, m := newTestModelAt(t, "quitsave.csv", "a,b\n1,2\n")
	m.overlay.Set(0, 1, "99")
	m.dirty = true
	m.mode = modeConfirmQuit

	_, cmd := m.handleConfirmQuitKey(key("w"))
	if cmd == nil {
		t.Fatal("expected a save Cmd from 'w'")
	}
	if m.saveRunning == nil || !m.saveRunning.quit {
		t.Fatal("expected the running save to carry the quit")
	}

	// Run the save Cmd and feed its result back through Update, the way
	// bubbletea's runtime would.
	saveMsg := cmd()
	_, quitCmd := m.Update(saveMsg)
	if quitCmd == nil {
		t.Fatal("expected a Cmd once the save succeeds")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Error("expected the save's follow-up Cmd to be tea.Quit")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "a,b\n1,99\n"; string(got) != want {
		t.Errorf("file after w-then-quit = %q, want %q", string(got), want)
	}
}

// TestHandleConfirmQuitKey_WWithNoSavePathPromptsThenQuits covers piped
// stdin: there's no default path for "w" to save to, so it must open the
// same save-path prompt the plain "w" key does, and only quit once a path
// is actually supplied and the save behind it succeeds.
func TestHandleConfirmQuitKey_WWithNoSavePathPromptsThenQuits(t *testing.T) {
	m := newTestStdinModel(t, "a\n1\n")
	m.dirty = true
	m.mode = modeConfirmQuit

	// Not asserting the Cmd here is non-nil: with the virtual cursor
	// turned off (see newInput), textinput.Focus() has no blink loop left
	// to start and legitimately returns nil on success now — mode and
	// quitAfterSave below are the reliable signals.
	m.handleConfirmQuitKey(key("w"))
	if m.mode != modeSavePrompt {
		t.Errorf("mode = %v, want modeSavePrompt", m.mode)
	}
	if !m.quitAfterSave {
		t.Error("expected quitAfterSave to be pending while the path prompt is open")
	}

	outPath := filepath.Join(t.TempDir(), "stdin-quit-save.csv")
	m.input.SetValue(outPath)
	_, saveCmd := m.handleSavePromptKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if saveCmd == nil {
		t.Fatal("expected a save Cmd after entering a path")
	}

	saveMsg := saveCmd()
	_, quitCmd := m.Update(saveMsg)
	if quitCmd == nil {
		t.Fatal("expected a Cmd once the save succeeds")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Error("expected the save's follow-up Cmd to be tea.Quit")
	}
}

// TestUpdate_SaveResultMsg_FailureClearsQuitAfterSave ensures a failed
// save can never be silently treated as a green light to quit.
func TestUpdate_SaveResultMsg_FailureClearsQuitAfterSave(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.dirty = true

	_, cmd := m.Update(saveResultMsg{path: "x", req: saveRequest{path: "x", key: saveKey("x"), quit: true}, err: errors.New("boom")})
	if cmd != nil {
		t.Error("a failed save must not quit")
	}
	if !m.dirty {
		t.Error("a failed save must leave dirty set")
	}
}

func TestUpdate_EditorFinishedMsg_SetsDirty(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.savePath = "" // avoid the autosave path so dirty isn't cleared again

	m.Update(editorFinishedMsg{row: 0, col: 0, value: "9"})

	if !m.dirty {
		t.Error("expected dirty = true after a committed $EDITOR edit")
	}
}

func TestUpdate_SaveResultMsg_ClearsDirtyOnSuccessOnly(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.dirty = true

	m.Update(saveResultMsg{path: "x", err: errors.New("boom")})
	if !m.dirty {
		t.Error("a failed save must not clear dirty")
	}

	own := saveRequest{path: m.savePath, key: saveKey(m.savePath), toOpened: true}
	m.Update(saveResultMsg{path: m.savePath, req: own, err: nil, saved: map[int]*edits.Overlay{0: m.overlay.Clone()}})
	if m.dirty {
		t.Error("a successful save must clear dirty")
	}
}

func TestHandleKey_ExpandCellTogglesMode(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.handleKey(key("V"))
	if m.mode != modeExpandedCell {
		t.Errorf("mode = %v, want modeExpandedCell", m.mode)
	}
	m.handleKey(key("x")) // any key dismisses
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal after dismiss", m.mode)
	}
}

// TestHandleExpandedCellKey_SpacePagesDown is the same lesson as
// TestHandleKey_EnterMovesDownLikeLess applied to handleExpandedCellKey's
// own space-bar case: bubbletea v2's KeyPressMsg.String() reports the space
// bar as "space", not the literal " " the switch used to match on, so
// space fell through to the default case and dismissed the overlay instead
// of paging down.
func TestHandleExpandedCellKey_SpacePagesDown(t *testing.T) {
	long := strings.Repeat("word ", 400) // wraps to well over one screen at width 80
	m := newTestModel(t, "a\n"+long+"\n")
	m.handleKey(key("V"))
	if m.mode != modeExpandedCell {
		t.Fatalf("mode = %v, want modeExpandedCell", m.mode)
	}

	m.handleExpandedCellKey(key(" "))
	if m.mode != modeExpandedCell {
		t.Errorf("mode = %v, want still modeExpandedCell (space must page down, not dismiss)", m.mode)
	}
	if m.expandedScroll == 0 {
		t.Error("expandedScroll = 0, want > 0 after space pages down")
	}
}

// TestRenderExpandedCell_HintShowsVForEdit covers the hint text staying in
// sync with startExternalEdit's actual key: it used to say "e edit" from
// before "v" (not "e") became the edit key everywhere else.
func TestRenderExpandedCell_HintShowsVForEdit(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.handleKey(key("V"))

	view := m.renderExpandedCell()
	if !strings.Contains(view, "v edit") {
		t.Errorf("renderExpandedCell() = %q, want a %q hint", view, "v edit")
	}
	if strings.Contains(view, "e edit") {
		t.Errorf("renderExpandedCell() = %q, stale %q hint should be gone", view, "e edit")
	}
}

// TestHandleKey_EnterMovesDownLikeLess covers less's own convention: Enter
// (like j/down) advances one line, rather than expanding the cell — freed
// up for "V" now that "v" is EditCell (see the keymap.Vi doc).
func TestHandleKey_EnterMovesDownLikeLess(t *testing.T) {
	// Uses the real tea.KeyEnter type (not the "enter" string via a Runes
	// KeyMsg), the same lesson learned from the space-bar bug: bubbletea
	// key types must be exercised as bubbletea actually sends them.
	m := newTestModel(t, "a\n1\n2\n3\n")
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (Enter no longer expands the cell)", m.mode)
	}
	if m.row != 1 {
		t.Errorf("row = %d, want 1 (Enter should move down one line, like j)", m.row)
	}
}

func TestToggleSort_CyclesAscDescOff(t *testing.T) {
	m := newTestModel(t, "name,n\nb,2\na,3\nc,1\n")

	// Column 1 ("n") ascending: c(1), b(2), a(3) -> data rows 2,0,1.
	m.col = 1
	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if m.sortCol != 1 || m.sortDir != sortview.Asc {
		t.Fatalf("after first s: sortCol=%d sortDir=%v, want col=1 dir=Asc", m.sortCol, m.sortDir)
	}
	wantAsc := []uint32{2, 0, 1}
	if !equalOrder(m.order.sort, wantAsc) {
		t.Errorf("ascending order = %v, want %v", m.order.sort, wantAsc)
	}

	// Second s on the same column: descending.
	_, cmd = m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if m.sortDir != sortview.Desc {
		t.Fatalf("after second s: sortDir=%v, want Desc", m.sortDir)
	}
	wantDesc := []uint32{1, 0, 2}
	if !equalOrder(m.order.sort, wantDesc) {
		t.Errorf("descending order = %v, want %v", m.order.sort, wantDesc)
	}

	// Third s: back to unsorted (original file order).
	_, cmd = m.handleKey(key("s"))
	if cmd != nil {
		t.Error("clearing sort should not need an async Cmd")
	}
	if m.sortCol != -1 || m.order.sort != nil {
		t.Errorf("after third s: sortCol=%d order.sort=%v, want cleared", m.sortCol, m.order.sort)
	}
}

func TestToggleSort_NewColumnStartsAscending(t *testing.T) {
	m := newTestModel(t, "a,b\n2,z\n1,y\n")
	m.col = 0
	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)

	m.col = 1
	_, cmd = m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if m.sortCol != 1 || m.sortDir != sortview.Asc {
		t.Errorf("switching column should reset to ascending: col=%d dir=%v", m.sortCol, m.sortDir)
	}
}

func TestToggleSort_RepeatPressWhileSortingIsIgnored(t *testing.T) {
	// Regression test: sortCol/sortDir aren't updated until a sort's async
	// key-extraction pass returns its result, so on a big file (where that
	// pass can take a while) an impatient repeat press of 's' used to read
	// those same stale, not-yet-updated fields and dispatch a second
	// identical ascending sort instead of advancing toward descending/off —
	// the cycle looked stuck no matter how many times 's' was pressed.
	m := newTestModel(t, "name,n\nb,2\na,3\nc,1\n")
	m.col = 1

	_, cmd1 := m.handleKey(key("s"))
	if cmd1 == nil {
		t.Fatal("expected a sort Cmd")
	}
	if !m.sorting {
		t.Fatal("sorting flag should be set immediately after dispatching the sort")
	}

	_, cmd2 := m.handleKey(key("s"))
	if cmd2 != nil {
		t.Error("a repeat 's' while a sort is still in flight should not dispatch another Cmd")
	}
	if m.sortDir == sortview.Desc {
		t.Error("repeat press should not have advanced sortDir before the first sort even finished")
	}

	runCmd(t, m, cmd1)
	if m.sorting {
		t.Error("sorting flag should clear once the result arrives")
	}
	if m.sortCol != 1 || m.sortDir != sortview.Asc {
		t.Errorf("after the sort resolves: sortCol=%d sortDir=%v, want col=1 dir=Asc", m.sortCol, m.sortDir)
	}
}

// searchFor drives handleKey through "/" -> type query -> enter, the same
// path a real key sequence would take, and runs the resulting async search
// Cmd to completion.
func searchFor(t *testing.T, m *Model, query string) {
	t.Helper()
	// Not asserting the Cmd here is non-nil: with the virtual cursor
	// turned off (see newInput), textinput.Focus() has no blink loop left
	// to start and legitimately returns nil on success now — mode is the
	// reliable signal.
	m.handleKey(key("/"))
	if m.mode != modeSearch {
		t.Fatalf("mode = %v, want modeSearch", m.mode)
	}
	m.input.SetValue(query)
	_, cmd := m.handleSearchKey(keyEnter())
	runCmd(t, m, cmd)
}

// searchBackwardFor is searchFor's "?" counterpart (less's search-upward).
func searchBackwardFor(t *testing.T, m *Model, query string) {
	t.Helper()
	m.handleKey(key("?"))
	if m.mode != modeSearch {
		t.Fatalf("mode = %v, want modeSearch", m.mode)
	}
	if m.input.Prompt != "?" {
		t.Fatalf("input.Prompt = %q, want \"?\"", m.input.Prompt)
	}
	m.input.SetValue(query)
	_, cmd := m.handleSearchKey(keyEnter())
	runCmd(t, m, cmd)
}

// TestHandleKey_SearchBackwardFindsMatchScanningUp covers "?" (less's
// search-upward): unlike "/", it must start scanning from just before the
// cursor and move toward the top of the file.
func TestHandleKey_SearchBackwardFindsMatchScanningUp(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nfoo\nbaz\n")
	m.row = 3 // "baz"

	searchBackwardFor(t, m, "foo")

	if m.row != 2 {
		t.Errorf("row = %d, want 2 (the nearest 'foo' above the starting row)", m.row)
	}
}

// TestSearchAgain_NRepeatsBackwardAfterQuestionMarkQuery covers less/vi's
// direction convention generalized to "?": 'n' repeats the search in
// whichever direction it was originally confirmed (backward here, since it
// started with "?"), and 'N' reverses it — the opposite of what "/" gives.
func TestSearchAgain_NRepeatsBackwardAfterQuestionMarkQuery(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nfoo\nbaz\n")
	m.row = 3 // "baz"

	searchBackwardFor(t, m, "foo")
	if m.row != 2 {
		t.Fatalf("first search: row = %d, want 2", m.row)
	}

	_, cmd := m.handleKey(key("n"))
	runCmd(t, m, cmd)
	if m.row != 0 {
		t.Errorf("after n: row = %d, want 0 (n repeats the original backward direction)", m.row)
	}

	_, cmd = m.handleKey(key("N"))
	runCmd(t, m, cmd)
	if m.row != 2 {
		t.Errorf("after N: row = %d, want 2 (N reverses to forward)", m.row)
	}
}

func TestHandleKey_SearchFindsMatchAndMovesCursor(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\ncarol,kyoto\n")
	m.row, m.col = 0, 0

	searchFor(t, m, "osaka")

	if m.row != 1 || m.col != 1 {
		t.Errorf("row/col = %d/%d, want 1/1 (the row/col containing %q)", m.row, m.col, "osaka")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal after search completes", m.mode)
	}
}

func TestHandleKey_SearchNotFound(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\n")
	m.row, m.col = 0, 0

	searchFor(t, m, "nowhere")

	if m.row != 0 || m.col != 0 {
		t.Errorf("row/col = %d/%d, want unchanged 0/0 when nothing matches", m.row, m.col)
	}
	if !strings.Contains(m.statusMsg, "not found") {
		t.Errorf("statusMsg = %q, want it to mention the pattern was not found", m.statusMsg)
	}
}

func TestHandleKey_SearchRegexMetacharactersMatch(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\nbob,twenty\ncarol,25\n")
	m.row, m.col = 0, 0

	// Search starts at the cell just past the cursor, row 0's "30": the
	// anchored pattern matches it, though "alice" before it doesn't.
	searchFor(t, m, `^\d+$`)
	if m.row != 0 || m.col != 1 {
		t.Errorf("row/col = %d/%d, want 0/1 (\"30\", the first purely-numeric cell after the cursor)", m.row, m.col)
	}

	// The next match skips "twenty", which the anchors rule out.
	_, cmd := m.handleKey(key("n"))
	runCmd(t, m, cmd)
	if m.row != 2 || m.col != 1 {
		t.Errorf("after n, row/col = %d/%d, want 2/1 (\"25\")", m.row, m.col)
	}
}

func TestHandleKey_SearchInvalidPatternShowsError(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\n")
	m.row, m.col = 0, 0

	m.handleKey(key("/"))
	m.input.SetValue("[")
	_, cmd := m.handleSearchKey(keyEnter())

	if cmd != nil {
		t.Error("an invalid pattern should not dispatch a search Cmd")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (invalid pattern should bail out of the prompt)", m.mode)
	}
	if !strings.Contains(m.statusMsg, "invalid pattern") {
		t.Errorf("statusMsg = %q, want it to mention an invalid pattern", m.statusMsg)
	}
	if m.searching {
		t.Error("searching should not be set for a pattern that never compiled")
	}
}

func TestHandleKey_SearchCaseInsensitiveMatchesDifferentCase(t *testing.T) {
	m := newTestModelCaseInsensitive(t, "name,city\nalice,TOKYO\nbob,osaka\n")
	m.row, m.col = 0, 0

	searchFor(t, m, "tokyo")

	if m.row != 0 || m.col != 1 {
		t.Errorf("row/col = %d/%d, want 0/1 (case-insensitive match against TOKYO)", m.row, m.col)
	}
}

func TestHandleKey_SearchCaseSensitiveByDefaultMisses(t *testing.T) {
	// Same fixture as the case-insensitive test above, but on a plain
	// (non -i) model: "tokyo" must NOT match "TOKYO" by default.
	m := newTestModel(t, "name,city\nalice,TOKYO\nbob,osaka\n")
	m.row, m.col = 0, 0

	searchFor(t, m, "tokyo")

	if m.row != 0 || m.col != 0 {
		t.Errorf("row/col = %d/%d, want unchanged 0/0 (case-sensitive by default, TOKYO != tokyo)", m.row, m.col)
	}
}

func TestIsPlainLiteral(t *testing.T) {
	cases := map[string]bool{
		"osaka":   true,
		"foo bar": true,
		`\d+`:     false,
		"a.b":     false,
		"a|b":     false,
		"[abc]":   false,
		"a+":      false,
		"a,b (c)": false, // parens are regex metacharacters even though this reads like plain text
	}
	for pattern, want := range cases {
		if got := isPlainLiteral(pattern); got != want {
			t.Errorf("isPlainLiteral(%q) = %v, want %v", pattern, got, want)
		}
	}
}

func TestHandleKey_SearchNextCyclesThroughMatchesAndWraps(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nfoo\nbaz\n")
	m.row = 0 // row 0 = "foo"

	searchFor(t, m, "foo")
	if m.row != 2 {
		t.Fatalf("first search: row = %d, want 2 (next 'foo' after row 0)", m.row)
	}

	_, cmd := m.handleKey(key("n"))
	runCmd(t, m, cmd)
	if m.row != 0 {
		t.Errorf("after n: row = %d, want 0 (wrapped back to the first 'foo')", m.row)
	}
	if !strings.Contains(m.statusMsg, "wrapped") {
		t.Errorf("statusMsg = %q, want a note that the search wrapped (vi's \"hit BOTTOM, continuing at TOP\")", m.statusMsg)
	}
}

// TestHandleKey_SearchNextWithOnlyOneMatchStillReportsWrapped covers the
// scenario that looked like a hang in practice: a query with exactly one
// match anywhere in the file. 'n' re-lands on that same cell every time,
// so without an explicit "wrapped" status nothing on screen ever changes
// and a completed search is indistinguishable from one still running.
// TestHandleKey_SearchNextWithOnlyOneMatchReportsNoOtherMatches covers the
// case that looked like a hang in practice: a query with exactly one match
// anywhere in the file. 'n' re-lands on that same cell every time it's
// pressed, so a plain "search wrapped" (accurate, but phrased for the
// "found a different, earlier match" case) risks reading as another
// unmoved-cursor non-event; "no other matches" says outright that the scan
// finished and there's nothing else to find.
func TestHandleKey_SearchNextWithOnlyOneMatchReportsNoOtherMatches(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nbaz\n")
	m.row = 0

	searchFor(t, m, "foo")
	if m.row != 0 {
		t.Fatalf("first search: row = %d, want 0 (the only 'foo')", m.row)
	}

	_, cmd := m.handleKey(key("n"))
	runCmd(t, m, cmd)
	if m.row != 0 {
		t.Errorf("after n: row = %d, want 0 (still the only match)", m.row)
	}
	if !strings.Contains(m.statusMsg, "no other matches") {
		t.Errorf("statusMsg = %q, want a note that there's no other match, not just a generic wrap notice", m.statusMsg)
	}
}

// TestHandleKey_SearchFindsMatchWithoutWrappingReportsNoWrap guards the
// flip side: a match found without crossing the file boundary must not
// claim it wrapped.
func TestHandleKey_SearchFindsMatchWithoutWrappingReportsNoWrap(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nfoo\nbaz\n")
	m.row = 0

	searchFor(t, m, "foo")
	if m.row != 2 {
		t.Fatalf("row = %d, want 2 (next 'foo' after row 0, no wrap needed)", m.row)
	}
	if strings.Contains(m.statusMsg, "wrapped") {
		t.Errorf("statusMsg = %q, should not mention wrapping for a match found without crossing the boundary", m.statusMsg)
	}
}

func TestHandleKey_SearchPrevMovesBackward(t *testing.T) {
	m := newTestModel(t, "n\nfoo\nbar\nfoo\nbaz\n")
	m.row = 0

	searchFor(t, m, "foo")
	if m.row != 2 {
		t.Fatalf("first search: row = %d, want 2", m.row)
	}

	_, cmd := m.handleKey(key("N"))
	runCmd(t, m, cmd)
	if m.row != 0 {
		t.Errorf("after N: row = %d, want 0 (the previous 'foo' before row 2)", m.row)
	}
}

func TestHandleKey_SearchNextWithNoPreviousQueryIsNoop(t *testing.T) {
	m := newTestModel(t, "a\n1\n2\n")
	_, cmd := m.handleKey(key("n"))
	if cmd != nil {
		t.Error("n with no previous search should not dispatch a Cmd")
	}
	if !strings.Contains(m.statusMsg, "no previous search") {
		t.Errorf("statusMsg = %q, want a hint that there's no previous search", m.statusMsg)
	}
}

func TestHandleKey_RepeatSearchWhileInFlightIsIgnored(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\n")

	m.handleKey(key("/"))
	m.input.SetValue("osaka")
	_, cmd1 := m.handleSearchKey(keyEnter())
	if cmd1 == nil {
		t.Fatal("expected a search Cmd")
	}
	if !m.searching {
		t.Fatal("searching flag should be set immediately after dispatching the search")
	}

	_, cmd2 := m.handleKey(key("/"))
	if cmd2 != nil {
		t.Error("starting a new search while one is still in flight should not dispatch another Cmd")
	}
	if m.mode != modeNormal {
		t.Error("'/' while a search is in flight should not have entered search-input mode")
	}

	runCmd(t, m, cmd1)
	if m.searching {
		t.Error("searching flag should clear once the result arrives")
	}
}

// filterFor mirrors searchFor: opens the "&" prompt, types query, confirms
// it, and runs the resulting async Cmd to completion.
func filterFor(t *testing.T, m *Model, query string) {
	t.Helper()
	m.handleKey(key("&"))
	if m.mode != modeFilter {
		t.Fatalf("mode = %v, want modeFilter", m.mode)
	}
	m.input.SetValue(query)
	_, cmd := m.handleFilterKey(keyEnter())
	runCmd(t, m, cmd)
}

func TestFilter_NarrowsRows(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\ncarol,tokyo\n")

	filterFor(t, m, "tokyo")

	if got := m.dataRowCount(); got != 2 {
		t.Fatalf("dataRowCount() = %d, want 2 (only the tokyo rows)", got)
	}
	for pos := range 2 {
		fields, err := m.preparedFields(m.dataRow(pos))
		if err != nil {
			t.Fatalf("preparedRow: %v", err)
		}
		if fields[1] != "tokyo" {
			t.Errorf("display row %d = %v, want a tokyo row", pos, fields)
		}
	}
	if m.filterQuery != "tokyo" {
		t.Errorf("filterQuery = %q, want %q", m.filterQuery, "tokyo")
	}
}

func TestFilter_EmptyQueryClearsFilter(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\ncarol,tokyo\n")

	filterFor(t, m, "tokyo")
	if got := m.dataRowCount(); got != 2 {
		t.Fatalf("dataRowCount() after filtering = %d, want 2", got)
	}

	// Clearing (empty query) resolves synchronously, unlike a real filter —
	// no async Cmd is dispatched, so this doesn't go through filterFor.
	m.handleKey(key("&"))
	m.input.SetValue("")
	_, cmd := m.handleFilterKey(keyEnter())
	if cmd != nil {
		t.Error("clearing the filter should not need an async Cmd")
	}

	if got := m.dataRowCount(); got != 3 {
		t.Errorf("dataRowCount() after clearing = %d, want 3 (all rows restored)", got)
	}
	if m.filterQuery != "" {
		t.Errorf("filterQuery = %q, want empty after clearing", m.filterQuery)
	}
}

func TestFilter_ReplacesRatherThanNarrowsPreviousFilter(t *testing.T) {
	// A second filter must re-scan the whole file, not just what the first
	// filter left visible — otherwise a row excluded by the first filter
	// could never be found by a differently-matching second one.
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\ncarol,kyoto\n")

	filterFor(t, m, "tokyo")
	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() after first filter = %d, want 1", got)
	}

	filterFor(t, m, "osaka")
	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() after second filter = %d, want 1", got)
	}
	fields, err := m.preparedFields(m.dataRow(0))
	if err != nil {
		t.Fatalf("preparedRow: %v", err)
	}
	if fields[1] != "osaka" {
		t.Errorf("visible row = %v, want the osaka row (the second filter should have re-scanned from scratch)", fields)
	}
}

func TestFilter_EmptyQueryClearAlsoDropsStaleSum(t *testing.T) {
	// The mirror of TestFilterResult_ClearsStaleSum for the synchronous
	// empty-query clear path: removing a filter changes the universe just
	// as much as applying one does, so a sum computed over the filtered
	// rows must not survive as though it described the whole file.
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")

	filterFor(t, m, "a")
	sumFor(t, m, 1)
	if m.sumCol != 1 {
		t.Fatalf("sumCol = %d, want 1", m.sumCol)
	}

	m.handleKey(key("&"))
	m.input.SetValue("")
	m.handleFilterKey(keyEnter())

	if m.sumCol != -1 {
		t.Errorf("sumCol = %d, want -1 after clearing the filter (sum was computed over the filtered universe)", m.sumCol)
	}
}

func TestFilter_ClearsActiveSort(t *testing.T) {
	m := newTestModel(t, "name,n\nb,2\na,3\nc,1\n")
	m.col = 1

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if m.sortCol != 1 {
		t.Fatalf("sortCol = %d, want 1 after sorting", m.sortCol)
	}

	filterFor(t, m, "2")

	if m.sortCol != -1 || m.order.sort != nil {
		t.Errorf("sortCol=%d order.sort=%v, want cleared after a new filter", m.sortCol, m.order.sort)
	}
}

func TestFilter_NotFoundLeavesZeroRows(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\n")

	filterFor(t, m, "nowhere")

	if got := m.dataRowCount(); got != 0 {
		t.Errorf("dataRowCount() = %d, want 0 (no rows match)", got)
	}
}

// filterForExtended mirrors filterFor but presses Tab first to switch the
// "&" prompt into extended mode (comparison operators / regex) before
// confirming query.
func filterForExtended(t *testing.T, m *Model, query string) {
	t.Helper()
	m.handleKey(key("&"))
	if m.mode != modeFilter {
		t.Fatalf("mode = %v, want modeFilter", m.mode)
	}
	m.handleFilterKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.filterPromptExtended {
		t.Fatal("Tab should have switched the prompt to extended mode")
	}
	m.input.SetValue(query)
	_, cmd := m.handleFilterKey(keyEnter())
	runCmd(t, m, cmd)
}

func TestFilter_ExtendedComparisonOperator(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\nbob,25\ncarol,40\n")

	filterForExtended(t, m, ">28")

	if got := m.dataRowCount(); got != 2 {
		t.Fatalf("dataRowCount() = %d, want 2 (age > 28)", got)
	}
	if !m.filterExtended {
		t.Error("filterExtended = false, want true after an extended filter")
	}
}

// TestFilter_ExtendedComparisonOperators exercises every operator
// splitFilterOperator recognizes, not just ">" and "=" (the only two
// TestFilter_ExtendedComparisonOperator and
// TestFilter_ExtendedOperatorIgnoresFieldPadding happened to cover).
func TestFilter_ExtendedComparisonOperators(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\nbob,25\ncarol,40\n")

	for _, tc := range []struct {
		op   string
		want int // matching row count
	}{
		{"<30", 1},  // bob (25)
		{">=30", 2}, // alice, carol
		{"<=30", 2}, // alice, bob
	} {
		t.Run(tc.op, func(t *testing.T) {
			m.order.filter = nil
			m.filterQuery, m.filterExtended = "", false
			filterForExtended(t, m, tc.op)
			if got := m.dataRowCount(); got != tc.want {
				t.Errorf("dataRowCount() after %q = %d, want %d", tc.op, got, tc.want)
			}
		})
	}
}

// TestFilter_ExtendedEqualsFallsBackToTextForNonNumeric covers "="'s
// case-insensitive exact-match fallback (matchFilterOperator) when
// neither side parses as a number — the other operators (>, <, etc.) have
// no such fallback and are simply false against text, but "=" still means
// something for a text column.
func TestFilter_ExtendedEqualsFallsBackToTextForNonNumeric(t *testing.T) {
	m := newTestModel(t, "name,age\nAlice,30\nbob,25\n")

	filterForExtended(t, m, "=alice") // case-insensitive vs. "Alice"

	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1 (case-insensitive exact match on \"Alice\")", got)
	}
}

// TestFilter_ExtendedRegexRespectsCaseInsensitiveFlag confirms the
// extended filter's regex path goes through compileSearchPattern (the
// same one "/" search uses), so -i applies to it too, not just to search.
func TestFilter_ExtendedRegexRespectsCaseInsensitiveFlag(t *testing.T) {
	f := openTestFile(t, "name,age\nALICE,30\nbob,25\n")
	m := New("test.csv", "test.csv", f, true, false, false, true) // caseInsensitive = true
	m.width, m.height = 80, 10

	filterForExtended(t, m, "^alice")

	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1 (-i should match \"ALICE\" case-insensitively)", got)
	}
}

// TestFilter_ExtendedOperatorIgnoresFieldPadding pins the KEN_ALL.CSV bug
// report: a fixed-width source pads a field with trailing spaces (e.g.
// KEN_ALL.CSV's old postal code column stores "060" as `"060  "`), and
// strconv.ParseFloat rejects any whitespace outright, so an untrimmed
// comparison silently matched nothing even though the column visibly
// reads "060".
func TestFilter_ExtendedOperatorIgnoresFieldPadding(t *testing.T) {
	m := newTestModel(t, "name,code\nalice,\"060  \"\nbob,\"064  \"\n")

	filterForExtended(t, m, "=060")

	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1 (only the padded \"060  \" row)", got)
	}
}

// TestFilter_ExtendedOperatorIgnoresThousandsComma mirrors
// TestToggleSum_ThousandsSeparatorCommaIgnored's bug report ("1,000"
// silently failing to parse as a number) for the "&" filter's comparison
// operators: both the field being tested and the operand typed after ">"
// need the same comma-tolerant parse (parseNumericField), or "=1000"
// would fail to match a field that reads "1,000".
func TestFilter_ExtendedOperatorIgnoresThousandsComma(t *testing.T) {
	m := newTestModel(t, "name,amount\nalice,\"1,000\"\nbob,500\n")

	filterForExtended(t, m, ">900")

	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1 (only the \"1,000\" row)", got)
	}
}

func TestFilter_ExtendedRegex(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\nbob,25\ncarol,40\n")

	filterForExtended(t, m, "^(a|c)")

	if got := m.dataRowCount(); got != 2 {
		t.Fatalf("dataRowCount() = %d, want 2 (names starting with a or c)", got)
	}
}

func TestFilter_ExtendedRegexInvalidPatternDoesNotDispatch(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\n")

	m.handleKey(key("&"))
	m.handleFilterKey(tea.KeyPressMsg{Code: tea.KeyTab})
	m.input.SetValue("(unclosed")
	_, cmd := m.handleFilterKey(keyEnter())

	if cmd != nil {
		t.Error("an invalid regex should not dispatch an async filter Cmd")
	}
	if !strings.Contains(m.statusMsg, "invalid pattern") {
		t.Errorf("statusMsg = %q, want an invalid-pattern notice", m.statusMsg)
	}
}

func TestFilter_PlainModeOperatorPrefixIsLiteral(t *testing.T) {
	// Without extended mode, a leading ">" is just a literal character to
	// match, not a comparison operator — extended mode is opt-in.
	m := newTestModel(t, "name,note\nalice,\">28\"\nbob,other\n")

	filterFor(t, m, ">28")

	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1 (only the row containing the literal \">28\")", got)
	}
}

func TestFilter_PromptResumesInLastConfirmedMode(t *testing.T) {
	m := newTestModel(t, "name,age\nalice,30\nbob,25\n")
	filterForExtended(t, m, ">28")

	m.handleKey(key("&"))
	if !m.filterPromptExtended {
		t.Error("re-opening the prompt should resume in the previously confirmed extended mode")
	}
	if m.input.Prompt != "&/" {
		t.Errorf("input.Prompt = %q, want %q", m.input.Prompt, "&/")
	}
}

// TestFilterPromptHint_FitsPaneWidth pins a real off-by-one: even with
// SetVirtualCursor(false), textinput.Model.View() renders one column wider
// than its Prompt+Value alone (a reserved cursor cell) — measured via tmux
// against a real terminal, where the hint's right-aligned padding
// undercounted the input's true width by one and the terminal silently
// dropped the last character of the hint rather than wrapping. This
// exercises the actual rendered View(), not the Prompt+Value estimate
// filterPromptHint itself uses internally, so it would have caught that
// gap.
func TestFilterPromptHint_FitsPaneWidth(t *testing.T) {
	for _, width := range []int{40, 60, 80, 100, 120} {
		for _, tc := range []struct {
			name     string
			value    string
			extended bool
		}{
			{"empty, plain", "", false},
			{"short query, plain", "tokyo", false},
			{"short query, extended", "tokyo", true},
		} {
			t.Run(fmt.Sprintf("w%d/%s", width, tc.name), func(t *testing.T) {
				input := newInput()
				input.Prompt = filterPrompt(tc.extended)
				input.SetValue(tc.value)

				// lipgloss.Width, not layout.Width: both input.View() and
				// filterPromptHint's return value carry real ANSI
				// escapes (textinput's own styling, and hintStyle's
				// Faint respectively), and layout.Width is built for raw
				// cell content — fed styled output, it counts
				// escape-code bytes as ordinary runes and wildly
				// over-measures.
				line := lipgloss.Width(input.View()) + lipgloss.Width(filterPromptHint(input, tc.extended, width))
				if line > width {
					t.Errorf("rendered width = %d, want <= pane width %d", line, width)
				}
			})
		}

		// When the query itself already fills the pane, there's no room
		// left for a hint at all — filterPromptHint must give up on it
		// entirely (return "") rather than emit anything that would push
		// the line past width. Whether input.View() alone still exceeds
		// width in this case is a property of textinput itself (an
		// unrelated pre-existing edge case, not something
		// filterPromptHint's own budget check controls), so this only
		// pins the hint's own behavior, not the input's.
		t.Run(fmt.Sprintf("w%d/query as wide as the pane", width), func(t *testing.T) {
			input := newInput()
			input.Prompt = filterPrompt(false)
			input.SetValue(strings.Repeat("x", width))

			if hint := filterPromptHint(input, false, width); hint != "" {
				t.Errorf("filterPromptHint = %q, want \"\" (no room left)", hint)
			}
		})
	}
}

// TestSearchPromptHint_FitsPaneWidth mirrors TestFilterPromptHint_FitsPaneWidth
// for searchPromptHint's own budget check.
func TestSearchPromptHint_FitsPaneWidth(t *testing.T) {
	for _, width := range []int{40, 60, 80, 100, 120} {
		for _, tc := range []struct {
			name  string
			value string
		}{
			{"empty", ""},
			{"short query", "tokyo"},
		} {
			t.Run(fmt.Sprintf("w%d/%s", width, tc.name), func(t *testing.T) {
				input := newInput()
				input.Prompt = "/"
				input.SetValue(tc.value)

				// lipgloss.Width, not layout.Width — see
				// TestFilterPromptHint_FitsPaneWidth's own comment for why.
				line := lipgloss.Width(input.View()) + lipgloss.Width(searchPromptHint(input, true, width))
				if line > width {
					t.Errorf("rendered width = %d, want <= pane width %d", line, width)
				}
			})
		}

		t.Run(fmt.Sprintf("w%d/query as wide as the pane", width), func(t *testing.T) {
			input := newInput()
			input.Prompt = "/"
			input.SetValue(strings.Repeat("x", width))

			if hint := searchPromptHint(input, true, width); hint != "" {
				t.Errorf("searchPromptHint = %q, want \"\" (no room left)", hint)
			}
		})
	}
}

// TestView_SearchPromptShowsHint confirms searchPromptHint is actually
// wired into View's promptOpen branch, not just correct in isolation.
func TestView_SearchPromptShowsHint(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 80
	m.mode = modeSearch
	m.input = newInput()
	m.input.Prompt = "/"
	m.searchEntryForward = true

	if view := m.View().Content; !strings.Contains(view, hintStyle.Render("& to filter")) {
		t.Errorf("View() = %q, want the faint %q hint", view, "& to filter")
	}
}

// TestView_SearchBackwardPromptShowsHelpHint covers the "?" prompt's own
// hint, pointing at "H" for help instead of "&" for filter — see
// searchPromptHint's doc on why "?" needs a different nudge than "/".
func TestView_SearchBackwardPromptShowsHelpHint(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 80
	m.mode = modeSearch
	m.input = newInput()
	m.input.Prompt = "?"
	m.searchEntryForward = false

	if view := m.View().Content; !strings.Contains(view, hintStyle.Render("H for help")) {
		t.Errorf("View() = %q, want the faint %q hint", view, "H for help")
	}
}

func TestHandleKey_RepeatFilterWhileInFlightIsIgnored(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\n")

	m.handleKey(key("&"))
	m.input.SetValue("osaka")
	_, cmd1 := m.handleFilterKey(keyEnter())
	if cmd1 == nil {
		t.Fatal("expected a filter Cmd")
	}
	if !m.filtering {
		t.Fatal("filtering flag should be set immediately after dispatching the filter")
	}

	_, cmd2 := m.handleKey(key("&"))
	if cmd2 != nil {
		t.Error("starting a new filter while one is still in flight should not dispatch another Cmd")
	}

	runCmd(t, m, cmd1)
	if m.filtering {
		t.Error("filtering flag should clear once the result arrives")
	}
}

func sumFor(t *testing.T, m *Model, col int) {
	t.Helper()
	m.col = col
	_, cmd := m.handleKey(key("S"))
	if cmd == nil {
		t.Fatal("expected a Cmd from S")
	}
	runCmd(t, m, cmd)
}

func TestToggleSum_ComputesOverFullFile(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")

	sumFor(t, m, 1)

	if m.sumResult.colType != sumColNumber {
		t.Fatalf("colType = %v, want sumColNumber", m.sumResult.colType)
	}
	if m.sumResult.sum != 6 {
		t.Errorf("sum = %v, want 6", m.sumResult.sum)
	}
	if m.sumResult.nonNull != 3 {
		t.Errorf("nonNull = %d, want 3", m.sumResult.nonNull)
	}
	if m.sumResult.unique != 3 {
		t.Errorf("unique = %d, want 3", m.sumResult.unique)
	}
	if m.sumResult.min != 1 || m.sumResult.max != 3 {
		t.Errorf("min=%v max=%v, want min=1 max=3", m.sumResult.min, m.sumResult.max)
	}
	if m.sumResult.avg != 2 {
		t.Errorf("avg = %v, want 2", m.sumResult.avg)
	}
	if m.sumCol != 1 {
		t.Errorf("sumCol = %d, want 1", m.sumCol)
	}
}

// TestToggleSum_RepeatOnSameColumnClears covers S's toggle semantics: a
// second S on the same column clears the result rather than recomputing
// or escalating to any other view — the full detail is one "H" press away
// instead (see renderHelpSumDetail), so a repeated S is free to mean
// plain "hide it" again.
func TestToggleSum_RepeatOnSameColumnClears(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\n")
	sumFor(t, m, 1)
	if m.sumCol != 1 {
		t.Fatalf("sumCol = %d, want 1 after first S", m.sumCol)
	}

	_, cmd := m.handleKey(key("S"))
	if cmd != nil {
		t.Error("clearing an already-shown sum should not need an async Cmd")
	}
	if m.sumCol != -1 {
		t.Errorf("sumCol = %d, want -1 after pressing S again on the same column", m.sumCol)
	}
}

func TestToggleSum_ClearsOnColumnMove(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\n")
	sumFor(t, m, 1)
	if m.sumCol != 1 {
		t.Fatalf("sumCol = %d, want 1", m.sumCol)
	}

	m.handleKey(key("h")) // move left, off column 1
	if m.sumCol != -1 {
		t.Errorf("sumCol = %d, want -1 after moving to a different column", m.sumCol)
	}
}

func TestToggleSum_NonNumericColumn(t *testing.T) {
	m := newTestModel(t, "name,n\nalice,1\nbob,2\n")

	sumFor(t, m, 0) // "name" column: alice, bob -- not numeric

	if m.sumCol != 0 {
		t.Errorf("sumCol = %d, want 0 — a text column still gets a profile, just no arithmetic", m.sumCol)
	}
	if m.sumResult.colType != sumColText {
		t.Errorf("colType = %v, want sumColText", m.sumResult.colType)
	}
	if m.sumResult.nonNull != 2 || m.sumResult.unique != 2 {
		t.Errorf("nonNull=%d unique=%d, want 2/2", m.sumResult.nonNull, m.sumResult.unique)
	}
	if m.sumResult.topCount > 1 {
		t.Errorf("topCount = %d, want <= 1 (alice and bob each appear once, nothing repeats)", m.sumResult.topCount)
	}
}

// TestToggleSum_NonNumericColumnTopValue covers the "interesting aggregate
// instead of raw samples" replacement for a text column's profile: a real
// report found the old "e.g. a, b, c" sample list (any old few values, in
// row order) uninteresting for a column of addresses or emoji — the most
// frequent value and its count is real information a sample list wasn't.
func TestToggleSum_NonNumericColumnTopValue(t *testing.T) {
	m := newTestModel(t, "city\nTokyo\nOsaka\nTokyo\n")

	sumFor(t, m, 0)

	if m.sumResult.topValue != "Tokyo" || m.sumResult.topCount != 2 {
		t.Errorf("topValue=%q topCount=%d, want Tokyo/2", m.sumResult.topValue, m.sumResult.topCount)
	}
	if m.sumResult.unique != 2 || m.sumResult.nonNull != 3 {
		t.Errorf("unique=%d nonNull=%d, want 2/3", m.sumResult.unique, m.sumResult.nonNull)
	}
}

// TestToggleSum_NonNumericColumnTopValueTieBreaksLexically pins the
// deterministic tie-break computeSum needs when merging per-worker
// frequency maps: Go's own map iteration order is randomized, so picking
// "whichever value the merge happens to visit first" would make the
// result flaky across runs for the exact same data.
func TestToggleSum_NonNumericColumnTopValueTieBreaksLexically(t *testing.T) {
	m := newTestModel(t, "v\nbanana\napple\ncherry\n")

	sumFor(t, m, 0)

	if m.sumResult.topValue != "apple" {
		t.Errorf("topValue = %q, want \"apple\" (lexically smallest among the 3-way tie)", m.sumResult.topValue)
	}
}

func TestToggleSum_MixedColumn(t *testing.T) {
	m := newTestModel(t, "v\n1\nx\n2\n")

	sumFor(t, m, 0)

	if m.sumResult.colType != sumColMixed {
		t.Errorf("colType = %v, want sumColMixed", m.sumResult.colType)
	}
	if m.sumResult.nonNull != 3 || m.sumResult.unique != 3 {
		t.Errorf("nonNull=%d unique=%d, want 3/3", m.sumResult.nonNull, m.sumResult.unique)
	}
	// A mixed column still totals whatever numbers it has (Excel SUM()
	// style — see sum-comma.csv's bug report), rather than refusing to
	// sum just because "x" is also present.
	if m.sumResult.sum != 3 || m.sumResult.avg != 1.5 {
		t.Errorf("sum=%v avg=%v, want sum=3 avg=1.5 (over 1 and 2, ignoring \"x\")", m.sumResult.sum, m.sumResult.avg)
	}
	if m.sumResult.topCount != 0 {
		t.Errorf("topCount = %d, want 0 (topValue/topCount is only computed for sumColText, not mixed columns)", m.sumResult.topCount)
	}
}

// TestToggleSum_MixedColumnShowsArithmeticInFooter pins sum-comma.csv's bug
// report end to end: pressing S on a column with both text and
// comma-formatted numbers ("Hello"/"World" alongside "1,000"/666) must
// show sum:1666 in the footer, not fall back to example values the way a
// purely non-numeric column does.
func TestToggleSum_MixedColumnShowsArithmeticInFooter(t *testing.T) {
	m := newTestModel(t, "col\nHello\nWorld\n\"1,000\"\n666\n")

	sumFor(t, m, 0)

	if m.sumResult.colType != sumColMixed {
		t.Fatalf("colType = %v, want sumColMixed", m.sumResult.colType)
	}
	footer := footerOf(t, m)
	if !strings.Contains(footer, "sum:1666") {
		t.Errorf("footer = %q, want it to contain %q", footer, "sum:1666")
	}
}

// TestToggleSum_ThousandsSeparatorCommaIgnored pins sum-comma.csv's bug
// report: a quoted field like "1,000" is a common spreadsheet/accounting
// export of a thousands-grouped number, but strconv.ParseFloat rejects the
// comma outright rather than ignoring it, so summing "1,000" and "666"
// silently dropped the former instead of totaling 1666.
func TestToggleSum_ThousandsSeparatorCommaIgnored(t *testing.T) {
	m := newTestModel(t, "col\n\"1,000\"\n666\n")

	sumFor(t, m, 0)

	if m.sumResult.colType != sumColNumber {
		t.Fatalf("colType = %v, want sumColNumber", m.sumResult.colType)
	}
	if m.sumResult.sum != 1666 {
		t.Errorf("sum = %v, want 1666", m.sumResult.sum)
	}
}

func TestToggleSum_RespectsActiveFilter(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")

	filterFor(t, m, "a")
	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() after filter = %d, want 1", got)
	}

	sumFor(t, m, 1)

	if m.sumResult.sum != 1 || m.sumResult.nonNull != 1 {
		t.Errorf("sum=%v nonNull=%d, want sum=1 nonNull=1 (only the filtered-in row)", m.sumResult.sum, m.sumResult.nonNull)
	}
}

func TestToggleSum_IgnoresSortOrder(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")

	m.col = 1
	_, sortCmd := m.handleKey(key("s"))
	runCmd(t, m, sortCmd)
	if m.sortCol != 1 {
		t.Fatalf("sortCol = %d, want 1 after sorting", m.sortCol)
	}

	sumFor(t, m, 1)

	if m.sumResult.sum != 6 || m.sumResult.nonNull != 3 {
		t.Errorf("sum=%v nonNull=%d, want sum=6 nonNull=3 regardless of sort order", m.sumResult.sum, m.sumResult.nonNull)
	}
}

func TestFilterResult_ClearsStaleSum(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")

	sumFor(t, m, 1)
	if m.sumCol != 1 {
		t.Fatalf("sumCol = %d, want 1", m.sumCol)
	}

	filterFor(t, m, "a")

	if m.sumCol != -1 {
		t.Errorf("sumCol = %d, want -1 after a new filter (stale sum computed over the old universe)", m.sumCol)
	}
}

// TestRenderHelp_IncludesSumDetailWhenActive checks every field of a
// numeric column's profile appears on its own line in the "H" help screen,
// unrounded (unlike the footer's sumFooterNumber), with no sample-value
// line — the detail a second S used to escalate to a dedicated full-screen
// mode for (renderExpandedSum), now folded into renderHelpSumDetail
// instead (see its doc for why).
func TestRenderHelp_IncludesSumDetailWhenActive(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\nc,3\n")
	sumFor(t, m, 1)

	lines := m.renderHelpSumDetail()
	view := strings.Join(lines, "\n")
	if !strings.Contains(view, helpSectionStyle.Render("Sum")) {
		t.Errorf("renderHelpSumDetail() = %q, want a \"Sum\" section heading", view)
	}
	for _, want := range []string{"column: n", "sum    6", "avg    2", "min    1", "max    3", "n      3", "unique 3"} {
		if !strings.Contains(view, want) {
			t.Errorf("renderHelpSumDetail() = %q, want it to contain %q", view, want)
		}
	}
	if strings.Contains(view, "e.g.") {
		t.Errorf("renderHelpSumDetail() = %q, a numeric column shouldn't show sample values", view)
	}

	// Also reachable through the actual "H" screen, not just the helper in
	// isolation.
	if help := m.renderHelp(); !strings.Contains(help, helpSectionStyle.Render("Sum")) {
		t.Errorf("renderHelp() = %q, want the \"Sum\" section from renderHelpSumDetail", help)
	}
}

// TestRenderHelp_OmitsSumDetailWhenNoSum covers renderHelpSumDetail's
// m.sumCol < 0 guard, mirroring helpSheetList's own "nothing to add"
// convention for a plain CSV/single-sheet workbook.
func TestRenderHelp_OmitsSumDetailWhenNoSum(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\n")
	m.sumCol = -1

	if lines := m.renderHelpSumDetail(); lines != nil {
		t.Errorf("renderHelpSumDetail() = %v, want nil when no sum is active", lines)
	}
	if help := m.renderHelp(); strings.Contains(help, helpSectionStyle.Render("Sum")) {
		t.Errorf("renderHelp() = %q, want no \"Sum\" section when no sum is active", help)
	}
}

// TestRenderHelp_FooterLegendMatchesUnsavedMarker covers the help screen's
// "footer:" legend, which kept describing the unsaved-edits marker as
// "<file>*" after the footer itself switched to vim's " [+]".
func TestRenderHelp_FooterLegendMatchesUnsavedMarker(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.height = 100 // the whole help on one screen
	m.overlay.Set(0, 0, "edited")
	m.dirty = true

	if footer := stripANSI(m.renderFooter(80)); !strings.Contains(footer, "[+]") {
		t.Fatalf("footer = %q, want the [+] unsaved marker this test assumes", footer)
	}
	var legend string
	for line := range strings.SplitSeq(stripANSI(m.renderHelp()), "\n") {
		if strings.HasPrefix(line, "footer:") {
			legend = line
		}
	}
	if !strings.Contains(legend, "[+]") || strings.Contains(legend, "<file>*") {
		t.Errorf("help footer legend = %q, want it to describe the [+] marker the footer actually shows", legend)
	}
}

// TestRenderHelp_FooterLegendFitsWidth covers the "footer:" legend
// outgrowing one line once it described the cell reference and the
// Top/Bot/All/NN% suffix: bubbletea clips lines past the terminal width,
// so an 80-column terminal lost the end of the explanation.
func TestRenderHelp_FooterLegendFitsWidth(t *testing.T) {
	for _, width := range []int{80, 30} {
		m := newTestModel(t, "a,b\n1,2\n")
		m.width = width
		m.height = 100 // the whole help on one screen
		help := strings.Split(stripANSI(m.renderHelp()), "\n")
		start := slices.IndexFunc(help, func(l string) bool { return strings.HasPrefix(l, "footer:") })
		if start < 0 {
			t.Fatalf("width=%d: no footer legend in help", width)
		}
		var legend strings.Builder
		for _, l := range help[start:] {
			if l == "" {
				break
			}
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width=%d: legend line %q is %d cells wide", width, l, w)
			}
			legend.WriteString(l)
		}
		for _, want := range []string{"[+]", "Top/Bot/All/NN%", "indexing"} {
			if !strings.Contains(legend.String(), want) {
				t.Errorf("width=%d: legend %q lost %q", width, legend.String(), want)
			}
		}
	}
}

// TestRenderHelp_LargeSumUsesPlainDecimal covers the sum detail's own
// formatting (independent from the footer's rounded sumFooterNumber — see
// its doc): full precision must still mean plain decimal digits, not the
// 'g' verb's exponential notation, for the same reason sumFooterNumber's
// doc explains.
func TestRenderHelp_LargeSumUsesPlainDecimal(t *testing.T) {
	m := newTestModel(t, "name,n\na,1000000\nb,2000000\nc,3000000\n")
	sumFor(t, m, 1)

	view := strings.Join(m.renderHelpSumDetail(), "\n")
	for _, want := range []string{"sum    6000000", "avg    2000000", "min    1000000", "max    3000000"} {
		if !strings.Contains(view, want) {
			t.Errorf("renderHelpSumDetail() = %q, want %q in plain decimal", view, want)
		}
	}
}

// TestRenderHelp_SumDetailTextColumn checks a text column's most frequent
// value is shown in full — unlike the footer's sumFooterLine, which caps
// it to footerSampleWidth (see TestFooter_SumTopValueTruncatedInFooter) —
// and that no arithmetic fields appear.
func TestRenderHelp_SumDetailTextColumn(t *testing.T) {
	longValue := strings.Repeat("x", footerSampleWidth+10)
	m := newTestModel(t, "name,n\n"+longValue+",1\n"+longValue+",2\nbob,3\n")
	sumFor(t, m, 0)

	view := strings.Join(m.renderHelpSumDetail(), "\n")
	if !strings.Contains(view, longValue) {
		t.Errorf("renderHelpSumDetail() = %q, want the full untruncated top value %q", view, longValue)
	}
	for _, unwanted := range []string{"sum", "avg", "min", "max"} {
		if strings.Contains(view, unwanted) {
			t.Errorf("renderHelpSumDetail() = %q, a text column shouldn't show %q", view, unwanted)
		}
	}
}

// TestRenderHelp_SumDetailOmitsTopWhenAllUnique covers topCount <= 1: when
// every value in a text column is distinct, "most frequent" wouldn't mean
// anything beyond "whichever one was seen", so renderHelpSumDetail omits
// the "top" line entirely (n/unique still show, same as any other column).
func TestRenderHelp_SumDetailOmitsTopWhenAllUnique(t *testing.T) {
	m := newTestModel(t, "name,n\nalice,1\nbob,2\n")
	sumFor(t, m, 0)

	view := strings.Join(m.renderHelpSumDetail(), "\n")
	if strings.Contains(view, "top") {
		t.Errorf("renderHelpSumDetail() = %q, want no \"top\" line when nothing repeats", view)
	}
	if !strings.Contains(view, "unique 2") {
		t.Errorf("renderHelpSumDetail() = %q, want the unique count still shown", view)
	}
}

// TestFooter_SumTopValueTruncatedInFooter covers sumFooterLine's own bound
// on the most frequent value (footerSampleWidth, via footerText) — unlike
// renderHelpSumDetail's full, untruncated version (see
// TestRenderHelp_SumDetailTextColumn).
func TestFooter_SumTopValueTruncatedInFooter(t *testing.T) {
	longValue := strings.Repeat("x", footerSampleWidth+10)
	m := newTestModel(t, "name,n\n"+longValue+",1\n"+longValue+",2\nbob,3\n")
	m.width = 200
	sumFor(t, m, 0)

	footer := footerOf(t, m)
	if strings.Contains(footer, longValue) {
		t.Errorf("footer = %q, want the top value capped to footerSampleWidth, not shown in full", footer)
	}
	if !strings.Contains(footer, "top:"+strings.Repeat("x", footerSampleWidth-1)+"…") {
		t.Errorf("footer = %q, want the top value truncated to %d chars with a trailing ellipsis", footer, footerSampleWidth)
	}
}

// newGrowingTestModel opens content via csvindex.OpenGrowing instead of
// Open, so the returned Model's file starts out NOT indexed and stays
// that way until the caller invokes finishIndexing — needed to exercise
// the "still indexing" guards (startSearchEntry, the tickMsg handler),
// which newTestModel's file is always already past.
func newGrowingTestModel(t *testing.T, content string) (m *Model, finishIndexing func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "growing.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	writerDone := make(chan struct{})
	f, err := csvindex.OpenGrowing(path, writerDone, csvindex.Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	m = New(path, path, f, true, false, false, false)
	m.width, m.height = 80, 10
	return m, func() {
		close(writerDone)
		deadline := time.Now().Add(2 * time.Second)
		for !f.Indexed() {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for index to finish")
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// newIndexingTestModel is newGrowingTestModel for a test that saves over
// the file: once indexed, the model holds it as Open does. A growing file,
// in the program only ever the temporary copy of piped input, stays open,
// and Windows doesn't replace an open file.
func newIndexingTestModel(t *testing.T, content string) (m *Model, finishIndexing func()) {
	t.Helper()
	m, finish := newGrowingTestModel(t, content)
	return m, func() {
		t.Helper()
		finish()
		f, err := csvindex.Open(m.savePath, csvindex.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		for deadline := time.Now().Add(2 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("never finished indexing")
			}
		}
		_ = m.file.Close()
		m.file = f
	}
}

// TestStartSaveOrPrompt_StdinRefusesWhileIndexing covers piped stdin (no
// default save path): "w" used to open the path prompt without the
// indexing check a file-backed save gets, so Enter wrote only the rows
// indexed so far and reported success — and with "q" then "w" the app
// quit on that, deleting the buffered stdin copy that held the rest.
func TestStartSaveOrPrompt_StdinRefusesWhileIndexing(t *testing.T) {
	for _, viaQuit := range []bool{false, true} {
		m, finish := newGrowingTestModel(t, "a\n1\n2\n")
		m.savePath = ""
		m.dirty = true
		if viaQuit {
			m.mode = modeConfirmQuit
			m.handleConfirmQuitKey(key("w"))
		} else {
			m.handleKey(key("w"))
		}
		if m.mode == modeSavePrompt {
			t.Errorf("viaQuit=%v: save prompt opened while still indexing", viaQuit)
		}
		if m.quitAfterSave {
			t.Errorf("viaQuit=%v: quitAfterSave set although no save can start", viaQuit)
		}
		if !strings.Contains(m.statusMsg, "still indexing") {
			t.Errorf("viaQuit=%v: statusMsg = %q, want the still-indexing refusal", viaQuit, m.statusMsg)
		}
		finish()
	}
}

// TestHandleKey_AmpersandWhileIndexingRefuses guards the simpler (no
// queuing, unlike '/') "still indexing" behavior for '&': filtering scans
// the whole file, so it can't start until indexing is complete either, but
// unlike search there's no searchPending-style auto-open once ready — the
// user just needs to press '&' again.
func TestHandleKey_AmpersandWhileIndexingRefuses(t *testing.T) {
	m, _ := newGrowingTestModel(t, "a,b\n1,2\n")

	_, cmd := m.handleKey(key("&"))
	if cmd != nil {
		t.Error("expected no Cmd while indexing isn't done")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (filter prompt shouldn't open yet)", m.mode)
	}
	if !strings.Contains(m.statusMsg, "indexing") {
		t.Errorf("statusMsg = %q, want it to mention indexing", m.statusMsg)
	}
}

// TestHandleKey_SlashWhileIndexingQueuesSearchUntilReady guards against
// the "still indexing; can't search yet" message being a dead end: a real
// multi-gigabyte file can take several seconds to index, and making the
// user notice that and press '/' again themselves is needless friction
// when the model already learns exactly when indexing finishes (the
// tickMsg poll).
func TestHandleKey_SlashWhileIndexingQueuesSearchUntilReady(t *testing.T) {
	m, finishIndexing := newGrowingTestModel(t, "a,b\n1,2\n")

	_, cmd := m.handleKey(key("/"))
	if cmd != nil {
		t.Error("expected no Cmd while indexing isn't done")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (search prompt shouldn't open yet)", m.mode)
	}
	if !m.searchPending {
		t.Error("expected searchPending to be set so the prompt opens once ready")
	}
	if !strings.Contains(m.statusMsg, "indexing") {
		t.Errorf("statusMsg = %q, want it to mention indexing", m.statusMsg)
	}

	finishIndexing()

	// Not asserting the Cmd here is non-nil: with the virtual cursor
	// turned off (see newInput), textinput.Focus() has no blink loop left
	// to start and legitimately returns nil on success now — mode is the
	// reliable signal.
	m.Update(tickMsg(time.Now()))
	if m.mode != modeSearch {
		t.Errorf("mode = %v, want modeSearch (auto-opened once indexing finished)", m.mode)
	}
	if m.searchPending {
		t.Error("searchPending should be cleared once the prompt opens")
	}
}

// TestHandleKey_SlashWhileIndexingDoesNotHijackOtherModeOnceReady ensures
// the auto-opened prompt can never steal focus from whatever the user
// moved on to doing while indexing was still catching up.
func TestHandleKey_SlashWhileIndexingDoesNotHijackOtherModeOnceReady(t *testing.T) {
	m, finishIndexing := newGrowingTestModel(t, "a,b\n1,2\n")

	m.handleKey(key("/"))
	if !m.searchPending {
		t.Fatal("expected searchPending to be set")
	}
	m.mode = modeHelp // the user moved on to something else in the meantime

	finishIndexing()

	_, cmd := m.Update(tickMsg(time.Now()))
	if cmd != nil {
		t.Error("expected no Cmd; a pending search must not hijack a different active mode")
	}
	if m.mode != modeHelp {
		t.Errorf("mode = %v, want modeHelp unchanged", m.mode)
	}
	if m.searchPending {
		t.Error("searchPending should be cleared even though the prompt didn't open")
	}
}

// tea.ExecProcess's returned Cmd, when called directly (bypassing a real
// running tea.Program), only produces an internal execMsg — it never
// actually runs the editor or invokes its callback (that happens inside
// the Program's event loop, which these unit tests don't spin up). So the
// $EDITOR round trip itself is only verified manually (see the plan's
// verification section); what's covered here is everything on either side
// of that boundary: the pure helpers, and Update's handling of the
// editorFinishedMsg an editor session eventually produces.

func TestEditorCommand_SplitsArgs(t *testing.T) {
	name, args := editorCommand("code --wait")
	if name != "code" || len(args) != 1 || args[0] != "--wait" {
		t.Errorf("editorCommand(%q) = %q, %v; want \"code\", [\"--wait\"]", "code --wait", name, args)
	}
}

// TestTrimEditorOutput covers turning what an editor saved back into a
// cell value. writeEditTempFile ends the file with a line break, so an
// editor adds none; the one at the end of the file is not part of the
// value, nor is a BOM or CRLF a Windows editor adds.
func TestTrimEditorOutput(t *testing.T) {
	for _, c := range []struct{ saved, original, want string }{
		{"hello\n", "hello", "hello"}, // untouched
		{"hello", "hello", "hello"},   // the final line break deleted
		{"a\nb\n", "a\nb", "a\nb"},
		{"edited\n", "old", "edited"},
		{"\n", "", ""},
		{"", "", ""},
		// A line break the user adds at the end is kept: the file already
		// ended in one, so an editor saving it adds none. When the file
		// held the value as it was, an editor's line break and one the
		// user typed were the same bytes, and the user's was stripped.
		{"a\n\n", "a", "a\n"},
		{"new\n\n", "old\n", "new\n"},
		{"new\n", "old\n", "new"},
		{"x\n\n\n", "x\n\n", "x\n\n"},
		// A Windows editor's BOM and CRLF line breaks.
		{"edited\r\n", "old", "edited"},
		{"\ufeffedited\n", "old", "edited"},
		{"\ufeffkept\n", "\ufeffkept", "\ufeffkept"},
		{"a\r\n\r\n", "a\n", "a\n"},
		{"a\r\nb\r\n", "a\nb", "a\nb"},
		// An edit saved by a Windows editor: every line break is CRLF,
		// and none of the CRs were typed. Only the last CR was stripped,
		// so the value kept a CR inside each line break.
		{"x\r\ny\r\n", "a\nb", "x\ny"},
		{"x\r\ny\r\n\r\n", "a", "x\ny\n"},
		// Not every line break is CRLF: the CR was typed (or pasted).
		{"x\r\ny\n", "a\nb", "x\r\ny"},
		// A CR that is the value's own stays.
		{"a\r\n", "a\r", "a\r"},
		{"a\r\nb\n", "a\r\nb", "a\r\nb"},
		{"a\r\nb\r\n", "a\r\nb", "a\r\nb"},
		{"a\rb\r\n", "a\rb", "a\rb"},
	} {
		if got := trimEditorOutput([]byte(c.saved), c.original); got != c.want {
			t.Errorf("trimEditorOutput(%q, %q) = %q, want %q", c.saved, c.original, got, c.want)
		}
	}
}

// TestWriteEditTempFile_MultilineValueRoundTrips exercises the case
// bubbles/textinput (the old in-place editor) couldn't handle at all: a
// cell whose content spans multiple lines, e.g. a quoted CSV field with
// an embedded newline. writeEditTempFile is what $EDITOR actually opens,
// so it must hand back every line untouched, ending in one line break
// (see trimEditorOutput).
func TestWriteEditTempFile_MultilineValueRoundTrips(t *testing.T) {
	value := "line one\nline two\nline three"
	path, err := writeEditTempFile(value)
	if err != nil {
		t.Fatalf("writeEditTempFile: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != value+"\n" {
		t.Errorf("temp file content = %q, want %q", string(got), value+"\n")
	}
}

func TestWriteEditTempFile_EmptyValueIsOneEmptyLine(t *testing.T) {
	path, err := writeEditTempFile("")
	if err != nil {
		t.Fatalf("writeEditTempFile: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "\n" {
		t.Errorf("temp file content = %q, want one empty line", string(got))
	}
}

// TestReadEditTempFile_MultilineContentSurvivesTheTrailingNewlineTrim
// covers reading back a multi-line value: only the line break
// writeEditTempFile ended the file with is stripped — every newline
// that's part of the value must survive.
func TestReadEditTempFile_MultilineContentSurvivesTheTrailingNewlineTrim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edited.txt")
	if err := os.WriteFile(path, []byte("line one\nline two\nline three\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := readEditTempFile(path, "line one\nline two\nline three")
	if err != nil {
		t.Fatalf("readEditTempFile: %v", err)
	}
	if want := "line one\nline two\nline three"; got != want {
		t.Errorf("readEditTempFile = %q, want %q", got, want)
	}
}

func TestReadEditTempFile_MissingFileReturnsError(t *testing.T) {
	_, err := readEditTempFile(filepath.Join(t.TempDir(), "does-not-exist.txt"), "")
	if err == nil {
		t.Error("expected an error reading a nonexistent temp file")
	}
}

func TestCellValue_PrefersOverlayOverFile(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	if got, ok := m.cellValue(0, 1); !ok || got != "2" {
		t.Errorf("cellValue(0,1) = %q, %v, want %q, true (from file)", got, ok, "2")
	}
	m.overlay.Set(0, 1, "edited")
	if got, ok := m.cellValue(0, 1); !ok || got != "edited" {
		t.Errorf("cellValue(0,1) = %q, %v, want %q, true (from overlay)", got, ok, "edited")
	}
	if got, ok := m.cellValue(0, 99); !ok || got != "" {
		t.Errorf("cellValue(0,99) = %q, %v, want an empty value for a field the row doesn't have", got, ok)
	}
	if _, ok := m.cellValue(99, 0); ok {
		t.Error("cellValue(99,0) reported ok for a row that doesn't exist")
	}
}

// TestView_SearchModeSetsRealCursorPosition guards the actual fix for the
// WSL/Windows Terminal symptom of the "/" search prompt appearing to jump
// after typed kana/kanji text: v1 always parked the real terminal cursor
// at column 0 regardless of content (see View's doc), which is where an
// IME's composition overlay anchors, landing it in the wrong place. v2
// lets View() report the real cursor position explicitly, and newInput
// turns off textinput's own inline "virtual" cursor so that's the only
// cursor in play. This checks the reported position actually lands after
// the prompt and typed text, on the input line's real row.
func TestView_SearchModeSetsRealCursorPosition(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.mode = modeSearch
	m.input = newInput()
	m.input.Prompt = "/"
	m.input.Focus() // Cursor() reports nil for an unfocused input, same as a real "/" session
	m.input.SetValue("小菅ヶ谷")
	m.input.CursorEnd()

	view := m.View()
	if view.Cursor == nil {
		t.Fatal("expected View() to set a real cursor while in modeSearch")
	}
	wantX := lipgloss.Width(m.input.Prompt) + lipgloss.Width(m.input.Value())
	if view.Cursor.X != wantX {
		t.Errorf("Cursor.X = %d, want %d (prompt + typed text width)", view.Cursor.X, wantX)
	}
	wantY := 1 + m.visibleDataRows() // header line, then all data/padding lines
	if view.Cursor.Y != wantY {
		t.Errorf("Cursor.Y = %d, want %d (the input line's actual row)", view.Cursor.Y, wantY)
	}
}

// TestView_SearchCursorLandsOnPromptLineWithBorder covers -border's three
// box-drawing lines (top, header divider, bottom), which View's cursor row
// once left out: the real cursor — and with it the IME composition window —
// sat three lines above the prompt, on a data row. The expected row is read
// off the rendered content rather than recomputed, so it can't share a
// miscount with View.
func TestView_SearchCursorLandsOnPromptLineWithBorder(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.border = true
	m.mode = modeSearch
	m.input = newInput()
	m.input.Prompt = "/"
	m.input.Focus()
	m.input.SetValue("needle")
	m.input.CursorEnd()

	view := m.View()
	if view.Cursor == nil {
		t.Fatal("expected View() to set a real cursor while in modeSearch")
	}
	wantY := -1
	for i, line := range strings.Split(view.Content, "\n") {
		if strings.Contains(stripANSI(line), "/needle") {
			wantY = i
		}
	}
	if wantY < 0 {
		t.Fatalf("prompt line not found in view:\n%s", view.Content)
	}
	if view.Cursor.Y != wantY {
		t.Errorf("Cursor.Y = %d, want %d (the line the prompt is drawn on)", view.Cursor.Y, wantY)
	}
}

// TestView_NormalModeHasNoCursor ensures the real-cursor wiring is scoped
// to the input modes: the grid's own cell selection is already shown via
// reverse video, so a real terminal cursor has nothing to point at there.
func TestView_NormalModeHasNoCursor(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	view := m.View()
	if view.Cursor != nil {
		t.Errorf("Cursor = %+v, want nil outside modeSearch/modeSavePrompt", view.Cursor)
	}
}

func TestHandleKey_VStartsExternalEdit(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 1 // data row 0, column "b" (value "2")

	_, cmd := m.handleKey(key("v"))
	if cmd == nil {
		t.Fatal("expected a Cmd from starting the $EDITOR edit")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
}

// TestHandleKey_WPromptsForPathWithoutDefault is the piped-stdin case:
// there's no file to autosave to, so "w" can't save straight away and
// must open the save-path prompt instead.
func TestHandleKey_WPromptsForPathWithoutDefault(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.savePath = ""

	// Not asserting the Cmd here is non-nil: with the virtual cursor
	// turned off (see newInput), textinput.Focus() has no blink loop left
	// to start and legitimately returns nil on success now — mode is the
	// reliable signal.
	m.handleKey(key("w"))
	if m.mode != modeSavePrompt {
		t.Errorf("mode = %v, want modeSavePrompt", m.mode)
	}
}

// TestHandleKey_WSavesDirectlyWithDefaultPath covers a normal file: "w"
// must save straight to savePath without any prompt. Needs a real file (not
// newTestModel's placeholder "test.csv" savePath, which doesn't point at
// the open csvindex.File) so the save can actually be verified.
func TestHandleKey_WSavesDirectlyWithDefaultPath(t *testing.T) {
	path, m := newTestModelAt(t, "wsave.csv", "a,b\n1,2\n")
	m.overlay.Set(0, 1, "99")

	_, cmd := m.handleKey(key("w"))
	if cmd == nil {
		t.Fatal("expected a save Cmd from 'w'")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal (no prompt needed)", m.mode)
	}
	runCmd(t, m, cmd)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "a,b\n1,99\n"; string(got) != want {
		t.Errorf("file after 'w' = %q, want %q", string(got), want)
	}
}

func TestHandleSavePromptKey_EmptyPathShowsError(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.mode = modeSavePrompt
	m.input = textinput.New()

	_, cmd := m.handleSavePromptKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		t.Error("expected no Cmd when the path is empty")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
	if !strings.Contains(m.statusMsg, "no file path") {
		t.Errorf("statusMsg = %q, want a message about the missing path", m.statusMsg)
	}
}

func TestHandleSavePromptKey_EscCancels(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.mode = modeSavePrompt
	m.quitAfterSave = true // simulates cancelling a "w" started from the quit prompt

	_, cmd := m.handleSavePromptKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Error("expected no Cmd from esc")
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
	if m.quitAfterSave {
		t.Error("cancelling the prompt must also cancel any pending quit-after-save")
	}
}

func TestHandleExpandedCellKey_VStartsEdit(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.mode = modeExpandedCell

	_, cmd := m.handleExpandedCellKey(key("v"))
	if cmd == nil {
		t.Fatal("expected a Cmd from starting the $EDITOR edit")
	}
	// Unlike every other key, "v" must not fall through to the default
	// dismiss-the-overlay case.
	if m.mode != modeExpandedCell {
		t.Errorf("mode = %v, want modeExpandedCell (still unchanged until the editor finishes)", m.mode)
	}
}

func TestUpdate_EditorFinishedMsg_CommitsToOverlayAndReturnsToNormal(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.mode = modeExpandedCell

	m.Update(editorFinishedMsg{row: 0, col: 1, value: "99"})

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
	v, ok := m.overlay.Get(0, 1)
	if !ok || v != "99" {
		t.Errorf("overlay.Get(0,1) = %q, %v; want %q, true", v, ok, "99")
	}
}

func TestUpdate_EditorFinishedMsg_ErrorSetsStatusWithoutTouchingOverlay(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")

	m.Update(editorFinishedMsg{row: 0, col: 0, err: errors.New("boom")})

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want modeNormal", m.mode)
	}
	if !strings.Contains(m.statusMsg, "boom") {
		t.Errorf("statusMsg = %q, want it to mention the error", m.statusMsg)
	}
	if _, ok := m.overlay.Get(0, 0); ok {
		t.Error("a failed edit should not have touched the overlay")
	}
}

func TestStartSave_WritesFileWithOverlayApplied(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.overlay.Set(1, 0, "edited")

	outPath := filepath.Join(t.TempDir(), "out.csv")
	cmd := m.startSave(outPath)
	runCmd(t, m, cmd)

	if m.statusMsg == "" || !strings.Contains(m.statusMsg, "saved") {
		t.Errorf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	want := "a,b\n1,2\nedited,4\n"
	if string(got) != want {
		t.Errorf("saved file = %q, want %q", string(got), want)
	}
}

// TestStartSave_KeepsARowThatIsNotCSV covers a real report: a Markdown
// comment like `"tab"` in a file whose delimiter detection fell back to
// comma puts a quote inside a field. A save of an edit to that row was
// refused as "not valid RFC 4180 CSV". It is saved now, with only the
// edited cell changed and the rest of the row as it was written.
func TestStartSave_KeepsARowThatIsNotCSV(t *testing.T) {
	m := newTestModel(t, `a,b
1,2 "tab" 3,4
`)
	m.overlay.Set(0, 0, "x")

	outPath := filepath.Join(t.TempDir(), "out.csv")
	cmd := m.startSave(outPath)
	runCmd(t, m, cmd)

	if got, want := readFile(t, outPath), "a,b\nx,2 \"tab\" 3,4\n"; got != want {
		t.Errorf("status %q\n got %q\nwant %q", m.statusMsg, got, want)
	}
}

func TestNoHeader_Row0IsTreatedAsData(t *testing.T) {
	m := newTestModelNoHeader(t, "1,2\n3,4\n5,6\n")

	if got := m.dataRowCount(); got != 3 {
		t.Errorf("dataRowCount() = %d, want 3 (all 3 rows count as data under --no-header)", got)
	}
	fields, err := m.preparedFields(0)
	if err != nil {
		t.Fatalf("preparedRow(0): %v", err)
	}
	if len(fields) != 2 || fields[0] != "1" || fields[1] != "2" {
		t.Errorf("preparedRow(0) = %v, want the file's actual first row [1 2], not skipped as a header", fields)
	}
}

func TestNoHeader_SyntheticColumnLabels(t *testing.T) {
	m := newTestModelNoHeader(t, "1,2,3\n4,5,6\n")

	header, _, err := m.headerFields()
	if err != nil {
		t.Fatalf("headerFields: %v", err)
	}
	want := []string{"col 1", "col 2", "col 3"}
	if !reflect.DeepEqual(header, want) {
		t.Errorf("headerFields() = %v, want %v", header, want)
	}
	if got := m.columnName(1); got != "col 2" {
		t.Errorf("columnName(1) = %q, want %q", got, "col 2")
	}
	if got := m.maxCol(); got != 2 {
		t.Errorf("maxCol() = %d, want 2 (3 columns)", got)
	}
}

// TestRaggedHeader_ColumnCountComesFromDataRows covers a call detail record
// (CDR) export, whose row 0 is a banner line carrying no delimiter at
// all while the records below it have hundreds of fields each. Deriving the
// column count from row 0 alone pinned the whole grid to that banner's
// width — the data columns existed and parsed fine, but there was no way to
// scroll right to any of them.
func TestRaggedHeader_ColumnCountComesFromDataRows(t *testing.T) {
	m := newTestModel(t, "CDR export banner\nATTEMPT,gw1,Japan,VoIP\nSTOP,gw1,Japan,VoIP\n")

	m.View() // widest-row sampling happens as rows are rendered

	if got := m.maxCol(); got != 3 {
		t.Errorf("maxCol() = %d, want 3 (4 columns in the data rows, not 2 in the banner)", got)
	}
	if got := m.View().Content; !strings.Contains(got, "Japan") {
		t.Errorf("View() = %q, want the data columns beyond the banner's width to be reachable", got)
	}
}

// TestRaggedHeader_ColumnCountDoesNotShrinkOnScroll pins the count's
// monotonicity: it is the widest row *sampled so far*, so scrolling from a
// long record onto a short one must not retract columns out from under a
// cursor already parked to the right of the short row's last field.
func TestRaggedHeader_ColumnCountDoesNotShrinkOnScroll(t *testing.T) {
	m := newTestModel(t, "h1,h2\na,b,c,d,e\nx,y\n")
	m.height = 3 // header + one data line + the footer line: rows scroll one at a time

	m.View()
	if got := m.maxCol(); got != 4 {
		t.Fatalf("setup: maxCol() = %d, want 4 after sampling the 5-field row", got)
	}

	m.row = 1
	m.viewportTop = scrollToShow(m.viewportTop, m.row, m.visibleDataRows())
	m.View()

	if got := m.maxCol(); got != 4 {
		t.Errorf("maxCol() = %d, want 4 retained after scrolling to the 2-field row", got)
	}
}

func TestHeader_DefaultUsesRealFirstRowAsHeader(t *testing.T) {
	// Sanity check that ordinary (non---no-header) models are unaffected:
	// headerFields returns the file's real header, not synthetic labels.
	m := newTestModel(t, "name,age\nalice,30\n")

	header, _, err := m.headerFields()
	if err != nil {
		t.Fatalf("headerFields: %v", err)
	}
	want := []string{"name", "age"}
	if !reflect.DeepEqual(header, want) {
		t.Errorf("headerFields() = %v, want %v", header, want)
	}
	if got := m.dataRowCount(); got != 1 {
		t.Errorf("dataRowCount() = %d, want 1 (header row excluded)", got)
	}
}

// TestNoHeader_VisibleDataRowsMatchesNormalMode is a regression test for a
// real layout bug: visibleDataRows used to subtract m.headerRows (0 under
// --no-header) from the available height, on the mistaken assumption that
// no header meant one less screen line was spoken for. In fact View()
// always renders exactly one pinned top line regardless — the real header,
// or headerFields' synthetic "col 1", "col 2", ... labels under
// --no-header — so --no-header must reserve the exact same one line for it
// as normal mode does. Getting this wrong made the rendered content run one
// line past the terminal height, pushing the footer (and its "n rows"
// status) off screen entirely.
func TestNoHeader_VisibleDataRowsMatchesNormalMode(t *testing.T) {
	normal := newTestModel(t, "a,b\n1,2\n")
	noHeader := newTestModelNoHeader(t, "1,2\n3,4\n")

	if normal.visibleDataRows() != noHeader.visibleDataRows() {
		t.Errorf("visibleDataRows() = %d (normal) vs %d (--no-header), want equal for the same terminal height",
			normal.visibleDataRows(), noHeader.visibleDataRows())
	}
}

func TestNoHeader_SaveRoundTrip_WritesNoSyntheticHeaderLine(t *testing.T) {
	m := newTestModelNoHeader(t, "1,2\n3,4\n")
	m.overlay.Set(1, 0, "edited")

	outPath := filepath.Join(t.TempDir(), "out.csv")
	cmd := m.startSave(outPath)
	runCmd(t, m, cmd)

	if m.statusMsg == "" || !strings.Contains(m.statusMsg, "saved") {
		t.Fatalf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	want := "1,2\nedited,4\n"
	if string(got) != want {
		t.Errorf("saved file = %q, want %q (no \"col 1,col 2\" header line)", string(got), want)
	}
}

// TestStartSave_PreservesNonCommaDelimiter is a regression guard for saving
// a file opened with a non-default delimiter (-d): the save must round-trip
// with the same separator the file was opened with (csvindex.File.Delimiter,
// threaded through edits.WriteCSV), not silently switch back to comma.
func TestStartSave_PreservesNonCommaDelimiter(t *testing.T) {
	srcPath := filepath.Join(t.TempDir(), "semicolon.csv")
	if err := os.WriteFile(srcPath, []byte("a;b\n1;2\n3;4\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := csvindex.Open(srcPath, csvindex.Options{Delimiter: ';'})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}

	m := New(srcPath, srcPath, f, true, false, false, false)
	m.width, m.height = 80, 10
	m.overlay.Set(1, 0, "edited")

	outPath := filepath.Join(t.TempDir(), "out.csv")
	cmd := m.startSave(outPath)
	runCmd(t, m, cmd)

	if m.statusMsg == "" || !strings.Contains(m.statusMsg, "saved") {
		t.Fatalf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	want := "a;b\n1;2\nedited;4\n"
	if string(got) != want {
		t.Errorf("saved file = %q, want %q (semicolon-delimited, not comma)", string(got), want)
	}
}

// TestSaveCommand_SamePathAsMmappedSource_DoesNotCorruptLiveMapping guards
// against the bug "w" with a default path used to hit: saving back to
// exactly the path csvindex.File still has mmap'd. startSave used to
// os.Create (== truncate) that path directly, which corrupted or crashed
// the whole program because the running mmap was still backed by that
// same, now-truncated file. It must instead write a temp file and rename
// it into place, leaving the original inode -- and this session's mapping
// of it -- untouched.
func TestSaveCommand_SamePathAsMmappedSource_DoesNotCorruptLiveMapping(t *testing.T) {
	path, m := newTestModelAt(t, "same.csv", "a,b\n1,2\n3,4\n")
	m.overlay.Set(0, 0, "edited")

	cmd, _ := m.startSaveOrPrompt()
	runCmd(t, m, cmd)

	if m.statusMsg == "" || !strings.Contains(m.statusMsg, "saved") {
		t.Fatalf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "a,b\nedited,2\n3,4\n"; string(got) != want {
		t.Errorf("saved file = %q, want %q", string(got), want)
	}

	// The live mapping is still backed by the old (now unlinked) inode, so
	// it must still read out the original pre-save bytes without error.
	row, err := m.file.Row(1)
	if err != nil {
		t.Fatalf("Row(1) after self-overwriting save: %v", err)
	}
	if row[0] != "1" || row[1] != "2" {
		t.Errorf("Row(1) after save = %v, want original [1 2] (mapping corrupted?)", row)
	}
}

func TestUpdate_EditorFinishedMsg_AutosavesToDefaultPath(t *testing.T) {
	path, m := newTestModelAt(t, "auto.csv", "a,b\n1,2\n")

	_, cmd := m.Update(editorFinishedMsg{row: 0, col: 1, value: "99"})
	if cmd == nil {
		t.Fatal("expected an autosave Cmd after a successful $EDITOR edit")
	}
	runCmd(t, m, cmd)

	if !strings.Contains(m.statusMsg, "saved") {
		t.Errorf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "a,b\n1,99\n"; string(got) != want {
		t.Errorf("file after autosave = %q, want %q", string(got), want)
	}
}

// TestUpdate_EditorFinishedMsg_AutosavesMultilineCellAsValidCSV closes the
// loop on this project's core edit-then-save promise for the case the old
// bubbles/textinput editor flatly couldn't handle: a $EDITOR session that
// leaves a multi-line value (e.g. someone added a line inside a quoted
// field) must autosave to a file that's still valid, re-parseable CSV
// with that value intact -- not just bytes that happen to contain the
// right substring.
func TestUpdate_EditorFinishedMsg_AutosavesMultilineCellAsValidCSV(t *testing.T) {
	path, m := newTestModelAt(t, "multiline.csv", "id,note\n1,\"line1\nline2\"\n")

	edited := "line1\nline2\nline3"
	_, cmd := m.Update(editorFinishedMsg{row: 0, col: 1, value: edited})
	if cmd == nil {
		t.Fatal("expected an autosave Cmd after a successful $EDITOR edit")
	}
	runCmd(t, m, cmd)

	if !strings.Contains(m.statusMsg, "saved") {
		t.Fatalf("statusMsg = %q, want a saved confirmation", m.statusMsg)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("saved file is not valid CSV: %v", err)
	}
	want := [][]string{{"id", "note"}, {"1", edited}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("saved records = %v, want %v", records, want)
	}

	// The app's own reading path (csvindex.File, backed by mmap) must also
	// parse it back out correctly -- the multi-line edit needs to survive
	// not just a generic CSV parser but this project's own row indexing.
	reopened, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatalf("re-opening saved file: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	deadline := time.Now().Add(2 * time.Second)
	for !reopened.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	row, err := reopened.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if row[1] != edited {
		t.Errorf("re-opened Row(1)[1] = %q, want %q", row[1], edited)
	}
}

// TestUpdate_EditorFinishedMsg_NoAutosaveForWorkbook covers a request: an
// xlsx edit must land in the overlay (so "w" can pick it up) but must NOT
// trigger the automatic save every CSV edit gets — a workbook save
// rewrites the whole file (see startSaveWorkbook), not just the row
// touched, so autosaving on every keystroke's worth of edit is far more
// expensive than the CSV case editorFinishedMsg otherwise mirrors.
func TestUpdate_EditorFinishedMsg_NoAutosaveForWorkbook(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"h"}, {"a"}},
	}, []string{"one"})

	m.Update(editorFinishedMsg{row: 0, col: 0, value: "9"})
	if m.saveRunning != nil {
		t.Error("expected no autosave for an xlsx session — only \"w\" should persist it")
	}
	v, ok := m.overlay.Get(0, 0)
	if !ok || v != "9" {
		t.Errorf("overlay.Get(0,0) = %q, %v; want %q, true (edit should still land in the overlay)", v, ok, "9")
	}
	if !m.dirty {
		t.Error("dirty = false, want true — the quit-confirmation guard still needs to see this edit as unsaved")
	}
}

func TestUpdate_EditorFinishedMsg_NoAutosaveWithoutDefaultPath(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.savePath = "" // e.g. piped stdin with no ":w" argument given

	_, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, value: "9"})
	if cmd != nil {
		t.Error("expected no autosave Cmd when there's no default save path")
	}
	v, ok := m.overlay.Get(0, 0)
	if !ok || v != "9" {
		t.Errorf("overlay.Get(0,0) = %q, %v; want %q, true (edit should still land in the overlay)", v, ok, "9")
	}
}

// TestUpdate_EditorFinishedMsg_StdinEditRequiresExplicitW is the piped-
// stdin counterpart to TestUpdate_EditorFinishedMsg_XlsxEditPersistsOnQuitSave
// (sheet_test.go): a report asked specifically whether the no-autosave
// change for xlsx also holds for `cat f.csv | csvless` (savePath == "",
// the same case TestUpdate_EditorFinishedMsg_NoAutosaveWithoutDefaultPath
// already covers for the Cmd-is-nil half). That existing test only checks
// no Cmd fires; it doesn't touch a real file on disk, so it can't actually
// prove nothing gets written. This test opens a real temp file the way
// newTestModelAt does, edits it with savePath == "" (mirroring runStdin's
// own "(stdin)", "" call to tui.New in cmd/csvless/main.go), confirms nothing
// lands on disk yet, then drives the actual "w" -> prompt -> Enter path
// (handleKey, then handleSavePromptKey — the same route the piped-input
// help text and AGENTS.md describe as required for a save without a
// default path) and confirms the edit reaches the file only at that point.
func TestUpdate_EditorFinishedMsg_StdinEditRequiresExplicitW(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdin-like.csv")
	original := "a,b\n1,2\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	// Same shape as runStdin's tui.New("(stdin)", "", file, ...): a
	// non-empty display filename but an empty savePath, since the real
	// stdin case has no meaningful default to autosave to.
	m := New("(stdin)", "", f, true, false, false, false)
	m.width, m.height = 80, 10

	_, cmd := m.Update(editorFinishedMsg{row: 0, col: 1, value: "99"})
	if cmd != nil {
		t.Fatal("expected no autosave Cmd for a piped-stdin session (savePath == \"\")")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != original {
		t.Errorf("file on disk = %q, want it untouched (%q) until an explicit \"w\"", string(got), original)
	}

	_, wCmd := m.handleKey(key("w"))
	if wCmd != nil {
		t.Error("expected \"w\" with no default path to open the save prompt, not save directly")
	}
	if m.mode != modeSavePrompt {
		t.Fatalf("mode = %v, want modeSavePrompt", m.mode)
	}
	m.input.SetValue(path)
	m.handleSavePromptKey(keyEnter())
	// path already exists (this test stands in for stdin with a real
	// file), so the prompt asks before replacing it.
	_, saveCmd := m.handleKey(key("y"))
	runCmd(t, m, saveCmd)

	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after \"w\": %v", err)
	}
	if want := "a,b\n1,99\n"; string(got) != want {
		t.Errorf("file after \"w\" = %q, want %q — the edit must reach disk once \"w\" is pressed", string(got), want)
	}
}

func TestHandleKey_ArrowKeysNavigate(t *testing.T) {
	m := newTestModel(t, "a,b,c\n1,2,3\n4,5,6\n7,8,9\n")

	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.row != 1 {
		t.Errorf("after Down, row = %d, want 1", m.row)
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.col != 1 {
		t.Errorf("after Right, col = %d, want 1", m.col)
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.col != 0 {
		t.Errorf("after Left, col = %d, want 0", m.col)
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.row != 0 {
		t.Errorf("after Up, row = %d, want 0", m.row)
	}
}

func TestHandleKey_SpacePagesDown(t *testing.T) {
	// Regression test: bubbletea's space bar arrives as
	// tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, whose String() is
	// "space" (v1 reported the literal " " instead — a keymap entry built
	// around that older assumption would silently never match here).
	m := newTestModel(t, buildCSVRows(100))
	m.height = 10 // visibleDataRows = 10 - 1(header) - 1(footer) = 8

	m.handleKey(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.row != m.visibleDataRows() {
		t.Errorf("after space, row = %d, want %d (one full page)", m.row, m.visibleDataRows())
	}

	m.handleKey(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	if m.row != 0 {
		t.Errorf("after ctrl+b, row = %d, want 0", m.row)
	}
}

// TestHandleKey_FAndBPageLikeSpaceAndCtrlB covers less's own "f"/"b"
// aliases for paging forward/backward, added alongside vi's space/ctrl-f
// and ctrl-b.
func TestHandleKey_FAndBPageLikeSpaceAndCtrlB(t *testing.T) {
	m := newTestModel(t, buildCSVRows(100))
	m.height = 10 // visibleDataRows = 10 - 1(header) - 1(footer) = 8

	m.handleKey(key("f"))
	if m.row != m.visibleDataRows() {
		t.Errorf("after f, row = %d, want %d (one full page)", m.row, m.visibleDataRows())
	}
	m.handleKey(key("b"))
	if m.row != 0 {
		t.Errorf("after b, row = %d, want 0", m.row)
	}
}

// TestHandleKey_PgDownPgUpKeys covers the real PageDown/PageUp keys
// (bubbletea reports these as "pgdown"/"pgup"), which the top-level keymap
// didn't bind before — only the expanded-cell view's own ad hoc switch did.
func TestHandleKey_PgDownPgUpKeys(t *testing.T) {
	m := newTestModel(t, buildCSVRows(100))
	m.height = 10

	m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.row != m.visibleDataRows() {
		t.Errorf("after PageDown, row = %d, want %d", m.row, m.visibleDataRows())
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.row != 0 {
		t.Errorf("after PageUp, row = %d, want 0", m.row)
	}
}

// TestHandleKey_DAndUHalfPage covers less's own "d"/"u" half-page motions.
func TestHandleKey_DAndUHalfPage(t *testing.T) {
	m := newTestModel(t, buildCSVRows(100))
	m.height = 10 // visibleDataRows = 8, half = 4

	m.handleKey(key("d"))
	if want := m.visibleDataRows() / 2; m.row != want {
		t.Errorf("after d, row = %d, want %d (half a page down)", m.row, want)
	}
	m.handleKey(key("u"))
	if m.row != 0 {
		t.Errorf("after u, row = %d, want 0 (half a page back up)", m.row)
	}
}

// TestHandleKey_CtrlDAndCtrlUHalfPage covers less's ^D/^U, which the help
// screen advertised as "d / C-d" and "u / C-u" while the keymap never bound
// them, so pressing them did nothing.
func TestHandleKey_CtrlDAndCtrlUHalfPage(t *testing.T) {
	m := newTestModel(t, buildCSVRows(100))
	m.height = 10

	m.handleKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if want := m.visibleDataRows() / 2; m.row != want {
		t.Errorf("after ctrl+d, row = %d, want %d (half a page down)", m.row, want)
	}
	m.handleKey(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if m.row != 0 {
		t.Errorf("after ctrl+u, row = %d, want 0 (half a page back up)", m.row)
	}
}

// TestHelpSections_EveryAdvertisedKeyIsBound guards against the help screen
// and the keymap drifting apart: "C-d"/"C-u" were listed in HelpSections
// for a long time without ever being bound in keymap.Vi().
func TestHelpSections_EveryAdvertisedKeyIsBound(t *testing.T) {
	named := map[string]string{
		"SPACE": "space", "CR": "enter", "Esc": "esc",
		"←": "left", "→": "right", "↑": "up", "↓": "down",
	}
	km := keymap.Vi()
	sections := HelpSections(HelpEntry{Keys: "v"}, HelpEntry{Keys: "w"})
	for _, s := range sections {
		for _, e := range s.Entries {
			for tok := range strings.SplitSeq(e.Keys, " / ") {
				if strings.Contains(tok, "<n>") {
					continue // count prefix, not a key of its own
				}
				k := tok
				if n, ok := named[tok]; ok {
					k = n
				} else if rest, ok := strings.CutPrefix(tok, "C-"); ok {
					k = "ctrl+" + rest
				}
				if _, exact, _ := km.Lookup(k); !exact {
					t.Errorf("help lists %q (%s) but keymap.Vi() has no %q binding", tok, e.Desc, k)
				}
			}
		}
	}
}

// TestHandleKey_CapitalHOpensHelp covers "H" as the new help key, freed up
// now that "?" means SearchBackward.
func TestHandleKey_CapitalHOpensHelp(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	m.handleKey(key("H"))
	if m.mode != modeHelp {
		t.Errorf("mode = %v, want modeHelp", m.mode)
	}
}

func buildCSVRows(n int) string {
	var b strings.Builder
	b.WriteString("a\n")
	for i := range n {
		b.WriteString(strconv.Itoa(i))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestHandleKey_EditInvalidatesRowCache(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")

	// Prime the cache for data row 0.
	got, err := m.preparedFields(0)
	if err != nil {
		t.Fatalf("preparedRow: %v", err)
	}
	if got[0] != "1" {
		t.Fatalf("preparedRow(0) = %v, want first field %q", got, "1")
	}

	m.row, m.col = 0, 0
	m.Update(editorFinishedMsg{row: 0, col: 0, value: "9"})

	got, err = m.preparedFields(0)
	if err != nil {
		t.Fatalf("preparedRow: %v", err)
	}
	if got[0] != "9" {
		t.Errorf("preparedRow(0) after edit = %v, want first field %q (stale cache?)", got, "9")
	}
}

// TestView_CachesRowDecodingAcrossRenders: decoding a row goes through all
// of its bytes, hundreds of KB in this project's own sample data, and
// decoding every visible row again on each key made movement slow. The rows
// are cut off the file once the first screen is drawn, so that any read of
// one for the next screen finds the file cut short. The header stays: each
// draw checks that it is still there.
func TestView_CachesRowDecodingAcrossRenders(t *testing.T) {
	const header = "a,b\n"
	path, m := newTestModelAt(t, "test.csv", header+"x1,y1\nx2,y2\nx3,y3\n")
	m.View() // first render: everything decoded from scratch

	if err := os.Truncate(path, int64(len(header))); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	m.Update(key("j"))
	frame := ansi.Strip(m.View().Content)
	if isCut(m.file) {
		t.Error("a row was read again")
	}
	for _, cell := range []string{"x1", "y1", "x2", "y2", "x3", "y3"} {
		if !strings.Contains(frame, cell) {
			t.Errorf("%s is gone:\n%s", cell, frame)
		}
	}
}

func TestRowsIdentical(t *testing.T) {
	a := []string{"a", "b"}
	b := []string{"a", "b"} // same content, different backing array
	empty := []string{}

	tests := []struct {
		name string
		x, y [][]string
		want bool
	}{
		{"same slice reused", [][]string{a}, [][]string{a}, true},
		{"equal content, different backing array", [][]string{a}, [][]string{b}, false},
		{"different lengths", [][]string{a}, [][]string{a, a}, false},
		{"both empty rows", [][]string{empty}, [][]string{empty}, true},
		{"one empty, one not", [][]string{empty}, [][]string{a}, false},
		{"both nil", nil, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsIdentical(tt.x, tt.y); got != tt.want {
				t.Errorf("rowsIdentical(%v, %v) = %v, want %v", tt.x, tt.y, got, tt.want)
			}
		})
	}
}

func TestDataRowWidths_ReusesResultForIdenticalRows(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	rows := [][]string{{"x", "yyy"}}

	first := m.dataRowWidths(rows, 2)
	second := m.dataRowWidths(rows, 2)

	if &first[0] != &second[0] {
		t.Errorf("dataRowWidths recomputed for the exact same row slices, want the cached result reused")
	}
	if want := []int{1, 3}; !reflect.DeepEqual(second, want) {
		t.Errorf("widths = %v, want %v", second, want)
	}
}

func TestDataRowWidths_RecomputesForDifferentRows(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")

	m.dataRowWidths([][]string{{"x", "y"}}, 2)
	got := m.dataRowWidths([][]string{{"longer", "z"}}, 2)

	if want := []int{6, 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("widths = %v, want %v (cache must not return stale widths for different rows)", got, want)
	}
}

// TestView_ColumnWidthsReflectEditAfterCache guards the cache against ever
// showing a stale (too-narrow) column after an edit widens a visible cell:
// invalidateRow forces preparedRow to return a fresh, differently-addressed
// slice, which rowsIdentical must treat as "changed" so columnWidths
// re-measures rather than reusing the pre-edit cache entry.
func TestView_ColumnWidthsReflectEditAfterCache(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.View() // populate the width cache at the original (narrow) content

	m.overlay.Set(0, 1, "much longer than before")
	m.invalidateRow(0)
	view := m.View()

	if !strings.Contains(view.Content, "much longer than before") {
		t.Errorf("View() after edit = %q, want it to show the widened cell in full", view.Content)
	}
}

func TestView_ColumnWidthsReflectScroll(t *testing.T) {
	// Row 0 has a short cell; a much later row has a long one. Widths
	// computed while row 0 is in view must not linger once scrolled past
	// it — otherwise a stale, too-narrow cache from before the scroll
	// would still be "identical" only by accident, never by design.
	var b strings.Builder
	b.WriteString("a,b\n")
	for i := range 20 {
		if i == 15 {
			b.WriteString("short,this-cell-is-quite-long\n")
			continue
		}
		b.WriteString("short,s\n")
	}
	m := newTestModel(t, b.String())
	m.height = 5 // small viewport so row 15 starts off-screen

	first := m.View()
	if strings.Contains(first.Content, "this-cell-is-quite-long") {
		t.Fatalf("setup error: long row should not be visible yet")
	}

	m.row = 15
	m.viewportTop = scrollToShow(m.viewportTop, m.row, m.visibleDataRows())
	scrolled := m.View()
	if !strings.Contains(scrolled.Content, "this-cell-is-quite-long") {
		t.Errorf("after scrolling to the long row, View() = %q, want the column widened to show it in full", scrolled.Content)
	}
}

func TestView_ColumnColorOnByDefault(t *testing.T) {
	// Row 1 ("3,4") is neither the header nor the cursor row (cursor starts
	// at row 0), so any color on it can only come from column coloring.
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	view := m.View().Content
	if !strings.Contains(view, columnColorANSI[0]) {
		t.Errorf("View() should color non-cursor data cells by default, got:\n%q", view)
	}
}

func TestView_ColumnColorCanBeDisabled(t *testing.T) {
	f := openTestFile(t, "a,b\n1,2\n3,4\n")
	m := New("test.csv", "test.csv", f, false, false, false, false)
	m.width, m.height = 80, 10

	view := m.View().Content
	if strings.Contains(view, columnColorANSI[0]) {
		t.Errorf("View() with color disabled should not emit column color codes, got:\n%q", view)
	}
}

func TestView_BorderOffByDefault(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	view := m.View().Content
	for _, glyph := range []string{borderSet.topLeft, borderSet.midLeft, borderSet.bottomLeft, "│"} {
		if strings.Contains(view, glyph) {
			t.Errorf("View() without -border should not emit box-drawing glyph %q, got:\n%q", glyph, view)
		}
	}
}

func TestView_BorderDrawsBoxAroundGrid(t *testing.T) {
	f := openTestFile(t, "a,b\n1,2\n3,4\n")
	m := New("test.csv", "test.csv", f, true, true, false, false)
	m.width, m.height = 80, 10

	lines := strings.Split(m.View().Content, "\n")
	if len(lines) < 5 {
		t.Fatalf("View() with -border produced too few lines: %d\n%q", len(lines), lines)
	}
	if !strings.Contains(lines[0], borderSet.topLeft) || !strings.Contains(lines[0], borderSet.topRight) {
		t.Errorf("line 0 should be the top border, got %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], borderVBar) {
		t.Errorf("header row should start with %q, got %q", borderVBar, lines[1])
	}
	if !strings.Contains(lines[2], borderSet.midLeft) || !strings.Contains(lines[2], borderSet.midRight) {
		t.Errorf("line 2 should be the header/data divider, got %q", lines[2])
	}
	if !strings.HasPrefix(lines[3], borderVBar) {
		t.Errorf("first data row should start with %q, got %q", borderVBar, lines[3])
	}
}

// TestView_BorderReservesThreeExtraLines pins visibleDataRows' contract
// with -border: the top border, header/data divider, and bottom border
// each take a real screen line, so a border-on grid must show exactly 3
// fewer data rows than the same height would allow with -border off,
// never silently growing height or clipping the footer to make room.
func TestView_BorderReservesThreeExtraLines(t *testing.T) {
	csv := "a\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"
	plain := newTestModel(t, csv)
	plain.width, plain.height = 40, 12

	f := openTestFile(t, csv)
	bordered := New("test.csv", "test.csv", f, true, true, false, false)
	bordered.width, bordered.height = 40, 12

	if got, want := bordered.visibleDataRows(), plain.visibleDataRows()-3; got != want {
		t.Errorf("visibleDataRows() with -border = %d, want %d (3 fewer than %d)", got, want, plain.visibleDataRows())
	}
}

// buildWideCSV returns a CSV with n short, distinct columns: more than can
// fit in a narrow terminal, but each individually well over MinWidth.
func buildWideCSV(n int) string {
	headers := make([]string, n)
	values := make([]string, n)
	for i := range n {
		headers[i] = fmt.Sprintf("col%02d", i)
		values[i] = fmt.Sprintf("val%02d", i)
	}
	return strings.Join(headers, ",") + "\n" + strings.Join(values, ",") + "\n"
}

func TestView_WideRowScrollsInsteadOfCollapsingAllColumns(t *testing.T) {
	// Regression test: with many more columns than fit in the terminal
	// width, View used to squeeze every single one down toward MinWidth so
	// they'd all render as nothing but an ellipsis. It should instead show
	// only as many columns as fit, each at a readable width, matching how
	// `less -S` hides the rest rather than crushing everything.
	m := newTestModel(t, buildWideCSV(40))
	m.width = 40 // room for maybe 5-6 of the 40 columns at a readable width

	view := m.View().Content
	if !strings.Contains(view, "col00") || !strings.Contains(view, "val00") {
		t.Errorf("View() should show the first column fully readable, got:\n%s", view)
	}
	if strings.Contains(view, "col39") {
		t.Errorf("View() at col 0 should not yet show the last column, got:\n%s", view)
	}
}

func TestHandleKey_LineEndScrollsToShowLastColumn(t *testing.T) {
	m := newTestModel(t, buildWideCSV(40))
	m.width = 40

	m.handleKey(key("$"))
	if m.col != 39 {
		t.Fatalf("after $, col = %d, want 39", m.col)
	}

	view := m.View().Content
	if !strings.Contains(view, "col39") || !strings.Contains(view, "val39") {
		t.Errorf("View() after $ should scroll to show the last column, got:\n%s", view)
	}
}

func TestHandleKey_LineStartScrollsBackToFirstColumn(t *testing.T) {
	m := newTestModel(t, buildWideCSV(40))
	m.width = 40

	m.handleKey(key("$"))
	m.View() // scroll viewportLeft to show the last column
	m.handleKey(key("0"))
	if m.col != 0 {
		t.Fatalf("after 0, col = %d, want 0", m.col)
	}

	view := m.View().Content
	if !strings.Contains(view, "col00") || !strings.Contains(view, "val00") {
		t.Errorf("View() after 0 should scroll back to show the first column, got:\n%s", view)
	}
}

func equalOrder(got, want []uint32) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestFooter_ShowsDelimiter and its tab sibling pin the delimiter always
// being on screen. It's auto-detected — a guess that silently changes how
// every row is read — and a wrong guess has no other visible symptom than
// a grid that's inexplicably narrow, so the guess itself has to be
// inspectable. See renderFooter.
func TestFooter_ShowsDelimiter(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	view := m.View().Content
	if !strings.Contains(view, "d:,") {
		t.Errorf("View() footer = %q, want it to report the \"d:,\" delimiter", view)
	}
}

func TestFooter_ShowsTabDelimiterQuoted(t *testing.T) {
	// A literal tab in the footer would be indistinguishable from padding,
	// hence the escaped "\t" rather than the raw byte.
	m := newTestModel(t, "a\tb\n1\t2\n")
	view := m.View().Content
	if !strings.Contains(view, `d:\t`) {
		t.Errorf("View() footer = %q, want it to report the \"d:\\t\" delimiter", view)
	}
}

// TestFooter_DoesNotEchoSearchQuery pins that a confirmed search leaves no
// standing footer echo: a search is a completed action whose result is the
// cursor sitting on the match — less/vi show nothing either. Contrast with
// the & filter below, which keeps rows hidden for as long as it's active
// and so must stay visible.
func TestFooter_DoesNotEchoSearchQuery(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\nzz,4\n")
	m.handleKey(key("/"))
	m.input.SetValue("zz")
	_, cmd := m.handleSearchKey(keyEnter())
	runCmd(t, m, cmd)
	if footer := footerOf(t, m); strings.Contains(footer, "zz") {
		t.Errorf("footer = %q, want no standing echo of the search query", footer)
	}
}

func TestFooter_ShowsActiveFilterQuery(t *testing.T) {
	m := newTestModel(t, "name,city\nalice,tokyo\nbob,osaka\n")
	filterFor(t, m, "osaka")
	if footer := footerOf(t, m); !strings.Contains(footer, "&osaka") {
		t.Errorf("footer = %q, want the active filter kept visible — it's what's hiding rows", footer)
	}
}
func TestFooter_ErrorStatusIsColored(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.setStatus(statusError, "save failed: %v", errors.New("disk full"))

	view := m.View().Content
	want := footerErrorStyle.Render("save failed: disk full")
	if !strings.Contains(view, want) {
		t.Errorf("View() = %q, want the error status styled with footerErrorStyle", view)
	}
}

func TestFooter_SuccessStatusIsColored(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.setStatus(statusSuccess, "saved to %s", "out.csv")

	view := m.View().Content
	want := footerSuccessStyle.Render("saved to out.csv")
	if !strings.Contains(view, want) {
		t.Errorf("View() = %q, want the success status styled with footerSuccessStyle", view)
	}
}

func TestFooter_NeutralStatusIsUnstyled(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.setStatus(statusNeutral, "no previous search")

	view := m.View().Content
	if !strings.Contains(view, "no previous search") {
		t.Fatalf("View() = %q, want the neutral status text present", view)
	}
	if strings.Contains(view, footerErrorStyle.Render("no previous search")) ||
		strings.Contains(view, footerSuccessStyle.Render("no previous search")) {
		t.Errorf("View() = %q, want a neutral status to render unstyled", view)
	}
}

// footerLinesOf returns the footer's lines. View writes no trailing
// newline, so the footer occupies exactly the last footerRows lines.
func footerLinesOf(t *testing.T, m *Model) []string {
	t.Helper()
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) < footerRows {
		t.Fatalf("View() produced %d lines, want at least footerRows=%d", len(lines), footerRows)
	}
	return lines[len(lines)-footerRows:]
}

// footerOf is footerLinesOf joined back up, for tests that only care that
// some text survived somewhere in the footer.
func footerOf(t *testing.T, m *Model) string {
	t.Helper()
	return strings.Join(footerLinesOf(t, m), "\n")
}

// multiLineHeaderCSV has an RFC 4180 embedded newline inside a quoted
// header cell. Decoding passes it through verbatim, so anything that
// renders a header field without sanitizing it injects a real line break
// into a fixed-height screen.
const multiLineHeaderCSV = "\"a\nb\",c\n1,2\n3,4\n"

// TestView_LineCountAlwaysEqualsHeight is the invariant the whole
// fixed-height viewport rests on, and which nothing tested before now:
// View must emit exactly m.height lines (1 header + visibleDataRows +
// footerRows), whatever the mode or the content. One line too many and the
// terminal scrolls, silently eating the header row.
func TestView_LineCountAlwaysEqualsHeight(t *testing.T) {
	for _, height := range []int{4, 5, 10, 24} {
		for _, tc := range []struct {
			name  string
			setup func(t *testing.T) *Model
		}{
			{"idle", func(t *testing.T) *Model { return newTestModel(t, "a,b\n1,2\n3,4\n") }},
			{"multi-line header", func(t *testing.T) *Model { return newTestModel(t, multiLineHeaderCSV) }},
			// View's own prepareRow sanitizes the header slice the grid
			// renders from; these cover the footer's own rendering paths
			// (sort marker, sum profile) staying an invariant-safe height
			// even when the underlying header field has an embedded
			// newline.
			{"multi-line header sorted", func(t *testing.T) *Model {
				m := newTestModel(t, multiLineHeaderCSV)
				m.sortCol, m.sortDir = 0, sortview.Asc
				return m
			}},
			{"multi-line header summed", func(t *testing.T) *Model {
				m := newTestModel(t, multiLineHeaderCSV)
				m.sumCol = 0
				m.sumResult = sumStats{colType: sumColNumber, sum: 4, avg: 2, nonNull: 2}
				return m
			}},
			{"prompt open", func(t *testing.T) *Model {
				m := newTestModel(t, "a,b\n1,2\n")
				m.mode = modeSearch
				return m
			}},
			{"confirm quit", func(t *testing.T) *Model {
				m := newTestModel(t, "a,b\n1,2\n")
				m.mode = modeConfirmQuit
				return m
			}},
			{"long status", func(t *testing.T) *Model {
				m := newTestModel(t, "a,b\n1,2\n")
				m.statusMsg = strings.Repeat("x", 300)
				return m
			}},
		} {
			t.Run(fmt.Sprintf("h%d/%s", height, tc.name), func(t *testing.T) {
				m := tc.setup(t)
				m.width, m.height = 80, height
				got := len(strings.Split(m.View().Content, "\n"))
				if got != m.height {
					t.Errorf("View() emitted %d lines, want exactly m.height=%d", got, m.height)
				}
			})
		}
	}
}

// TestView_FooterLinesNeverExceedWidth pins the reported bug's root cause:
// the footer was assembled with no width limit at all, so it ran off the
// right edge instead of giving anything up.
func TestView_FooterLinesNeverExceedWidth(t *testing.T) {
	longPath := "/" + strings.Repeat("dir/", 40) + "data.csv"
	for _, width := range []int{20, 40, 80, 200} {
		for _, tc := range []struct {
			name  string
			setup func(t *testing.T) *Model
		}{
			{"long header sorted", func(t *testing.T) *Model {
				m := newTestModel(t, strings.Repeat("h", 200)+",b\n1,2\n")
				m.sortCol, m.sortDir = 0, sortview.Asc
				return m
			}},
			{"long filter query", func(t *testing.T) *Model {
				m := newTestModel(t, "a,b\n1,2\n")
				m.filterQuery = strings.Repeat("f", 200)
				return m
			}},
			{"long status", func(t *testing.T) *Model {
				m := newTestModel(t, "a,b\n1,2\n")
				m.statusMsg = strings.Repeat("s", 200)
				return m
			}},
			{"unparsable rows", func(t *testing.T) *Model {
				return newTestModel(t, "a,b\n1,x\"y\"z\n3,4\n")
			}},
			{"everything at once", func(t *testing.T) *Model {
				f := openTestFile(t, strings.Repeat("h", 200)+",b\n1,2\n")
				m := New(longPath, longPath, f, true, false, false, false)
				m.sortCol, m.sortDir = 0, sortview.Asc
				m.filterQuery = strings.Repeat("f", 50)
				m.statusMsg = strings.Repeat("s", 50)
				m.dirty = true
				return m
			}},
		} {
			t.Run(fmt.Sprintf("w%d/%s", width, tc.name), func(t *testing.T) {
				m := tc.setup(t)
				m.width, m.height = width, 10
				for i, line := range footerLinesOf(t, m) {
					// lipgloss.Width, not layout.Width: the footer now
					// carries real ANSI escapes (statusKind/parse-error
					// coloring, helpMoreHint's Faint), and layout.Width
					// is built for raw cell content — fed styled output,
					// it counts escape-code bytes as ordinary runes and
					// over-measures.
					if w := lipgloss.Width(line); w > m.width {
						t.Errorf("footer line %d is %d cells wide, want <= m.width=%d\n  %q", i, w, m.width, line)
					}
				}
			})
		}
	}
}

// TestView_FooterHasNoStrayNewline guards the height budget from the
// content side: a header cell's embedded newline reaching the footer
// unsanitized would add a physical line no arithmetic accounted for.
func TestView_FooterHasNoStrayNewline(t *testing.T) {
	m := newTestModel(t, multiLineHeaderCSV)
	m.sortCol, m.sortDir = 0, sortview.Asc
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 4, avg: 2, nonNull: 2}
	if got := len(footerLinesOf(t, m)); got != footerRows {
		t.Fatalf("footer occupies %d lines, want exactly footerRows=%d", got, footerRows)
	}
}

// longTestPath is longer than footerNameWidth and ends in a name worth
// keeping.
const longTestPath = "/path/to/a/very/deep/project/testdata/exports/sales.csv"

func newTestModelNamed(t *testing.T, path, content string) *Model {
	t.Helper()
	f := openTestFile(t, content)
	m := New(path, path, f, true, false, false, false)
	m.width, m.height = 80, 10
	return m
}

// TestFooter_SumHintNudgesTowardFullScreenView covers the discoverability
// nudge toward toggleSum's second-S full-screen profile: shown, faint
// (hintStyle, the same hintStyle filterPromptHint's "tab for ..." nudge
// uses), only while a sum result is actually on screen.
func TestFooter_SumHintNudgesTowardFullScreenView(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.width = 80
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}

	footer := m.renderFooter(m.width)
	if !strings.Contains(footer, hintStyle.Render(helpMoreHint)) {
		t.Errorf("renderFooter() = %q, want the faint %q hint", footer, helpMoreHint)
	}
}

// TestFooter_SumHintAbsentWithoutActiveSum confirms the nudge doesn't show
// up outside its one relevant context — it would be meaningless (there's
// no sum result for a second S to expand) and could be mistaken for
// unrelated help text.
func TestFooter_SumHintAbsentWithoutActiveSum(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	if footer := footerOf(t, m); strings.Contains(footer, helpMoreHint) {
		t.Errorf("footer = %q, want no sum hint without an active sum", footer)
	}
}

// TestFooter_SumHintSurvivesNarrowTerminal covers the opposite of what an
// earlier design did: back when the hint was just another footerSegment at
// prioHelp, a narrow terminal dropped it before touching any part of the
// actual sum content, so a curious first-time user on a narrow terminal
// never even saw the nudge toward "H". Now truncateWithHint always keeps
// helpMoreHint intact and truncates the sum content instead (see its doc)
// — sum:6 itself, being at the very front, still survives too at this
// width, but a value further along could be cut mid-word, which is the
// accepted tradeoff (see TestFooter_SumContentTruncatesMidWordOnNarrowTerminal).
func TestFooter_SumHintSurvivesNarrowTerminal(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.width = 22
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}

	footer := footerOf(t, m)
	if !strings.Contains(footer, helpMoreHint) {
		t.Errorf("footer = %q, want the hint to always survive, even at width=22", footer)
	}
	if !strings.Contains(footer, "sum:6") {
		t.Errorf("footer = %q, want sum content kept", footer)
	}
}

// TestFooter_SumContentTruncatesMidWordOnNarrowTerminal pins the accepted
// tradeoff behind truncateWithHint: at a width too narrow for the full sum
// profile plus the hint, the content is cut wherever it has to be — even
// mid-value — rather than dropping whole fields (sum/avg/min/max/n) the
// way an earlier design did. This is fine now that the exact same detail,
// unrounded and uncut, is always one "H" press away (renderHelpSumDetail).
func TestFooter_SumContentTruncatesMidWordOnNarrowTerminal(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.width = 15 // room for "sum:6  av…" plus the hint, not the whole profile
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}

	footer := footerOf(t, m)
	if !strings.Contains(footer, helpMoreHint) {
		t.Errorf("footer = %q, want the hint to still survive at width=15", footer)
	}
	if strings.Contains(footer, "min:1") || strings.Contains(footer, "max:5") {
		t.Errorf("footer = %q, want min/max cut off (not surviving as whole fields) at this width", footer)
	}
	// stripANSI first: helpMoreHint's faint styling adds escape bytes
	// layout.Width isn't ANSI-aware, so measuring the styled string
	// directly would overcount (the same reason renderFooter styles the
	// hint only after truncateWithHint has already settled the width).
	if plain := stripANSI(footer); layout.Width(plain) > m.width {
		t.Errorf("footer = %q is %d cells wide, want <= %d", footer, layout.Width(plain), m.width)
	}
}

// TestFooter_SumOutranksDelimiterAndPosition covers the reported follow-up:
// on a narrow terminal, S's result used to lose out to the file name,
// delimiter, and position pin — which could mean showing nothing at all for
// S once the whole footer stopped fitting, even though seeing the sum
// result in full is the entire reason S was pressed. footerSegments now
// skips the name/delimiter/sheet segments outright while a sum result is on
// screen, and renderFooter suppresses the position pin the same way, so
// name/delimiter/pin never even compete for the room.
func TestFooter_SumOutranksDelimiterAndPosition(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.width = 30 // fits "n:2  sum:6 avg:3 min:1 max:5" (28) but not much else alongside it
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}
	footer := footerOf(t, m)
	if !strings.Contains(footer, "sum:6") {
		t.Errorf("footer = %q, want the full sum detail shown", footer)
	}
	if strings.Contains(footer, "d:,") {
		t.Errorf("footer = %q, want the delimiter dropped in favor of the sum result", footer)
	}
	if strings.Contains(footer, "1/2:1") {
		t.Errorf("footer = %q, want the position pin dropped in favor of the sum result", footer)
	}
}

// TestFooter_SumSuppressesEvenAtGenerousWidth distinguishes hard
// suppression from mere low-priority dropping: at a width where the name,
// delimiter, and pin would all easily fit alongside the sum result, they
// still don't appear — footerSegments never offers them in the first place
// while m.sumCol >= 0, rather than losing a priority contest it would win
// at this width.
func TestFooter_SumSuppressesEvenAtGenerousWidth(t *testing.T) {
	m := newTestModelNamed(t, longTestPath, "a,b\n1,2\n3,4\n")
	m.width = 200
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}
	footer := footerOf(t, m)
	if !strings.Contains(footer, "sum:6") {
		t.Errorf("footer = %q, want the sum detail shown", footer)
	}
	for _, absent := range []string{"sales.csv", "d:,", "1/2:1", "[H]"} {
		if strings.Contains(footer, absent) {
			t.Errorf("footer = %q, want %q suppressed while summing, even with plenty of width", footer, absent)
		}
	}
}

// TestSumFooterNumber_NeverUsesExponentialNotation is the reported request:
// a sum comfortably within an ordinary spreadsheet's range (low millions)
// used to render as "1.23457e+06" (the 'g' verb's exponential notation)
// rather than a plain number the way Excel itself would show it.
func TestSumFooterNumber_NeverUsesExponentialNotation(t *testing.T) {
	for _, f := range []float64{1234567, 1000000, 2.60582159e+09, 0.0000123} {
		if got := sumFooterNumber(f); strings.ContainsAny(got, "eE") {
			t.Errorf("sumFooterNumber(%v) = %q, want plain decimal (no exponential notation)", f, got)
		}
	}
}

// TestSumFooterLine_FullPrecision is the reported request: rounding a
// float column's min/max down to 6 significant digits (e.g. -999752.66
// shown as -999753) made the footer look like it had lost track of the
// column being floating point at all. sum/avg/min/max must all show at
// full precision, in plain decimal (not exponential), with no rounding —
// the trade-off this reverses (a real KEN_ALL.CSV report where avg's raw
// division tail happened to vary the line's length column-to-column) is
// now accepted rather than worked around: see sumFooterNumber's doc.
func TestSumFooterLine_FullPrecision(t *testing.T) {
	r := sumStats{colType: sumColNumber, sum: 2.60582159e+09, avg: 20875.464362677947, min: -999752.66, max: 999388.55, nonNull: 124827}
	line := sumFooterLine(r)
	for _, want := range []string{"sum:2605821590", "avg:20875.464362677947", "min:-999752.66", "max:999388.55"} {
		if !strings.Contains(line, want) {
			t.Errorf("sumFooterLine() = %q, want it to contain %q (full precision, no rounding)", line, want)
		}
	}
}

// TestFooter_SumContentTruncatesRatherThanDroppingWholeFields covers the
// behavior that replaced sum/avg/min/max/n's old independent priority
// order (sum > min > max > avg > n): rather than dropping whole fields one
// at a time as the terminal narrows, the joined sum line is now truncated
// as plain text via truncateWithHint, so which characters survive is a
// simple function of width, not a per-field priority table — and
// helpMoreHint always survives regardless.
func TestFooter_SumContentTruncatesRatherThanDroppingWholeFields(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}

	// Full width: every field present, in the usual reading order.
	m.width = 80
	footer := footerOf(t, m)
	for _, want := range []string{"sum:6", "avg:3", "min:1", "max:5", "n:2"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer = %q, want %q present at full width", footer, want)
		}
	}

	// Narrow enough to force truncation: sum:6 (at the very front) still
	// survives, but the line as a whole is bounded to width and the hint
	// is still there.
	m.width = 18
	footer = footerOf(t, m)
	if !strings.Contains(footer, "sum:6") {
		t.Errorf("footer = %q, want sum:6 kept at width=18 (it's at the front of the line)", footer)
	}
	if !strings.Contains(footer, helpMoreHint) {
		t.Errorf("footer = %q, want the hint kept even at width=18", footer)
	}
	// stripANSI first: helpMoreHint's faint styling adds escape bytes
	// layout.Width isn't ANSI-aware, so measuring the styled string
	// directly would overcount (the same reason renderFooter styles the
	// hint only after truncateWithHint has already settled the width).
	if plain := stripANSI(footer); layout.Width(plain) > m.width {
		t.Errorf("footer = %q is %d cells wide, want <= %d", footer, layout.Width(plain), m.width)
	}
}

// TestFooter_PositionPinReturnsAfterSumClears confirms the position pin's
// suppression while a sum result is on screen (renderFooter passing
// pin="" to fitFooter — see footerSegments' sumCol branch) is scoped to
// exactly that moment: once toggleSum clears (moving the cursor off the
// summed column, or pressing S again — see handleKey's post-dispatch
// check), the pin goes back to being shown, the same as any other column.
func TestFooter_PositionPinReturnsAfterSumClears(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.width = 30
	m.sumCol = 0
	m.sumResult = sumStats{colType: sumColNumber, sum: 6, avg: 3, min: 1, max: 5, nonNull: 2}
	if footer := footerOf(t, m); strings.Contains(footer, "1/2:1") {
		t.Fatalf("footer = %q, want the position pin dropped while summing", footer)
	}

	m.sumCol = -1 // as if the cursor had just moved off the column
	if footer := footerOf(t, m); !strings.Contains(footer, "1/2:1") {
		t.Errorf("footer = %q, want the position pin back once the sum result is gone", footer)
	}
}

// TestView_SortMarkerShownOnColumnHeader pins where the old footer
// "sort:name asc" segment went when the footer became a single line: the
// sorted column's own header cell, spreadsheet-style. The column's data is
// wider than its label, so the label has padding to absorb the marker and
// survives whole (the padding-less case is covered below).
func TestView_SortMarkerShownOnColumnHeader(t *testing.T) {
	m := newTestModel(t, "name,n\nbbbbbbbb,2\naaaaaaaa,1\n")
	m.col = 0

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	view := m.View().Content
	// The label and marker are rendered via separate Style.Render calls
	// (see renderRow's sortCol branch), so a contiguous "name ▲" substring
	// no longer survives — an ANSI escape now sits between them. Check for
	// the label and the styled marker independently instead.
	if !strings.Contains(view, "name") || !strings.Contains(view, sortMarkerStyle.Render(" ▲")) {
		t.Errorf("View() = %q, want the ascending marker (styled with sortMarkerStyle) on the sorted column's header", view)
	}

	_, cmd = m.handleKey(key("s"))
	runCmd(t, m, cmd)
	view = m.View().Content
	if !strings.Contains(view, "name") || !strings.Contains(view, sortMarkerStyle.Render(" ▼")) {
		t.Errorf("View() = %q, want the descending marker (styled with sortMarkerStyle) after the second press", view)
	}

	m.handleKey(key("s")) // third press: sort off, no async Cmd needed
	view = m.View().Content
	if strings.Contains(view, "▲") || strings.Contains(view, "▼") {
		t.Errorf("View() = %q, want no marker once the sort is cleared", view)
	}
}

// TestView_RepeatedSortKeepsColumnWidthsStable mimics the CDR export
// complaint at miniature scale: with one visible data row, each sort state
// (asc / desc / off) parks a different-width row on screen, and column
// widths re-derived from just the visible rows reflowed the grid three
// different ways forever as "s" cycled. Widths may still grow while the
// first cycle reveals new content (colWidthSeen adapting), but after that
// no amount of pressing "s" may move the layout again.
func TestView_RepeatedSortKeepsColumnWidthsStable(t *testing.T) {
	m := newTestModel(t, "k,v\n2,xx\n3,yyyy\n1,zzzzzzzz\n")
	m.height = 3 // header + one data row + footer
	m.col = 0

	press := func() {
		t.Helper()
		_, cmd := m.handleKey(key("s"))
		if cmd != nil {
			runCmd(t, m, cmd)
		}
		m.View()
	}

	m.View()
	for range 3 { // first cycle: asc, desc, off — may widen columns
		press()
	}
	settled := append([]int(nil), m.colWidthSeen...)
	for i := range 6 { // two more full cycles: every state already seen
		press()
		if !reflect.DeepEqual(m.colWidthSeen, settled) {
			t.Fatalf("column widths moved on sort press %d of a later cycle: %v -> %v", i+4, settled, m.colWidthSeen)
		}
	}
}

// TestView_ColumnsDoNotShrinkWhenNarrowRowsScrollIn pins the same
// monotonicity for plain scrolling, which re-samples visible rows exactly
// the way sorting does.
func TestView_ColumnsDoNotShrinkWhenNarrowRowsScrollIn(t *testing.T) {
	m := newTestModel(t, "k,v\n1,zzzzzzzz\n2,xx\n")
	m.height = 3 // one visible data row: the wide one
	m.View()
	wide := append([]int(nil), m.colWidthSeen...)

	m.handleKey(key("j")) // scroll: now only the narrow row is visible
	m.View()
	if !reflect.DeepEqual(m.colWidthSeen, wide) {
		t.Errorf("column widths = %v, want %v retained after the wide row scrolled out", m.colWidthSeen, wide)
	}
}

// TestView_SortMarkerDoesNotChangeColumnWidths pins that toggling a sort
// never reflows the grid: the marker is carved out of the header label's
// already-allocated width, not added on top of it — an earlier version
// widened the sorted column by the marker's two cells, jolting every
// column to its right sideways on each press of "s". The data is already
// in ascending order, so the sort changes nothing except the header, and
// any movement in the data row is a width change.
// TestView_SortMarkerColorIndependentOfColumnColor sorts a column whose
// assigned headerColorStyles hue is not the marker's own bright-cyan, and
// checks the marker still renders via sortMarkerStyle rather than
// inheriting that column's hue.
func TestView_SortMarkerColorIndependentOfColumnColor(t *testing.T) {
	m := newTestModel(t, "name,n\nbbbbbbbb,2\naaaaaaaa,1\n")
	m.col = 0

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	view := m.View().Content
	if !strings.Contains(view, sortMarkerStyle.Render(" ▲")) {
		t.Errorf("View() = %q, want the marker styled with sortMarkerStyle regardless of the column's own hue", view)
	}
}

// TestView_SortMarkerRespectsColorFlag mirrors
// TestView_ColumnColorCanBeDisabled: with -color off, the marker is a
// cosmetic accent on top of column-identity coloring, so it falls back to
// plain bold (headerStyle) rather than sortMarkerStyle.
func TestView_SortMarkerRespectsColorFlag(t *testing.T) {
	f := openTestFile(t, "name,n\nbbbbbbbb,2\naaaaaaaa,1\n")
	m := New("test.csv", "test.csv", f, false, false, false, false)
	m.width, m.height = 80, 10
	m.col = 0

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	view := m.View().Content
	if strings.Contains(view, sortMarkerStyle.Render(" ▲")) {
		t.Errorf("View() = %q, want no sortMarkerStyle accent with -color off", view)
	}
	if !strings.Contains(view, headerStyle.Render(" ▲")) {
		t.Errorf("View() = %q, want the marker plain-bold (headerStyle) with -color off", view)
	}
}

func TestView_SortMarkerDoesNotChangeColumnWidths(t *testing.T) {
	m := newTestModel(t, "name,n\na,1\nb,2\n")
	m.col = 0
	before := strings.Split(m.View().Content, "\n")[1]

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	after := strings.Split(m.View().Content, "\n")[1]

	if before != after {
		t.Errorf("data row reflowed when sort was toggled:\nbefore %q\nafter  %q", before, after)
	}
	// The marker itself must still be there, carved out of the label: with
	// no padding to spare ("name" is exactly the column's width), the label
	// gives up its tail instead.
	header, _, _ := strings.Cut(m.View().Content, "\n")
	if !strings.Contains(header, "▲") {
		t.Errorf("header = %q, want the marker present within the unchanged column width", header)
	}
	if strings.Contains(header, "name") {
		t.Errorf("header = %q, want the label shortened to make room — column width may not grow", header)
	}
}

// TestView_SortMarkerDoesNotBlankShortHeader guards against a header short
// enough to fit its column on its own (here "id", 2 cells wide in a 3-cell
// column sized by a 3-digit data value) losing every character once the
// full 2-cell marker's width is carved out of that column: only 1 cell
// would be left for the label, too little even for one real character plus
// Truncate's own ellipsis, so the label used to collapse to a bare "…" that
// hid "id" entirely. It should fall back to the 1-cell compactMarker
// instead (still visible via sortMarkerStyle), which leaves just enough
// room to keep "id" whole — so both the label and the marker survive
// together, neither sacrificed for the other.
func TestView_SortMarkerDoesNotBlankShortHeader(t *testing.T) {
	m := newTestModel(t, "id,x\n1,a\n2,a\n100,a\n")
	m.col = 0

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)

	view := m.View().Content
	header, _, _ := strings.Cut(view, "\n")
	if !strings.Contains(header, "id") {
		t.Errorf("header = %q, want the short label \"id\" still visible instead of a bare ellipsis", header)
	}
	if !strings.Contains(view, sortMarkerStyle.Render("▲")) {
		t.Errorf("View() = %q, want the compact marker (styled with sortMarkerStyle) alongside the whole label", view)
	}
}

// TestView_SortMarkerSurvivesUnfittableLabel pins the "the marker wins"
// rule for a column too narrow to hold both: "id" is exactly as wide as its
// column (2 cells — the data is a single digit), so no marker width leaves
// room for even one real label character. The marker is the only sortedness
// indicator there is (the footer's old "sort:<name> asc" segment was dropped
// in favour of it), so the label gives way and the marker stays. Dropping
// the marker instead — as an earlier attempt at this narrow case did — made
// ascending, descending and unsorted all render identically, with the rows
// silently reordering underneath.
func TestView_SortMarkerSurvivesUnfittableLabel(t *testing.T) {
	m := newTestModel(t, "id,x\n1,a\n2,a\n")
	m.col = 0

	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if header, _, _ := strings.Cut(m.View().Content, "\n"); !strings.Contains(header, "▲") {
		t.Errorf("header = %q, want the ascending marker kept even where the label cannot fit beside it", header)
	}

	_, cmd = m.handleKey(key("s"))
	runCmd(t, m, cmd)
	if header, _, _ := strings.Cut(m.View().Content, "\n"); !strings.Contains(header, "▼") {
		t.Errorf("header = %q, want descending distinguishable from ascending at the same width", header)
	}
}

// TestView_SortMarkerKeepsHeaderRowAligned pins the marker inside its
// column's allocated width: when layout.Allocate cuts the sorted column down
// to MinWidth, a 2-cell marker written into that 1-cell slot made the header
// line one display cell longer than every data line, so the column
// separators (and, with -border, the ┌┬┐/├┼┤ rules) no longer lined up.
func TestView_SortMarkerKeepsHeaderRowAligned(t *testing.T) {
	m := newTestModel(t, "abcdefgh,zzzz\n1,2\n3,4\n")
	m.width = 1 // narrow enough that Allocate shrinks the sorted column to MinWidth
	m.sortCol, m.sortDir = 0, sortview.Asc

	lines := strings.Split(stripANSI(m.View().Content), "\n")
	header, data := lines[0], lines[1]
	if layout.Width(header) != layout.Width(data) {
		t.Errorf("header %q (%d cells) and data row %q (%d cells) differ in width; the marker must fit the column, not widen it",
			header, layout.Width(header), data, layout.Width(data))
	}
}

// TestView_SortMarkerTruncationKeepsRealCharacter covers the label that has
// to be cut to make room: carving out the 2-cell full marker left too little
// for anything but Truncate's own ellipsis, so a sorted narrow column showed
// "… ▲" with the column's name entirely gone. The 1-cell compact marker is
// the truncation base instead — the label/marker gap is a luxury only
// affordable when the whole label fits.
func TestView_SortMarkerTruncationKeepsRealCharacter(t *testing.T) {
	m := newTestModel(t, "abcdefgh,zzzz\n1,2\n3,4\n")
	m.width = 3
	m.sortCol, m.sortDir = 0, sortview.Asc

	header, _, _ := strings.Cut(stripANSI(m.View().Content), "\n")
	if !strings.Contains(header, "a") {
		t.Errorf("header = %q, want a real character of \"abcdefgh\" kept beside the marker, not a bare ellipsis", header)
	}
}

// TestView_SortMarkerSurvivesMaxWidthHeader guards the marker against a
// header label already at maxColWidth: prepareRow bounds labels to exactly
// that cap, so appending the marker without re-truncating would leave it to
// be cut off by the column's own width cap.
func TestView_SortMarkerSurvivesMaxWidthHeader(t *testing.T) {
	m := newTestModel(t, strings.Repeat("h", 200)+",b\n1,2\n3,4\n")
	m.width = 200
	m.sortCol, m.sortDir = 0, sortview.Asc
	if view := m.View().Content; !strings.Contains(view, "▲") {
		t.Errorf("View() = %q, want the sort marker visible on a maxColWidth-wide header", view)
	}
}

// TestFooter_ShowsUnsavedSegmentWhenDirty covers the vim-style "[+]" that
// unsaved edits append to the file name segment (see footerSegments) —
// folded into the name now that the footer shows one again, rather than a
// separate "unsaved edits" segment.
func TestFooter_ShowsUnsavedSegmentWhenDirty(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.dirty = true
	if footer := footerOf(t, m); !strings.Contains(footer, "test.csv [+]") {
		t.Errorf("footer = %q, want the file name marked with a trailing [+] while edits are unsaved", footer)
	}
}

func TestFooter_NoUnsavedSegmentWhenClean(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	if footer := footerOf(t, m); strings.Contains(footer, "[+]") {
		t.Errorf("footer = %q, want no [+] marker without unsaved edits", footer)
	}
}

// TestFooter_ShowsFilenameWhenItFits pins the reversal of the old "never
// show a file name" decision: a short name fits whole, and a path longer
// than footerNameWidth is front-truncated ("…tail") rather than dropped or
// end-truncated, so the identifying file name at the end always survives.
func TestFooter_ShowsFilenameWhenItFits(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	if footer := footerOf(t, m); !strings.Contains(footer, "test.csv") {
		t.Errorf("footer = %q, want the short file name shown", footer)
	}

	long := newTestModelNamed(t, longTestPath, "a,b\n1,2\n")
	footer := footerOf(t, long)
	if !strings.Contains(footer, "sales.csv") {
		t.Errorf("footer = %q, want the file name's tail (%q) kept", footer, "sales.csv")
	}
	if strings.Contains(footer, longTestPath) {
		t.Errorf("footer = %q, want the long path front-truncated, not shown whole", footer)
	}
	if !strings.Contains(footer, "…") {
		t.Errorf("footer = %q, want a leading ellipsis marking the front-truncation", footer)
	}
}

// TestFooter_DirtyMarkerSurvivesFrontTruncation guards the append-after-
// truncate ordering in footerSegments: a long, dirty path must still end in
// "...name [+]", never have the "[+]" itself caught up in the
// front-truncation (e.g. "...nam [+]…" or "...name… [+]").
func TestFooter_DirtyMarkerSurvivesFrontTruncation(t *testing.T) {
	m := newTestModelNamed(t, longTestPath, "a,b\n1,2\n")
	m.dirty = true
	footer := footerOf(t, m)
	if !strings.Contains(footer, "sales.csv [+]") {
		t.Errorf("footer = %q, want the [+] marker directly after the untruncated file name tail", footer)
	}
}

// TestFooter_NameSegmentDropsWholeAtExtremeWidth covers the floor below
// which even fitFooter's shrink path (see TestFooter_ShrinksFileNameInsteadOfDroppingIt)
// gives up: at width 6 there's already negative budget left for the name
// once the bare pin itself is accounted for, so shrink has nothing to work
// with and the segment is dropped whole, same as any other.
func TestFooter_NameSegmentDropsWholeAtExtremeWidth(t *testing.T) {
	m := newTestModelNamed(t, longTestPath, "a,b\n1,2\n")
	m.dirty = true
	m.width = 9 // room for little beyond the bare position pin ("1/1:1 A2")
	footer := footerOf(t, m)
	if strings.Contains(footer, "sales.csv") || strings.Contains(footer, "…") || strings.Contains(footer, "[+]") {
		t.Errorf("footer = %q, want the whole name segment dropped, not partially shown", footer)
	}
}

// csvWithRows builds a header plus n numbered data rows, for tests that
// need a specific total row count relative to the viewport height.
func csvWithRows(n int) string {
	var b strings.Builder
	b.WriteString("a,b\n")
	for i := range n {
		fmt.Fprintf(&b, "%d,%d\n", i, i)
	}
	return b.String()
}

// TestFooterPositionSuffix_Unindexed covers footerPositionSuffix's own
// suppression rule: no percentage/Top/Bot/All while the background index
// hasn't finished, since the denominator (total rows) isn't final yet.
func TestFooterPositionSuffix_Unindexed(t *testing.T) {
	m, _ := newGrowingTestModel(t, csvWithRows(20))
	if got := m.footerPositionSuffix(); got != "" {
		t.Errorf("footerPositionSuffix() = %q, want empty while unindexed", got)
	}
}

// TestFooterPositionSuffix_All covers vim's own ordering: a file that fits
// entirely within one screen reports "All", even for a cursor on row 0 or
// the last row (where it might otherwise read "Top"/"Bot") — there's no
// scrolling possible at all, so nothing that percentage/Top/Bot would ever
// distinguish is actually true here.
func TestFooterPositionSuffix_All(t *testing.T) {
	m := newTestModel(t, csvWithRows(3)) // visibleDataRows()=8 at height=10
	for _, row := range []int{0, m.maxRow()} {
		m.row = row
		if got := m.footerPositionSuffix(); got != "All" {
			t.Errorf("row=%d: footerPositionSuffix() = %q, want %q", row, got, "All")
		}
	}
}

// TestFooterPositionSuffix_AllBoundary pins the All/Top/Bot decision point:
// exactly as many rows as fit the viewport still reads "All", matching vim
// (no scrolling is possible at that size either).
func TestFooterPositionSuffix_AllBoundary(t *testing.T) {
	m := newTestModel(t, csvWithRows(8)) // == visibleDataRows() at height=10
	if got := m.footerPositionSuffix(); got != "All" {
		t.Errorf("footerPositionSuffix() = %q, want %q at the All/Top boundary", got, "All")
	}
}

func TestFooterPositionSuffix_TopAndBot(t *testing.T) {
	m := newTestModel(t, csvWithRows(20))
	m.row = 0
	if got := m.footerPositionSuffix(); got != "Top" {
		t.Errorf("row=0: footerPositionSuffix() = %q, want %q", got, "Top")
	}
	m.row = m.maxRow()
	if got := m.footerPositionSuffix(); got != "Bot" {
		t.Errorf("row=maxRow: footerPositionSuffix() = %q, want %q", got, "Bot")
	}
}

func TestFooterPositionSuffix_MidFilePercentage(t *testing.T) {
	m := newTestModel(t, csvWithRows(20))
	m.row = 10 // 10*100/20 = 50%
	if got := m.footerPositionSuffix(); got != "50%" {
		t.Errorf("footerPositionSuffix() = %q, want %q", got, "50%")
	}
}

// TestFitFooter_DropsPinSuffixBeforeCore confirms fitFooter's own two-tier
// pin handling: at a width that fits the bare "<row>/<rows>:<col>" pin but
// not core+suffix together, the suffix is the one that gives way — the
// core itself is never at risk of fitFooter's own last-resort truncation
// mangling it. This is the direct regression test for the design mistake
// prioPinSuffix's doc describes: an earlier version decided core+suffix
// outside fitFooter's drop loop entirely, which let the suffix outrank
// real segments (like the file name) instead of competing fairly.
func TestFitFooter_DropsPinSuffixBeforeCore(t *testing.T) {
	core, suffix := "11/20:1", "50%"

	// footerGap is reserved whenever the pin is shown, even with no other
	// segments (see fitFooter's budget calc) — width has to account for it
	// on top of the pin's own text in both cases below.
	if got := fitFooter(nil, core, suffix, "", prioPin, prioPinSuffix, prioHelp, len(core)+1+len(suffix)+footerGap); !strings.HasSuffix(got, core+" "+suffix) {
		t.Errorf("fitFooter() = %q, want it to end in core+suffix when there's exactly enough room", got)
	}
	got := fitFooter(nil, core, suffix, "", prioPin, prioPinSuffix, prioHelp, len(core)+footerGap)
	if !strings.HasSuffix(got, core) {
		t.Errorf("fitFooter() = %q, want it to end in the bare core", got)
	}
	if strings.Contains(got, suffix) {
		t.Errorf("fitFooter() = %q, want the suffix dropped when there's only room for the core", got)
	}
}

// TestFitFooter_PinSuffixNeverOutranksASegment is the exact scenario a
// real-terminal capture caught during development: a long file name
// segment (prioName) and a pin suffix both competing for room. The suffix
// must give way first — reviving the file name in the footer was the
// whole point, and the suffix was explicitly meant to be droppable — not
// the other way around, which is what happened when the suffix rode along
// inside the pin's own near-immortal priority instead of competing at its
// own (lower) tier.
func TestFitFooter_PinSuffixNeverOutranksASegment(t *testing.T) {
	segs := []footerSegment{{text: "…very-long-file-name.csv", prio: prioName}}
	core, suffix := "13/30:1", "40%"

	// Just enough room for the segment + core, but not the suffix too.
	width := layout.Width(segs[0].text) + 2 + len(core) + footerGap
	got := fitFooter(segs, core, suffix, "", prioPin, prioPinSuffix, prioHelp, width)

	if !strings.Contains(got, segs[0].text) {
		t.Errorf("fitFooter() = %q, want the file name segment kept", got)
	}
	if strings.Contains(got, suffix) {
		t.Errorf("fitFooter() = %q, want the pin suffix dropped before the file name segment", got)
	}
}

// TestFooter_RealModelKeepsFileNameOverPinSuffix is
// TestFitFooter_PinSuffixNeverOutranksASegment's wiring-level counterpart:
// it drives the actual model (real path, real filename, real cursor state)
// through renderFooter rather than calling fitFooter directly with
// hand-picked priorities. A future regression that re-wires renderFooter to
// pass the wrong priority for pinSuffix (as opposed to fitFooter's own drop
// logic regressing) would slip past the unit-level test alone, since that
// test never exercises renderFooter's call site.
func TestFooter_RealModelKeepsFileNameOverPinSuffix(t *testing.T) {
	path := "/very/deeply/nested/directory/structure/for/testing/purposes/data.csv"
	m := newTestModelNamed(t, path, csvWithRows(30))
	m.row = 12
	m.width = 60

	footer := footerOf(t, m)
	if !strings.Contains(footer, "data.csv") {
		t.Errorf("footer = %q, want the file name kept at width 60", footer)
	}
	if strings.Contains(footer, "%") {
		t.Errorf("footer = %q, want the pin's %% suffix dropped before the file name", footer)
	}
}

// TestFooter_ShrinksFileNameInsteadOfDroppingIt covers a narrow-terminal
// report: below the width where the file name (bounded to footerNameWidth)
// fits alongside even the bare pin, it used to vanish outright — the same
// whole-segment-drop treatment as the delimiter or "[H]", despite prioName
// existing specifically so the name survives everything else. Asked
// directly, the user wanted it to shrink (front-truncate further, same
// "…" convention as its normal overflow) rather than disappear, so
// footerSegment grew a shrink hook (see fitFooter's dropSeg case) that only
// the name segment currently uses.
func TestFooter_ShrinksFileNameInsteadOfDroppingIt(t *testing.T) {
	path := "/very/deeply/nested/directory/structure/for/testing/purposes/data.csv"
	m := newTestModelNamed(t, path, csvWithRows(1))

	// Wide enough for the pin alone but well short of footerNameWidth
	// (40) — the range this bug lived in.
	m.width = len("1/1:1 A2") + footerGap + 10

	footer := footerOf(t, m)
	if !strings.HasSuffix(footer, "1/1:1 A2") {
		t.Fatalf("footer = %q, want the pin core (numeric position plus Excel-style ref) kept", footer)
	}
	if !strings.Contains(footer, "…") {
		t.Errorf("footer = %q, want a shrunk, front-truncated file name fragment instead of no name at all", footer)
	}
}

// TestFooter_PositionSuffixEndToEnd exercises fitFooter's pin-suffix
// handling through the full renderFooter path (not just the unit-level
// TestFitFooter_DropsPinSuffixBeforeCore), confirming a percentage actually
// reaches the rendered footer at generous width, and is the first thing to
// disappear — not the pin's own row/col — once the terminal narrows just
// past fitting both.
func TestFooter_PositionSuffixEndToEnd(t *testing.T) {
	m := newTestModel(t, csvWithRows(20))
	m.row = 10

	m.width = 80
	if footer := footerOf(t, m); !strings.Contains(footer, "11/20:1 A12 50%") {
		t.Errorf("footer = %q, want the percentage suffix alongside the pin (with its Excel-style ref) at generous width", footer)
	}

	m.width = len("11/20:1 A12")
	footer := footerOf(t, m)
	if strings.Contains(footer, "50%") {
		t.Errorf("footer = %q, want the percentage suffix dropped once it no longer fits", footer)
	}
	if !strings.HasSuffix(footer, "11/20:1 A12") {
		t.Errorf("footer = %q, want the bare pin still shown intact", footer)
	}
}

// TestFooter_DropsHelpHintBeforeCursorPosition also pins that the pin's own
// "All" suffix (prioPinSuffix, the lowest tier of all — see its doc) gives
// way even before "[H]" (prioHelp) does: at a width tight enough to lose
// the help hint, the suffix is already long gone.
func TestFooter_DropsHelpHintBeforeCursorPosition(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 20 // room for the name + "d:," + the bare pin, but not "[H]" or " All" too
	footer := footerOf(t, m)
	if strings.Contains(footer, "[H]") {
		t.Errorf("footer = %q, want the help hint given up first at width 20", footer)
	}
	if strings.Contains(footer, "All") {
		t.Errorf("footer = %q, want the pin's suffix already dropped by this width", footer)
	}
	if !strings.HasSuffix(footer, "1/1:1 A2") {
		t.Errorf("footer = %q, want the cursor position's core never dropped", footer)
	}
}

func TestFooter_ShowsHelpHintWhenItFits(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 200
	if footer := footerOf(t, m); !strings.Contains(footer, "[H]") {
		t.Errorf("footer = %q, want the help hint when there's room for it", footer)
	}
}

// TestFooter_HelpHintTrailsThePosition covers a direct request: "[H]"
// belongs at the very right edge of the line, past the cursor position,
// matching where a status line's help/mode indicator conventionally
// sits — not to the left of the pin among name/delimiter the way an
// ordinary footerSegment would render. renderFooter passes it to
// fitFooter as the pin's own trailing part (see fitFooter's doc) rather
// than appending it via footerSegments, specifically so it ends up here.
func TestFooter_HelpHintTrailsThePosition(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 200
	footer := footerOf(t, m)
	if !strings.HasSuffix(footer, "1/1:1 A2 All [H]") {
		t.Errorf("footer = %q, want it to end in the cursor position followed by \"[H]\"", footer)
	}
}
func TestHelp_ShowsFullPath(t *testing.T) {
	m := newTestModelNamed(t, longTestPath, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	if view := m.View().Content; !strings.Contains(view, longTestPath) {
		t.Errorf("help = %q, want the full path the footer had to shorten", view)
	}
}

// TestHelp_WrapsFullPathOnNarrowTerminal pins the point of the help's file
// line: it exists only so the path the footer shortened stays readable, so
// it has to wrap rather than run off the edge and be cut by the terminal.
func TestHelp_WrapsFullPathOnNarrowTerminal(t *testing.T) {
	m := newTestModelNamed(t, longTestPath, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	m.width = 40
	view := m.View().Content
	for line := range strings.SplitSeq(view, "\n") {
		if strings.HasPrefix(line, "file:") && layout.Width(line) > m.width {
			t.Errorf("help's file line is %d cells wide, want <= m.width=%d: %q", layout.Width(line), m.width, line)
		}
	}
	// Wrapping splits it across lines, so the path is only recoverable
	// once the breaks are taken back out.
	if flat := strings.ReplaceAll(view, "\n", ""); !strings.Contains(flat, longTestPath) {
		t.Errorf("help = %q, want the full path recoverable across the wrapped lines", view)
	}
}

func TestHelp_TitleIsBold(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	view := m.View().Content
	want := helpTitleStyle.Render("csvless keybindings (vi/less-style)")
	if !strings.Contains(view, want) {
		t.Errorf("help = %q, want the title styled with helpTitleStyle", view)
	}
}

func TestHelp_SectionHeadersAreBold(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	view := m.View().Content
	for _, title := range []string{"Movement", "Cells", "Search & Filter", "Sort & Sum", "Other"} {
		want := helpSectionStyle.Render(title)
		if !strings.Contains(view, want) {
			t.Errorf("help = %q, want section %q styled with helpSectionStyle", view, title)
		}
	}
}

func TestHelp_KeysAreBold(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	view := m.View().Content
	if !strings.Contains(view, helpKeyStyle.Render("?")) {
		t.Errorf("help = %q, want the %q key styled with helpKeyStyle", view, "?")
	}
}

// TestRenderHelpEntries_AlignsDescriptionsDespiteArrowKeySymbols pins a bug
// caught in a real screenshot: arrow-key symbols (←/→/↑/↓) are 3-byte UTF-8
// runes that each display as a single column, so measuring a key label's
// width with plain len() (byte count) overstates it — under-padding every
// arrow-containing entry by 2 columns relative to a plain-ASCII entry of
// the same displayed width, visibly misaligning the Movement section's
// "move"/"page" description columns. renderHelpEntries must measure with
// layout.Width instead.
func TestRenderHelpEntries_AlignsDescriptionsDespiteArrowKeySymbols(t *testing.T) {
	entries := []HelpEntry{
		{"h / ←", "move left"},
		{"f / C-f / SPACE", "page down"},
	}
	keyWidth := 0
	for _, e := range entries {
		keyWidth = max(keyWidth, layout.Width(e.Keys))
	}
	lines := renderHelpEntries(entries, keyWidth, 80)

	var col int
	for i, line := range lines {
		// Desc is appended verbatim, unstyled, as the line's suffix, so
		// subtracting its own display width from the whole styled line's
		// leaves exactly the display width of the (styled) key label plus
		// its padding — the column the description starts at.
		got := lipgloss.Width(line) - layout.Width(entries[i].Desc)
		if i == 0 {
			col = got
			continue
		}
		if got != col {
			t.Errorf("description column for %q = %d, want %d (same as %q)", entries[i].Keys, got, col, entries[0].Keys)
		}
	}
}

// TestHelp_ListsEveryDocumentedKeybinding guards against the section
// regrouping silently dropping a keybinding: every key AGENTS.md/README.md
// document must still appear somewhere on this screen.
// TestHelp_ListsEveryDocumentedKeybinding guards against the section
// regrouping silently dropping a keybinding. Checks the exact
// helpKeyStyle.Render(key) form, not a loose substring: several of these
// keys ("y", "s", "S", "q") are single characters that would otherwise
// coincidentally match ordinary prose elsewhere on the screen (e.g. "y" in
// "copy", "s" in nearly any word) and pass even if the real entry were
// deleted.
func TestHelp_ListsEveryDocumentedKeybinding(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	view := m.View().Content
	for _, key := range []string{
		"h / ←", "l / →", "j / ↓ / CR", "k / ↑", "f / C-f / SPACE", "b / C-b",
		"d / C-d", "u / C-u", "g / < / gg", "G / >", "<n>G", "gt / gT / :n / :p", "0 / $",
		"V", "v", "w", "y", "p", "s", "/", "?", "n / N", "&", "S", "C-z", "q", "H",
	} {
		if want := helpKeyStyle.Render(key); !strings.Contains(view, want) {
			t.Errorf("help = %q, want it to still list keybinding %q", view, key)
		}
	}
}

// TestHelp_StaysWithinReasonableLineCount is a regression guard, not a
// product requirement: the section-grouped layout runs to ~42 lines
// (already more than an 80x24 terminal holds, same as the flat list this
// replaced), so this only catches something like a duplicated section
// creeping in, not "must fit one screen."
func TestHelp_StaysWithinReasonableLineCount(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.width = 80
	if n, limit := len(m.helpLines()), 46; n > limit {
		t.Errorf("help is %d lines, want <= %d", n, limit)
	}
}

func TestColumnName_SanitizesEmbeddedNewline(t *testing.T) {
	m := newTestModel(t, multiLineHeaderCSV)
	if got := m.columnName(0); got != "a b" {
		t.Errorf("columnName(0) = %q, want %q — an embedded newline would add a line to a fixed-height screen", got, "a b")
	}
}

func TestColumnName_CapsLongHeader(t *testing.T) {
	m := newTestModel(t, strings.Repeat("h", 200)+",b\n1,2\n")
	if got := layout.Width(m.columnName(0)); got > maxColWidth {
		t.Errorf("columnName(0) is %d cells wide, want <= maxColWidth=%d", got, maxColWidth)
	}
}

// TestView_ComposesVoicedHalfwidthKana pins the display-only workaround for
// the upstream renderer width bug (AGENTS.md's known limitation): halfwidth
// kana + voiced mark pairs are shown precomposed (ｶﾞ→ガ) so bubbletea's
// grapheme-based diff cursor math can't drift, while the underlying data —
// what search matches, what y copies — keeps the file's real bytes.
func TestView_ComposesVoicedHalfwidthKana(t *testing.T) {
	m := newTestModel(t, "name,addr\nfoo,ｽｶﾞｻﾄ\nbar,ｻｯﾎﾟﾛ\n")

	view := m.View().Content
	if !strings.Contains(view, "ｽガｻﾄ") {
		t.Errorf("View should show the precomposed ｽガｻﾄ, got:\n%s", view)
	}
	if strings.Contains(view, "ｽｶﾞｻﾄ") {
		t.Errorf("View should not show the raw halfwidth pair ｽｶﾞｻﾄ:\n%s", view)
	}
	// ｻｯﾎﾟﾛ composes its ﾎﾟ but keeps its bare halfwidth kana untouched.
	if !strings.Contains(view, "ｻｯポﾛ") {
		t.Errorf("View should show ｻｯポﾛ (only the pair composed), got:\n%s", view)
	}
}

func TestSearch_MatchesRawHalfwidthKana(t *testing.T) {
	// The display shows ガ, but the file holds ｶ+ﾞ — a search for what's
	// actually in the data must keep working.
	m := newTestModel(t, "name,addr\nfoo,ｽｶﾞｻﾄ\nbar,ｻｯﾎﾟﾛ\n")
	searchFor(t, m, "ｽｶﾞｻﾄ")
	if m.row != 0 || m.col != 1 {
		t.Errorf("cursor = (%d,%d), want (0,1) — raw halfwidth search must match", m.row, m.col)
	}
}

func TestCopyCell_KeepsRawHalfwidthKana(t *testing.T) {
	m := newTestModel(t, "name,addr\nfoo,ｽｶﾞｻﾄ\n")
	m.row, m.col = 0, 1

	var wrote string
	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error {
		wrote = text
		return nil
	}
	defer func() { clipboardWrite = old }()

	pressClipboardKey(t, m, "y")
	if wrote != "ｽｶﾞｻﾄ" {
		t.Errorf("clipboard got %q, want the file's raw ｽｶﾞｻﾄ", wrote)
	}
}

func TestUndoCell_RestoresOriginalValue(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 0
	m.overlay.Set(0, 0, "edited")
	m.invalidateRow(0)
	if v, _ := m.cellValue(0, 0); v != "edited" {
		t.Fatalf("precondition: cellValue = %q, want %q", v, "edited")
	}

	m.handleKey(key("U"))

	if v, _ := m.cellValue(0, 0); v != "1" {
		t.Errorf("after U, cellValue = %q, want the file's original %q", v, "1")
	}
	if m.overlay.Len() != 0 {
		t.Errorf("overlay still holds %d edit(s) after undo, want 0", m.overlay.Len())
	}
}

func TestUndoCell_OnlyAffectsTheCurrentCell(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.overlay.Set(0, 0, "x")
	m.overlay.Set(0, 1, "y")
	m.overlay.Set(1, 0, "z")

	m.row, m.col = 0, 0
	m.handleKey(key("U"))

	if _, ok := m.overlay.Get(0, 0); ok {
		t.Error("the current cell's edit should have been dropped")
	}
	if v, ok := m.overlay.Get(0, 1); !ok || v != "y" {
		t.Errorf("edit in another column was disturbed: %q, %v", v, ok)
	}
	if v, ok := m.overlay.Get(1, 0); !ok || v != "z" {
		t.Errorf("edit in another row was disturbed: %q, %v", v, ok)
	}
}

func TestUndoCell_NoEditReportsNothingToUndo(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 0

	if cmd := m.undoCell(); cmd != nil {
		t.Error("undoing an unedited cell should not trigger a save")
	}
	if !strings.Contains(m.statusMsg, "no edit to undo") {
		t.Errorf("statusMsg = %q, want it to say there was nothing to undo", m.statusMsg)
	}
}

// TestUndoCell_AutosavesLikeAnEdit pins that undo writes through to disk on a
// real file, the same as the edit paths do: an autosaved edit that couldn't be
// autosaved away would leave the screen and the file disagreeing.
func TestUndoCell_AutosavesLikeAnEdit(t *testing.T) {
	path, m := newTestModelAt(t, "out.csv", "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 0

	m.overlay.Set(0, 0, "edited")
	m.invalidateRow(0)
	runCmd(t, m, m.startSave(path))
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "edited") {
		t.Fatalf("precondition: file should hold the edit, got %q", got)
	}

	cmd := m.undoCell()
	if cmd == nil {
		t.Fatal("undo on a file-backed session should autosave")
	}
	runCmd(t, m, cmd)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "a,b\n1,2\n3,4\n" {
		t.Errorf("file after undo = %q, want the original content back", got)
	}
}

func TestView_UnderlinesEditedCell(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	// Row 1 ("3,4") so the marked cell is neither the header nor the cursor
	// row, isolating the edit underline from cursorEditedStyle.
	m.overlay.Set(1, 0, "edited")
	m.invalidateRow(1)

	view := m.View().Content
	if !strings.Contains(view, ansiUnderline) {
		t.Errorf("View() should underline an edited cell, got:\n%q", view)
	}
}

func TestView_NoUnderlineWithoutEdits(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")

	view := m.View().Content
	if strings.Contains(view, ansiUnderline) {
		t.Errorf("View() should not underline anything with no edits, got:\n%q", view)
	}
}

// TestView_CursorOnEditedCellKeepsBothMarkers guards the one place the edit
// underline and the cursor's reverse video have to coexist: the cursor branch
// renders through lipgloss, so it can't pick up the raw ansiUnderline escape
// the other branches emit and needs its own combined style.
func TestView_CursorOnEditedCellKeepsBothMarkers(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n3,4\n")
	m.row, m.col = 0, 0
	m.overlay.Set(0, 0, "edited")
	m.invalidateRow(0)

	view := m.View().Content
	if !strings.Contains(view, cursorEditedStyle.Render("edited")) {
		t.Errorf("cursor on an edited cell should keep both reverse video and the underline, got:\n%q", view)
	}
}

// TestUndoCell_UsesDisplayToDataRowMapping pins that undo resolves the cursor
// through the active sort/filter order, like every other cell operation. With
// a sort on, the row under the cursor is not the row at the same index in the
// file, and undoing the wrong one would silently revert an unrelated cell.
func TestUndoCell_UsesDisplayToDataRowMapping(t *testing.T) {
	m := newTestModel(t, "name,n\nb,2\na,3\nc,1\n")
	m.col = 1
	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)

	// Ascending by "n": display row 0 is data row 2 ("c,1").
	if got := m.dataRow(0); got != 2 {
		t.Fatalf("precondition: dataRow(0) = %d, want 2", got)
	}
	m.overlay.Set(2, 1, "99")   // the cell actually shown at display row 0
	m.overlay.Set(0, 1, "keep") // data row 0, shown elsewhere
	m.row, m.col = 0, 1

	m.handleKey(key("U"))

	if m.overlay.Has(2, 1) {
		t.Error("U should have undone the edit on data row 2, the row under the cursor")
	}
	if !m.overlay.Has(0, 1) {
		t.Error("U must not touch data row 0, which is not under the cursor")
	}
}

// TestView_UnderlineFollowsSortedOrder is the render-side counterpart: the
// underline has to land on the screen line the edited row is actually drawn
// on, not the line matching its file position.
func TestView_UnderlineFollowsSortedOrder(t *testing.T) {
	m := newTestModel(t, "name,n\nb,2\na,3\nc,1\n")
	m.col = 1
	_, cmd := m.handleKey(key("s"))
	runCmd(t, m, cmd)

	// Data row 2 ("c,1") sorts to the top, so its edit belongs on the first
	// data line. Cursor is at display row 0 too, so park it elsewhere to keep
	// cursorEditedStyle out of the comparison.
	m.overlay.Set(2, 1, "99")
	m.invalidateRow(2)
	m.row = 2

	lines := strings.Split(m.View().Content, "\n")
	if !strings.Contains(lines[1], ansiUnderline) {
		t.Errorf("first data line should carry the edit underline, got:\n%q", lines[1])
	}
	if strings.Contains(lines[2], ansiUnderline) {
		t.Errorf("second data line holds no edit and should not be underlined, got:\n%q", lines[2])
	}
}

// TestStartSave_WhileFilteredKeepsEveryRow covers saving while "&" has
// narrowed the rows on screen, either by editing (autosave) or with "w".
// The save wrote as many rows as the filter showed instead of as many as
// the file has, so a four-line file filtered down to one match was cut to
// its first line: every row after it was gone from disk, the edit with
// them, and the save still reported success.
func TestStartSave_WhileFilteredKeepsEveryRow(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "name\nfirst\nkeep\nlast\n")
	m.indexingDone = true
	m.Update(m.startFilterScan("keep", false, nil)())
	if m.dataRowCount() != 1 {
		t.Fatalf("precondition: filter shows %d rows, want 1", m.dataRowCount())
	}

	_, cmd := m.Update(editorFinishedMsg{row: 1, col: 0, original: "keep", value: "changed"})
	runCmd(t, m, cmd)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "name\nfirst\nchanged\nlast\n"; string(got) != want {
		t.Errorf("file after save = %q, want %q", got, want)
	}
}

// TestStartSave_WritesEditsAsOfStart covers editing while a save runs in
// the background (autosave after one edit, then p or U right away). The
// save read the live overlay, which the UI goroutine was still writing:
// an unsynchronized map read and write at once, which the Go runtime can
// abort the whole program for. It now writes a copy taken when it starts.
func TestStartSave_WritesEditsAsOfStart(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\nb\n")
	m.overlay.Set(0, 0, "A")
	save := m.startSave(path)

	done := make(chan tea.Msg)
	go func() { done <- save() }()
	for range 100 {
		m.overlay.Set(1, 0, "B") // races with the save under -race unless it copied
	}
	<-done

	got, _ := os.ReadFile(path)
	if want := "h\nA\nb\n"; string(got) != want {
		t.Errorf("file = %q, want %q (the edits when the save started)", got, want)
	}
}

// TestUpdate_SaveResultKeepsLaterEditsDirty covers a save that finishes
// after another edit was made: the file holds the edits as of the save's
// start, so the later edit is still unsaved and quitting must still ask.
func TestUpdate_SaveResultKeepsLaterEditsDirty(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\nb\n")
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	save := m.startSave(path)
	m.overlay.Set(1, 0, "B")

	m.Update(save())
	if !m.dirty {
		t.Error("dirty cleared although the edit made after the save started was not saved")
	}
}

// TestPreparedRow_ShowsEditPastShortRow covers the same ragged row on
// screen: the edit to a cell the row doesn't have was not shown either.
func TestPreparedRow_ShowsEditPastShortRow(t *testing.T) {
	m := newTestModel(t, "a,b,c\n1\n")
	m.overlay.Set(0, 2, "z")

	fields, err := m.preparedFields(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) < 3 || fields[2] != "z" {
		t.Errorf("preparedRow(0) = %q, want the edit in column 3", fields)
	}
}

// TestUndoCell_OnlyUnsavedEditUndoneIsNotDirty covers U on the one edit
// made before indexing finished (so nothing was autosaved): the file and
// the screen agree again, yet q still asked about "0 unsaved edit(s)".
func TestUndoCell_OnlyUnsavedEditUndoneIsNotDirty(t *testing.T) {
	m := newTestModel(t, "h\na\n")
	m.savePath = "" // as before indexing finishes: no autosave
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "Z"})
	m.undoCell()

	if m.anyDirty() {
		t.Error("still dirty after undoing the only edit")
	}
}

// TestUndoCell_SavedEditUndoneIsDirty is the other side: once an edit was
// saved, U restores the screen but the file still holds the edit, so it
// is unsaved until the next save.
func TestUndoCell_SavedEditUndoneIsDirty(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	m.overlay.Set(0, 0, "Z")
	m.dirty = true
	m.Update(m.startSave(path)())
	m.savePath = "" // keep U from autosaving

	m.undoCell()
	if !m.anyDirty() {
		t.Error("not dirty after undoing an edit the file still holds")
	}
}

// TestTotalUnsavedEdits_CountsOnlyUnsaved covers the quit prompt's count
// after a save: it counted every edit in the session, saved or not.
func TestTotalUnsavedEdits_CountsOnlyUnsaved(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\nb\nc\n")
	m.overlay.Set(0, 0, "A")
	m.overlay.Set(1, 0, "B")
	m.Update(m.startSave(path)())
	m.overlay.Set(2, 0, "C")
	m.dirty = true

	if got := m.totalUnsavedEdits(); got != 1 {
		t.Errorf("totalUnsavedEdits() = %d, want 1", got)
	}
}

// TestScans_SeeEditedValues covers sort, filter, search and profile after
// an edit: each read the file's original values, so a column showing 9
// and 2 sorted as 1 and 2, "&9" didn't keep the edited row, "/9" didn't
// find it, and the profile summed the old value. The file a save writes
// doesn't help either: the session keeps reading the file it opened.
func TestScans_SeeEditedValues(t *testing.T) {
	newModel := func(t *testing.T) *Model {
		m := newTestModel(t, "h\n1\n2\n")
		m.indexingDone = true
		m.overlay.Set(0, 0, "9") // shows 9, 2
		return m
	}

	t.Run("sort", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.toggleSort()())
		if got := m.order.sort; len(got) != 2 || got[0] != 1 || got[1] != 0 {
			t.Errorf("ascending order = %v, want [1 0] (2 before 9)", got)
		}
	})
	t.Run("filter", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.startFilterScan("9", false, nil)())
		if got := m.order.filter; len(got) != 1 || got[0] != 0 {
			t.Errorf("&9 kept %v, want [0]", got)
		}
		m.Update(m.startFilterScan("1", false, nil)())
		if got := m.order.filter; len(got) != 0 {
			t.Errorf("&1 kept %v, want none (the 1 was edited away)", got)
		}
	})
	t.Run("extended filter", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.startFilterScan(">5", true, nil)())
		if got := m.order.filter; len(got) != 1 || got[0] != 0 {
			t.Errorf("&/>5 kept %v, want [0]", got)
		}
	})
	t.Run("search", func(t *testing.T) {
		m := newModel(t)
		m.row = 1
		m.Update(m.startSearch(regexp.MustCompile("9"), "9", true)())
		if m.row != 0 {
			t.Errorf("/9 landed on row %d, want 0", m.row)
		}

		m = newModel(t)
		m.row = 1
		m.Update(m.startSearch(regexp.MustCompile("1"), "1", true)())
		if m.row != 1 || !strings.Contains(m.statusMsg, "pattern not found") {
			t.Errorf("/1 landed on row %d with status %q, want row 1 and not found (the 1 was edited away)", m.row, m.statusMsg)
		}
	})
	t.Run("profile", func(t *testing.T) {
		m := newModel(t)
		m.Update(m.toggleSum()())
		if m.sumResult.sum != 11 {
			t.Errorf("sum = %v, want 11", m.sumResult.sum)
		}
	})
}

// TestUpdate_EditsBeforeIndexingAreSavedWhenItFinishes covers an edit made
// while a large file is still indexing. Autosave skips it then (a save
// would miss rows not read yet), and nothing saved it once indexing
// finished: the edit stayed only in memory until another edit or "w",
// unlike every other edit to a CSV file.
func TestUpdate_EditsBeforeIndexingAreSavedWhenItFinishes(t *testing.T) {
	m, finishIndexing := newIndexingTestModel(t, "h\na\n")
	if _, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "A"}); cmd != nil {
		t.Fatal("autosaved before indexing finished")
	}

	finishIndexing()
	_, cmd := m.Update(tickMsg(time.Now()))
	if cmd == nil {
		t.Fatal("no save started when indexing finished")
	}
	runCmd(t, m, cmd)

	if got, _ := os.ReadFile(m.savePath); string(got) != "h\nA\n" {
		t.Errorf("file = %q, want %q", got, "h\nA\n")
	}
	if m.dirty {
		t.Error("still dirty after the save")
	}
	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil {
		t.Error("another tick started another save")
	}
}

// TestUpdate_IndexingFinishedDuringQuitPromptHoldsTheSave covers indexing
// finishing while "q" is asking about unsaved edits. The save of edits made
// while indexing started anyway, so answering "y" (quit without saving)
// left them written to the file. The save now waits for the answer: "y"
// writes nothing, and cancelling back to the grid runs it as it would have.
// Pressing "q" again while that save is still writing waits for it instead
// of asking, so a "y" then can't race the write either.
func TestUpdate_IndexingFinishedDuringQuitPromptHoldsTheSave(t *testing.T) {
	setup := func(t *testing.T) (string, *Model) {
		t.Helper()
		m, finishIndexing := newIndexingTestModel(t, "h\na\n")
		if _, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "A"}); cmd != nil {
			t.Fatal("autosaved before indexing finished")
		}
		m.handleKey(key("q"))
		if m.mode != modeConfirmQuit {
			t.Fatalf("mode = %v after q, want modeConfirmQuit", m.mode)
		}
		finishIndexing()
		if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil {
			runCmd(t, m, cmd)
		}
		if got, _ := os.ReadFile(m.savePath); string(got) != "h\na\n" {
			t.Fatalf("file = %q while the quit prompt was open, want it untouched", got)
		}
		return m.savePath, m
	}

	t.Run("y quits without writing", func(t *testing.T) {
		path, m := setup(t)
		if _, cmd := m.handleKey(key("y")); cmd == nil {
			t.Fatal("y did not quit")
		}
		if got, _ := os.ReadFile(path); string(got) != "h\na\n" {
			t.Errorf("file = %q after y, want it untouched", got)
		}
	})
	t.Run("cancel runs the held save", func(t *testing.T) {
		path, m := setup(t)
		_, cmd := m.handleKey(key("n"))
		if m.mode != modeNormal {
			t.Fatalf("mode = %v after cancel, want normal", m.mode)
		}
		runCmd(t, m, cmd)
		if got, _ := os.ReadFile(path); string(got) != "h\nA\n" {
			t.Errorf("file = %q after cancel, want %q", got, "h\nA\n")
		}
	})
	t.Run("q while the released save writes waits for it", func(t *testing.T) {
		path, m := setup(t)
		_, save := m.handleKey(key("n"))
		if save == nil {
			t.Fatal("cancel did not start the held save")
		}
		m.handleKey(key("q"))
		if m.mode == modeConfirmQuit {
			t.Fatal("q asked about edits a save is still writing")
		}
		_, cmd := m.Update(save())
		if !isQuit(cmd) {
			t.Error("did not quit once the save landed")
		}
		if got, _ := os.ReadFile(path); string(got) != "h\nA\n" {
			t.Errorf("file = %q, want %q", got, "h\nA\n")
		}
	})
}

// TestUpdate_EditRightAfterIndexingFinishesSavesOnce covers an edit made
// after indexing finished but before the next tick noticed: the edit's own
// autosave wrote the file, then the tick saved the same edits again.
func TestUpdate_EditRightAfterIndexingFinishesSavesOnce(t *testing.T) {
	m, finishIndexing := newIndexingTestModel(t, "h\na\nb\n")
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "A"})
	finishIndexing()
	_, save := m.Update(editorFinishedMsg{row: 1, col: 0, original: "b", value: "B"})
	if save == nil {
		t.Fatal("the edit after indexing finished did not autosave")
	}
	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil {
		t.Error("the tick started a second save of the same edits")
	}
	m.Update(save())
	if got, _ := os.ReadFile(m.savePath); string(got) != "h\nA\nB\n" {
		t.Errorf("file = %q, want %q", got, "h\nA\nB\n")
	}
}

// TestUpdate_IndexingFinishedWithoutEditsSavesNothing keeps a file nobody
// edited untouched.
func TestUpdate_IndexingFinishedWithoutEditsSavesNothing(t *testing.T) {
	_, m := newTestModelAt(t, "test.csv", "h\na\n")
	m.indexingDone = false
	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil {
		t.Error("indexing finished with no edits and a command was started")
	}
}

// TestFooter_ProfileKeepsErrorAndUnsavedMarker covers the footer while "S"
// shows a profile: it showed only the profile, so a failed save said
// nothing and the unsaved marker [+] was gone until S was pressed again.
func TestFooter_ProfileKeepsErrorAndUnsavedMarker(t *testing.T) {
	m := newTestModel(t, "h\n1\n")
	m.indexingDone = true
	m.width = 120
	m.Update(m.toggleSum()())
	m.overlay.Set(0, 0, "2")
	m.dirty = true
	m.setStatus(statusError, "save failed: boom")

	footer := stripANSI(m.renderFooter(m.width))
	for _, want := range []string{"[+]", "save failed: boom", "sum:"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer %q is missing %q", footer, want)
		}
	}
	for width := 1; width <= 40; width++ {
		if w := layout.Width(stripANSI(m.renderFooter(width))); w > width {
			t.Errorf("at width %d the footer is %d columns wide", width, w)
		}
	}
}

// newTestStdinModel is a session reading piped input: no default save
// path, so "w" asks where to save.
func newTestStdinModel(t *testing.T, content string) *Model {
	t.Helper()
	m := New("(stdin)", "", openTestFile(t, content), true, false, false, false)
	m.width, m.height = 80, 10
	m.indexingDone = true
	return m
}

// saveVia types path into the "w" prompt and confirms it.
func saveVia(m *Model, path string) tea.Cmd {
	m.handleKey(key("w"))
	m.input.SetValue(path)
	_, cmd := m.handleKey(keyEnter())
	return cmd
}

// TestSavePrompt_AsksBeforeReplacingAnExistingFile covers "w" on piped
// input with the path of a file that already exists: it was replaced
// without a word, so a mistyped path destroyed an unrelated file.
func TestSavePrompt_AsksBeforeReplacingAnExistingFile(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	// A relative name keeps the path short enough for the footer to show
	// it whole; the long-path case is TestSavePrompt_OverwriteKeysShowWithALongPath.
	t.Chdir(t.TempDir())
	other := "other.csv"
	if err := os.WriteFile(other, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if cmd := saveVia(m, other); cmd != nil {
		t.Fatal("a save started before replacing the existing file was confirmed")
	}
	if m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want modeConfirmOverwrite", m.mode)
	}
	if !strings.Contains(stripANSI(m.View().Content), other) {
		t.Error("the confirmation does not name the file")
	}

	m.handleKey(key("n"))
	if got, _ := os.ReadFile(other); string(got) != "keep\n" || m.mode != modeNormal {
		t.Fatalf("after n: file=%q mode=%v, want it untouched and back to normal", got, m.mode)
	}

	saveVia(m, other)
	_, cmd := m.handleKey(key("y"))
	runCmd(t, m, cmd)
	if got, _ := os.ReadFile(other); string(got) != "h\na\n" {
		t.Fatalf("after y: file = %q, want the saved data", got)
	}

	// A file this session has already written is not asked about again.
	if cmd := saveVia(m, other); cmd == nil || m.mode != modeNormal {
		t.Errorf("saving again to the same file asked again (mode %v)", m.mode)
	}
}

// TestSavePrompt_OverwriteKeysShowWithALongPath covers the overwrite
// confirmation for a path wider than the footer: the path came first, so
// the footer cut off the key instructions after it and left only a path
// on screen. The instructions now come first and the path is what gets cut.
func TestSavePrompt_OverwriteKeysShowWithALongPath(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	other := filepath.Join(t.TempDir(), strings.Repeat("d", 100), "other.csv")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveVia(m, other)
	if view := stripANSI(m.View().Content); !strings.Contains(view, "y: overwrite") {
		t.Errorf("the footer hides the keys at width %d:\n%s", m.width, view)
	}
}

// TestSavePrompt_AsksBeforeReplacingADanglingSymlink covers a save path
// that is a symlink to nothing: os.Stat follows it and reports no file, so
// the save replaced the link without asking.
func TestSavePrompt_AsksBeforeReplacingADanglingSymlink(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	link := filepath.Join(t.TempDir(), "link.csv")
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing.csv"), link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if cmd := saveVia(m, link); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Errorf("mode = %v, want modeConfirmOverwrite before replacing the link", m.mode)
	}
}

// TestSavePrompt_NewFileSavesWithoutAsking keeps the usual case quick.
func TestSavePrompt_NewFileSavesWithoutAsking(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	path := filepath.Join(t.TempDir(), "new.csv")
	if cmd := saveVia(m, path); cmd == nil {
		t.Fatal("saving to a new file did not start")
	}
}

// TestSavePrompt_DecliningOverwriteCancelsQuit covers "w" at the quit
// prompt reaching an existing file: declining must not quit afterwards.
func TestSavePrompt_DecliningOverwriteCancelsQuit(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	other := filepath.Join(t.TempDir(), "other.csv")
	if err := os.WriteFile(other, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.handleKey(key("q"))
	m.handleKey(key("w"))
	m.input.SetValue(other)
	m.handleKey(keyEnter())
	m.handleKey(key("n"))
	if m.quitAfterSave {
		t.Error("quitAfterSave still set after declining to overwrite")
	}
}

// searchKeys runs one search key ("n" or "N") to completion.
func searchKeys(t *testing.T, m *Model, k string) {
	t.Helper()
	_, cmd := m.handleKey(key(k))
	runCmd(t, m, cmd)
}

// TestSearch_VisitsEveryMatchingCellInARow covers a row with two matches.
// n started at the next row and took each row's leftmost match, so the
// second match was never reached: with one matching row, n stayed put
// and said "no other matches".
func TestSearch_VisitsEveryMatchingCellInARow(t *testing.T) {
	m := newTestModel(t, "a,b,c\nx1,y,x2\ny,y,y\n")
	m.indexingDone = true
	m.searchQuery, m.searchRe, m.searchForward = "x", regexp.MustCompile("x"), true

	steps := []struct {
		key      string
		row, col int
		status   string
	}{
		{"n", 0, 2, ""},
		{"n", 0, 0, "search wrapped"},
		{"N", 0, 2, "search wrapped"},
		{"N", 0, 0, ""},
	}
	for _, s := range steps {
		searchKeys(t, m, s.key)
		if m.row != s.row || m.col != s.col || m.statusMsg != s.status {
			t.Fatalf("after %s: at (%d,%d) status %q, want (%d,%d) status %q",
				s.key, m.row, m.col, m.statusMsg, s.row, s.col, s.status)
		}
	}
}

// TestSearch_OnlyMatchInOneRowFile covers a file with a single data row
// and a single match: n has nowhere else to go and says so.
func TestSearch_OnlyMatchInOneRowFile(t *testing.T) {
	m := newTestModel(t, "a,b\nx,y\n")
	m.indexingDone = true
	m.searchQuery, m.searchRe, m.searchForward = "x", regexp.MustCompile("x"), true

	searchKeys(t, m, "n")
	if m.row != 0 || m.col != 0 || m.statusMsg != "no other matches" {
		t.Errorf("at (%d,%d) status %q, want (0,0) \"no other matches\"", m.row, m.col, m.statusMsg)
	}
}

// TestUpdate_UndoDuringSaveStaysDirty covers U pressed while a save of the
// edit is still running. U found nothing saved yet and cleared dirty; the
// save then wrote the edit, so the file and the screen differed while the
// session looked clean, and q quit without asking.
func TestUpdate_UndoDuringSaveStaysDirty(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	path := filepath.Join(t.TempDir(), "out.csv")
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	save := m.startSave(path)

	m.undoCell()
	m.Update(save())

	if !m.anyDirty() {
		t.Error("clean although the file holds an edit the screen no longer shows")
	}
}

// TestUpdate_ResultFromBeforeFilterChangeIsIgnored covers a sort, search
// or profile still running when "&" changes which rows are shown. The job
// read the rows of the old filter, so its result names rows by their
// position in that filter: a sort of four rows applied on top of a filter
// of one indexed past the filter's end, and View panicked.
func TestUpdate_ResultFromBeforeFilterChangeIsIgnored(t *testing.T) {
	cases := []struct {
		name  string
		start func(m *Model) tea.Cmd
		check func(t *testing.T, m *Model)
	}{
		{"sort", func(m *Model) tea.Cmd { return m.toggleSort() }, func(t *testing.T, m *Model) {
			if m.order.sort != nil {
				t.Errorf("sort over the old rows applied: %v", m.order.sort)
			}
		}},
		{"search", func(m *Model) tea.Cmd { return m.startSearch(regexp.MustCompile("1"), "1", true) }, func(t *testing.T, m *Model) {
			if m.row != 0 {
				t.Errorf("search over the old rows moved the cursor to row %d", m.row)
			}
		}},
		{"profile", func(m *Model) tea.Cmd { return m.toggleSum() }, func(t *testing.T, m *Model) {
			if m.sumCol != -1 {
				t.Errorf("profile over the old rows applied: sumCol=%d", m.sumCol)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, "h\n4\n3\n2\n1\n")
			m.indexingDone = true

			cmd := tc.start(m)
			m.Update(m.startFilterScan("4", false, nil)())
			m.Update(cmd())
			tc.check(t, m)
			if m.sorting || m.searching || m.summing {
				t.Errorf("job still marked running after its result was dropped: sorting=%v searching=%v summing=%v", m.sorting, m.searching, m.summing)
			}
			_ = m.View()
		})
	}
}

// TestUpdate_LaterFilterStillApplies covers two filters entered one after
// the other, the first finishing first. A filter changes which rows are
// shown, which drops other jobs' results, but it must not drop the next
// filter's: that one scans the whole file, not the rows on screen.
func TestUpdate_LaterFilterStillApplies(t *testing.T) {
	m := newTestModel(t, "h\n4\n3\n2\n1\n")
	m.indexingDone = true

	first := m.startFilterScan("4", false, nil)
	second := m.startFilterScan("3", false, nil)
	m.Update(first())
	m.Update(second())

	if m.filterQuery != "3" {
		t.Errorf("filterQuery = %q, want %q (the filter entered last)", m.filterQuery, "3")
	}
}

// TestUpdate_SortFromBeforeFilterClearedIsIgnored covers the other way
// round: a sort of the filtered rows still running when "&" with an empty
// pattern clears the filter. Its order covers one row of the four now on
// screen.
func TestUpdate_SortFromBeforeFilterClearedIsIgnored(t *testing.T) {
	m := newTestModel(t, "h\n4\n3\n2\n1\n")
	m.indexingDone = true
	m.Update(m.startFilterScan("4", false, nil)())

	sort := m.toggleSort()
	m.mode = modeFilter
	m.input.SetValue("")
	m.handleKey(keyEnter())
	m.Update(sort())

	if m.order.sort != nil || m.sorting {
		t.Errorf("sort of the filtered rows applied after clearing: order=%v sorting=%v", m.order.sort, m.sorting)
	}
	_ = m.View()
}

// TestQuit_WaitsForSavesInFlight covers q pressed while an autosave is
// still writing (about 1.5 s for an 800 MB file). After U the session can
// look clean before the save that writes the undo lands, and quitting
// then ended the program with the earlier edit still in the file. q now
// waits for the saves and quits when they finish.
func TestQuit_WaitsForSavesInFlight(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	m.indexingDone = true
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	editSave := m.startSave(path)
	m.undoCell() // its autosave waits for editSave

	if _, cmd := m.handleKey(key("q")); cmd != nil && isQuit(cmd) {
		t.Fatal("q quit while saves were still running")
	}
	_, undoSave := m.Update(editSave())
	if undoSave == nil || isQuit(undoSave) {
		t.Fatal("the undo's save didn't start after the first, or q quit before it")
	}
	_, cmd := m.Update(undoSave())
	if cmd == nil || !isQuit(cmd) {
		t.Fatal("did not quit once every save had finished")
	}
	if got, _ := os.ReadFile(path); string(got) != "h\na\n" {
		t.Errorf("file = %q, want the undo saved", got)
	}
}

// TestQuit_PromptOpenedWhileWaitingIsKept covers a prompt opened after q
// started waiting for a save: when the save landed, the session quit
// under the prompt, or replaced it with the quit confirmation, where the
// next y meant to answer the prompt discarded the unsaved edits. The
// prompt now stays and the deferred quit is dropped; q again quits.
func TestQuit_PromptOpenedWhileWaitingIsKept(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		t.Run(fmt.Sprintf("dirty=%v", dirty), func(t *testing.T) {
			path, m := newTestModelAt(t, "test.csv", "h\na\n")
			m.indexingDone = true
			m.overlay.Set(0, 0, "A")
			m.dirty = true
			save := m.startSave(path)
			m.handleKey(key("q"))
			m.handleKey(key("/"))
			if dirty {
				m.overlay.Set(0, 0, "B") // an edit the save doesn't cover
			}

			_, cmd := m.Update(save())
			if cmd != nil && isQuit(cmd) {
				t.Fatal("quit with the search prompt open")
			}
			if m.mode != modeSearch {
				t.Errorf("mode = %v when the save landed, want the search prompt kept", m.mode)
			}
		})
	}
}

// TestQuit_DeferredQuitWaitsForTheUser covers what can happen between q
// (waiting for a save) and that save landing. A failed save showed
// "saved"; "w" chosen at the quit prompt, then a prompt opened, quit under
// that prompt; and an editor opened meanwhile could have its edit dropped
// when the save landed first and the session quit before the editor's
// result arrived.
func TestQuit_DeferredQuitWaitsForTheUser(t *testing.T) {
	newDirty := func(t *testing.T) (string, *Model) {
		t.Helper()
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		m.indexingDone = true
		m.overlay.Set(0, 0, "A")
		m.dirty = true
		return path, m
	}

	t.Run("a failed save keeps its error", func(t *testing.T) {
		_, m := newDirty(t)
		save := m.startSave(filepath.Join(t.TempDir(), "missing", "x.csv"))
		m.handleKey(key("q"))
		m.handleKey(key("/"))
		m.Update(save())
		if !strings.Contains(m.statusMsg, "save failed") {
			t.Errorf("status = %q, want the save failure", m.statusMsg)
		}
	})
	t.Run("w at the quit prompt, then a prompt", func(t *testing.T) {
		_, m := newDirty(t)
		m.handleKey(key("q"))
		_, save := m.handleKey(key("w"))
		if save == nil {
			t.Fatal("w at the quit prompt did not save")
		}
		m.handleKey(key("q"))
		m.handleKey(key("/"))
		if _, cmd := m.Update(save()); cmd != nil && isQuit(cmd) {
			t.Fatal("quit with the search prompt open")
		}
		if m.mode != modeSearch {
			t.Errorf("mode = %v, want the search prompt kept", m.mode)
		}
	})
	t.Run("an editor opened while waiting", func(t *testing.T) {
		t.Setenv("EDITOR", "true")
		path, m := newDirty(t)
		save := m.startSave(path)
		m.handleKey(key("q"))
		if _, edit := m.handleKey(key("v")); edit == nil {
			t.Fatal("v did not start the editor")
		}
		if _, cmd := m.Update(save()); cmd != nil && isQuit(cmd) {
			t.Fatal("quit while the editor was still open")
		}
	})
}

func isQuit(cmd tea.Cmd) bool {
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// TestEditorDone_UntouchedCellEndingInNewlineIsNoEdit covers a cell whose
// value ends in a line break, opened with "v" and closed without a change
// (EDITOR=/bin/true leaves the temp file as written). The one trailing
// newline an editor adds on save was stripped from the file as it was,
// so the value came back one newline short, counted as an edit and was
// autosaved into the file.
func TestEditorDone_UntouchedCellEndingInNewlineIsNoEdit(t *testing.T) {
	for _, value := range []string{"ends in newline\n", "two\n\n", "\n", "crlf\r\n"} {
		m := newTestModel(t, "h\nx\n")
		path, err := writeEditTempFile(value)
		if err != nil {
			t.Fatal(err)
		}
		msg := m.editorDone(path, 0, 0, value)(nil).(editorFinishedMsg)
		if msg.value != value {
			t.Errorf("untouched %q came back as %q", value, msg.value)
		}
		m.Update(msg)
		if m.dirty || m.overlay.Len() != 0 {
			t.Errorf("untouched %q was recorded as an edit", value)
		}
	}
}
