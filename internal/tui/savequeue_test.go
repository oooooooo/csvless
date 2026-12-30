package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestSaveQueue_OneSaveAtATime covers saves overlapping: each ran in its
// own goroutine as soon as it was asked for, so several saves of a file
// could be writing at once and their results arrive in any order, which
// left room for an older one to undo a newer one, or a late result to
// misreport what the file held. A save asked for while another runs now
// waits for that one's result, and then saves the latest edits.
func TestSaveQueue_OneSaveAtATime(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	_, first := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "one"})
	if first == nil {
		t.Fatal("the first edit didn't save")
	}
	if _, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, original: "one", value: "two"}); cmd != nil {
		t.Fatal("a second save started while the first ran")
	}
	if _, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, original: "two", value: "three"}); cmd != nil {
		t.Fatal("a third save started while the first ran")
	}
	if got := m.savesPending(); got != 2 {
		t.Errorf("savesPending = %d, want 2 (one running, one waiting for the two later edits)", got)
	}
	result := first()
	if got := readFile(t, path); got != "h\none\n" {
		t.Fatalf("file = %q after the first save, want one", got)
	}
	_, next := m.Update(result)
	if next == nil {
		t.Fatal("the waiting save didn't start once the first's result was handled")
	}
	runCmd(t, m, next)
	if got := readFile(t, path); got != "h\nthree\n" {
		t.Errorf("file = %q, want the latest edit", got)
	}
	if m.dirty || m.savesPending() != 0 {
		t.Errorf("dirty = %v, savesPending = %d after the queue drained", m.dirty, m.savesPending())
	}
}

// TestSaveQueue_FailureStartsTheNextSave keeps a failed save from stalling
// the ones waiting behind it.
func TestSaveQueue_FailureStartsTheNextSave(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	m.overlay.Set(0, 0, "x")
	failing := m.startSave(filepath.Join(t.TempDir(), "missing", "out.csv"))
	m.overlay.Set(0, 0, "y")
	if cmd := m.startSave(path); cmd != nil {
		t.Fatal("a second save started while the first ran")
	}
	_, next := m.Update(failing())
	if next == nil {
		t.Fatal("the waiting save didn't start after the first failed")
	}
	runCmd(t, m, next)
	if got := readFile(t, path); got != "h\ny\n" {
		t.Errorf("file = %q, want the waiting save", got)
	}
}

// TestSaveQueue_WaitingSaveOfAnotherFileSavesThatFile covers a save asked
// for on a.csv that is still waiting when the screen switches to b.csv:
// it must write a.csv's edits to a.csv, not b.csv's.
func TestSaveQueue_WaitingSaveOfAnotherFileSavesThatFile(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	_, first := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "A1"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "A1", value: "A2"})
	m.switchSheet(1, 1)
	m.overlay.Set(0, 0, "B-UNSAVED")
	_, next := m.Update(first())
	if next == nil {
		t.Fatal("a.csv's waiting save didn't start")
	}
	runCmd(t, m, next)
	if got := readFile(t, paths[0]); got != "h\nA2\n" {
		t.Errorf("a.csv = %q, want a.csv's latest edit", got)
	}
	if got := readFile(t, paths[1]); got != "h\nb\n" {
		t.Errorf("b.csv = %q, want it untouched", got)
	}
}

// TestSaveQueue_RefusedEditStaysUnsavedAfterUndo covers an edit whose
// save was refused because the file changed on disk, then undone with U:
// the buffer matched what this session last saved again, so nothing
// counted as unsaved and q quit, although the file held only the change
// from elsewhere.
func TestSaveQueue_RefusedEditStaysUnsavedAfterUndo(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	runCmd(t, m, m.undoCell()) // saves the file back as it was opened
	replaceFile(t, path, "h\nEXTERNAL\n")
	_, save = m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "SECOND"})
	runCmd(t, m, save) // refused
	m.undoCell()
	if !m.dirty {
		t.Errorf("nothing counts as unsaved, but the file = %q", readFile(t, path))
	}
}

// TestSaveQueue_SymlinkedDirectoriesAreDistinctPaths covers two save
// paths that only look alike when ".." is applied before symlinks:
// "link/../out.csv" is next to link's target, not next to link. Treating
// them as one path took a file never saved to for one this session had
// saved, and replaced it without asking.
func TestSaveQueue_SymlinkedDirectoriesAreDistinctPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. before symlinks: the two paths are one file")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "other", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other", "sub"), filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	beside := filepath.Join(root, "out.csv")
	if err := os.WriteFile(beside, []byte("KEEP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestStdinModel(t, "h\na\n")
	runCmd(t, m, saveVia(m, filepath.Join(root, "link")+"/../out.csv"))
	if got := readFile(t, filepath.Join(root, "other", "out.csv")); got != "h\na\n" {
		t.Fatalf("other/out.csv = %q, want the save", got)
	}
	if cmd := saveVia(m, beside); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Errorf("saving to %s, never saved to, didn't ask first (mode %v)", beside, m.mode)
	}
	if got := readFile(t, beside); got != "KEEP\n" {
		t.Errorf("out.csv = %q, want it untouched", got)
	}
}

// TestSaveQueue_RetargetedDirectoryDoesNotLoseTheBaseline covers a save
// waiting while a directory symlink on its path is pointed elsewhere:
// when it started, its path no longer resolved to the file the session
// had opened, so it was saved with nothing to check against and replaced
// an unrelated file in the new target. Whether a save is to the opened
// file is now settled when it is asked for.
func TestSaveQueue_RetargetedDirectoryDoesNotLoseTheBaseline(t *testing.T) {
	root := t.TempDir()
	oldDir, newDir := filepath.Join(root, "old"), filepath.Join(root, "new")
	for dir, content := range map[string]string{oldDir: "h\na\n", newDir: "h\nUNRELATED\n"} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.csv"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "current")
	if err := os.Symlink(oldDir, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	path := filepath.Join(link, "a.csv")
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	m := New(path, path, f, true, false, false, false)
	m.indexingDone = true

	_, first := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "ONE"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "ONE", value: "TWO"}) // waits
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(newDir, link); err != nil {
		t.Fatal(err)
	}
	next := runCmd(t, m, first)
	for next != nil {
		next = runCmd(t, m, next)
	}
	if got := readFile(t, filepath.Join(newDir, "a.csv")); got != "h\nUNRELATED\n" {
		t.Errorf("new/a.csv = %q, want it untouched", got)
	}
	if !m.dirty {
		t.Error("the edits count as saved")
	}
}

// TestSaveQueue_RetargetedDirectoryKeepsAPathsRecord covers a save waiting
// for a path this session saved to before, when a directory symlink on it
// is pointed elsewhere before the save starts: the save looked the path up
// again, found no record of saving there, and replaced an unrelated file.
// The path is now resolved once, when the save is asked for.
func TestSaveQueue_RetargetedDirectoryKeepsAPathsRecord(t *testing.T) {
	root := t.TempDir()
	oldDir, newDir := filepath.Join(root, "old"), filepath.Join(root, "new")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "current")
	if err := os.Symlink(oldDir, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	path := filepath.Join(link, "out.csv")
	m := newTestStdinModel(t, "h\na\n")
	m.overlay.Set(0, 0, "FIRST")
	runCmd(t, m, saveVia(m, path))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.overlay.Set(0, 0, "SECOND")
	first := saveVia(m, filepath.Join(root, "other.csv"))
	saveVia(m, path) // waits
	if err := os.WriteFile(filepath.Join(newDir, "out.csv"), []byte("h\nUNRELATED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(newDir, link); err != nil {
		t.Fatal(err)
	}
	next := runCmd(t, m, first)
	runCmd(t, m, next)
	if got := readFile(t, filepath.Join(newDir, "out.csv")); got != "h\nUNRELATED\n" {
		t.Errorf("new/out.csv = %q, want it untouched", got)
	}
}
