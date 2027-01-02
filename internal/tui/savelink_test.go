package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// symlink makes link point at target. Only Windows, where making one
// takes a privilege, may skip the test: elsewhere a failure is a broken
// test setup, not a reason to pass.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink: %v", err)
		}
		t.Fatal(err)
	}
}

// hardLink gives target a second name, link.
func hardLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Link(target, link); err != nil {
		t.Fatal(err)
	}
}

// skipAsRoot skips a test of a directory without write permission, which
// root writes anyway.
func skipAsRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores a directory's read-only attribute")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory without write permission")
	}
}

// readOnlyDir takes dir's write permission away for the rest of the test.
func readOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// newTestModelOpening opens the file at path (a symlink, say) the way
// `csvless path` does: path is both what is opened and the save path.
func newTestModelOpening(t *testing.T, path string) *Model {
	t.Helper()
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
	m := New(path, path, f, true, false, false, false)
	m.width, m.height = 400, 10
	return m
}

// newTestWorkbookModelOpening is newTestModelOpening for an xlsx file.
func newTestWorkbookModelOpening(t *testing.T, path string) *Model {
	t.Helper()
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	m := NewWorkbook(path, wb, 0, true, false, false, false)
	t.Cleanup(m.closeForTest)
	waitIndexed(t, m)
	m.width, m.height = 400, 10
	return m
}

// assertSymlink fails unless link is still a symlink to target.
func assertSymlink(t *testing.T, link, target string) {
	t.Helper()
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink (mode %v): the save replaced the link", link, info.Mode())
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("%s points at %q (%v), want %q", link, got, err, target)
	}
}

// assertNoTempFiles fails if a save left a temp file in dir.
func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".csvless-save-") {
			t.Errorf("a temp file was left behind: %s", filepath.Join(dir, e.Name()))
		}
	}
}

// edit is the user's edit of cell (row, col) through $EDITOR. It returns
// the autosave the edit starts, nil if none.
func edit(m *Model, row, col int, original, value string) tea.Cmd {
	_, cmd := m.Update(editorFinishedMsg{row: row, col: col, original: original, value: value})
	return cmd
}

// editAndAutosave is edit, with the autosave it must start run to the end.
func editAndAutosave(t *testing.T, m *Model, row, col int, original, value string) {
	t.Helper()
	cmd := edit(m, row, col, original, value)
	if cmd == nil {
		t.Fatalf("the edit to %q started no autosave: %s", value, m.statusMsg)
	}
	runCmd(t, m, cmd)
}

// workbookCell is cell of sheet in the xlsx file at path, read back from
// disk.
func workbookCell(t *testing.T, path, sheet, cell string) string {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	v, err := f.GetCellValue(sheet, cell)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestSave_SymlinkSavesToItsTarget covers `csvless link.csv` with
// link.csv a symlink to a file in another directory: the save renamed its
// temp file over the link, so link.csv became a plain file holding the
// edit and the file it pointed at was never updated. The target gets the
// edit as a new file (the old one is still mapped), the next edit and a
// U land there too, and the link stays a link.
func TestSave_SymlinkSavesToItsTarget(t *testing.T) {
	targetDir, linkDir := t.TempDir(), t.TempDir()
	target := filepath.Join(targetDir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "link.csv")
	symlink(t, target, link)
	m := newTestModelOpening(t, link)
	opened, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	// On Windows its identity is otherwise read when first compared, from
	// the file that is there by then.
	os.SameFile(opened, opened)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want the edit saved there (%s)", got, m.statusMsg)
	}
	if m.dirty {
		t.Errorf("the edit still counts as unsaved: %s", m.statusMsg)
	}
	if saved, err := os.Stat(target); err != nil || os.SameFile(opened, saved) {
		t.Errorf("the target was written in place (%v), not replaced: the file csvless maps changed under it", err)
	}
	if runtime.GOOS != "windows" {
		if got := fileMode(t, target); got != 0o640 {
			t.Errorf("target's mode after save = %o, want 0640 kept", got)
		}
	}
	assertNoTempFiles(t, linkDir)
	assertNoTempFiles(t, targetDir)

	// The session's own save is now at the target: the next autosave
	// isn't refused as a change on disk.
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	assertSymlink(t, link, target)
	if got := readFile(t, link); got != "h\nAGAIN\n" {
		t.Errorf("file through the link = %q, want the second edit (%s)", got, m.statusMsg)
	}
	_, undo := m.handleKey(key("U"))
	runCmd(t, m, undo)
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\na\n" {
		t.Errorf("target after U = %q, want the original value back (%s)", got, m.statusMsg)
	}
}

// TestSave_RelativeSymlinkChain covers a relative symlink to another
// relative symlink: each is relative to its own directory, so resolving
// the second against the first's directory (or the working directory)
// would write somewhere else.
func TestSave_RelativeSymlinkChain(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"data", "links", "view"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(root, "data", "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mid := filepath.Join(root, "links", "mid.csv")
	symlink(t, filepath.Join("..", "data", "data.csv"), mid)
	link := filepath.Join(root, "view", "link.csv")
	symlink(t, filepath.Join("..", "links", "mid.csv"), link)
	m := newTestModelOpening(t, link)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	assertSymlink(t, link, filepath.Join("..", "links", "mid.csv"))
	assertSymlink(t, mid, filepath.Join("..", "data", "data.csv"))
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want the edit saved there (%s)", got, m.statusMsg)
	}
	for _, d := range []string{"data", "links", "view"} {
		assertNoTempFiles(t, filepath.Join(root, d))
	}
}

// TestSave_SymlinkInAReadOnlyDirectory covers a link in a directory the
// user can't write, to a file in one they can: the temp file must be
// made next to the target, so the save works and leaves nothing behind.
func TestSave_SymlinkInAReadOnlyDirectory(t *testing.T) {
	skipAsRoot(t)
	targetDir, linkDir := t.TempDir(), t.TempDir()
	target := filepath.Join(targetDir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "link.csv")
	symlink(t, target, link)
	readOnlyDir(t, linkDir)
	m := newTestModelOpening(t, link)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want the edit saved there (%s)", got, m.statusMsg)
	}
	assertSymlink(t, link, target)
	assertNoTempFiles(t, targetDir)
}

// TestSave_SymlinkToAFileInAReadOnlyDirectory is the other way round: the
// target's directory can't be written, so the save fails with the edits
// kept, and neither the link nor the target is touched (before, the link
// was replaced by a plain file).
func TestSave_SymlinkToAFileInAReadOnlyDirectory(t *testing.T) {
	skipAsRoot(t)
	targetDir, linkDir := t.TempDir(), t.TempDir()
	target := filepath.Join(targetDir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "link.csv")
	symlink(t, target, link)
	readOnlyDir(t, targetDir)
	m := newTestModelOpening(t, link)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\na\n" {
		t.Errorf("target = %q, want it untouched", got)
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "save failed") {
		t.Errorf("dirty = %v, status = %q; want the edit kept and the failure shown", m.dirty, m.statusMsg)
	}
	assertNoTempFiles(t, linkDir)
}

// TestSave_WorkbookSymlinkSavesToItsTarget is the symlink case for an
// xlsx workbook, saved with w, twice: the second save must not take the
// first for a change on disk.
func TestSave_WorkbookSymlinkSavesToItsTarget(t *testing.T) {
	target := writeTestWorkbook(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "link.xlsx")
	symlink(t, target, link)
	m := newTestWorkbookModelOpening(t, link)
	original := "a"
	for _, value := range []string{"EDIT", "AGAIN"} {
		m.Update(editorFinishedMsg{row: 0, col: 0, original: original, value: value})
		original = value
		_, save := m.handleKey(key("w"))
		runCmd(t, m, save)
		assertSymlink(t, link, target)
		if got := workbookCell(t, target, "one", "A2"); got != value {
			t.Errorf("target's A2 = %q, want %q saved there (%s)", got, value, m.statusMsg)
		}
	}
	if runtime.GOOS != "windows" {
		if got := fileMode(t, target); got != 0o640 {
			t.Errorf("target's mode after save = %o, want 0640 kept", got)
		}
	}
	assertNoTempFiles(t, linkDir)
	assertNoTempFiles(t, filepath.Dir(target))
}

// TestSave_SymlinkToAReadOnlyFile covers a symlink to a file with no
// write permission: the check follows the link, so the save is refused
// as read-only, and "o" writes the target, keeping the link.
func TestSave_SymlinkToAReadOnlyFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "ro.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o644) })
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, target, link)
	m := newTestModelOpening(t, link)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, target); got != "h\na\n" || !strings.Contains(m.statusMsg, "read-only") {
		t.Fatalf("target = %q, status = %q; want the save refused as read-only", got, m.statusMsg)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want o to have saved the edit there (%s)", got, m.statusMsg)
	}
	if runtime.GOOS != "windows" {
		if got := fileMode(t, target); got != 0o444 {
			t.Errorf("target's mode = %o, want 0444 kept", got)
		}
	}
}

// TestSave_SymlinkPointedElsewhere covers the link being pointed at
// another file after csvless opened it: the path no longer holds the
// file the session reads, so the save is refused like a change on disk,
// and neither file is touched. The question names the file "o" would
// replace, since it isn't the one opened, and "o" replaces that one.
func TestSave_SymlinkPointedElsewhere(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.csv"), filepath.Join(dir, "second.csv")
	if err := os.WriteFile(first, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("h\nother\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, first, link)
	m := newTestModelOpening(t, link)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, second, link)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("status = %q, want the save refused as changed on disk", m.statusMsg)
	}
	if got := readFile(t, first); got != "h\na\n" {
		t.Errorf("first = %q, want it untouched", got)
	}
	if got := readFile(t, second); got != "h\nother\n" {
		t.Errorf("second = %q, want it untouched", got)
	}
	assertSymlink(t, link, second)
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "second.csv") {
		t.Errorf("the question does not name the file o replaces:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, link, second)
	if got := readFile(t, second); got != "h\nEDIT\n" {
		t.Errorf("second = %q, want o to have saved there (%s)", got, m.statusMsg)
	}
	if got := readFile(t, first); got != "h\na\n" {
		t.Errorf("first = %q, want it untouched", got)
	}
}

// TestSave_SymlinkTargetDeleted covers the opened link's target removed
// outside: the save is refused like a deleted file, and "o" creates the
// file the link names rather than replacing the link.
func TestSave_SymlinkTargetDeleted(t *testing.T) {
	target := filepath.Join(t.TempDir(), "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, target, link)
	m := newTestModelOpening(t, link)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("status = %q, want the save refused as changed on disk", m.statusMsg)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want o to have created it (%s)", got, m.statusMsg)
	}
}

// TestSave_PlainFileReplacedBySymlink covers the opened file replaced
// outside by a symlink to another file: refused as changed on disk, and
// "o" writes the file the link now points at, keeping the link.
func TestSave_PlainFileReplacedBySymlink(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	m.width = 400
	other := filepath.Join(t.TempDir(), "other.csv")
	if err := os.WriteFile(other, []byte("h\nother\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	symlink(t, other, path)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, other); got != "h\nother\n" || !strings.Contains(m.statusMsg, "changed on disk") {
		t.Fatalf("other = %q, status = %q; want the save refused as changed on disk", got, m.statusMsg)
	}
	m.handleKey(key("w"))
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, path, other)
	if got := readFile(t, other); got != "h\nEDIT\n" {
		t.Errorf("other = %q, want o to have saved there (%s)", got, m.statusMsg)
	}
}

// TestNewFiles_SymlinkedFileSavesToItsTarget covers `csvless a.csv
// link.csv`: the second file's autosave writes its target, not the link,
// and the first file's own save is unaffected.
func TestNewFiles_SymlinkedFileSavesToItsTarget(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("a.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "b.csv")
	if err := os.WriteFile(target, []byte("h\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, target, "link.csv")
	set, err := fileset.Open([]string{"a.csv", "link.csv"}, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for i := range 2 {
		for {
			if f, ready, _ := set.Sheet(i); ready && f.Indexed() {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("file %d never became ready", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	m := NewFiles(set, true, false, false)
	m.width, m.height = 400, 10
	m.indexingDone = true

	m.switchSheet(1, 1)
	_, save := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B"})
	runCmd(t, m, save)
	assertSymlink(t, "link.csv", target)
	if got := readFile(t, target); got != "h\nEDIT B\n" {
		t.Errorf("target = %q, want b's edit saved there (%s)", got, m.statusMsg)
	}
	m.switchSheet(-1, 1)
	editAndAutosave(t, m, 0, 0, "a", "EDIT A")
	if got := readFile(t, "a.csv"); got != "h\nEDIT A\n" {
		t.Errorf("a.csv = %q, want a's edit (%s)", got, m.statusMsg)
	}
	if got := readFile(t, target); got != "h\nEDIT B\n" {
		t.Errorf("target = %q, want only b's edit", got)
	}
}

// TestSavePrompt_SymlinkSavesToItsTarget covers piped input saved to a
// symlink typed at the "save to:" prompt: the question names the file
// that will be replaced, and "y" writes that file, keeping the link and
// its mode.
func TestSavePrompt_SymlinkSavesToItsTarget(t *testing.T) {
	target := filepath.Join(t.TempDir(), "data.csv")
	if err := os.WriteFile(target, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "link.csv")
	symlink(t, target, link)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if cmd := saveVia(m, link); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "data.csv") {
		t.Errorf("the question does not name the file it would replace:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\na\n" {
		t.Errorf("target = %q, want the save there (%s)", got, m.statusMsg)
	}
	if runtime.GOOS != "windows" {
		if got := fileMode(t, target); got != 0o640 {
			t.Errorf("target's mode = %o, want 0640 kept", got)
		}
	}
	assertNoTempFiles(t, linkDir)
}

// TestSavePrompt_DanglingSymlinkCreatesItsTarget covers a save to a
// relative symlink to nothing: after the question, "y" creates the file
// the link names, as vim does, instead of replacing the link with a
// plain file.
func TestSavePrompt_DanglingSymlinkCreatesItsTarget(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link.csv")
	symlink(t, "missing.csv", link)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if cmd := saveVia(m, link); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "missing.csv") {
		t.Errorf("the question does not name the file it would create:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	assertSymlink(t, link, "missing.csv")
	if got := readFile(t, filepath.Join(dir, "missing.csv")); got != "h\na\n" {
		t.Errorf("target = %q, want the save to have created it (%s)", got, m.statusMsg)
	}
}

// TestSavePrompt_SymlinkLoop covers a save to a symlink that leads back
// to itself: it is asked about (something is there), and "y" fails with
// the edits kept instead of replacing a link with a plain file.
func TestSavePrompt_SymlinkLoop(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.csv"), filepath.Join(dir, "b.csv")
	symlink(t, "b.csv", a)
	symlink(t, "a.csv", b)
	m := newTestStdinModel(t, "h\na\n")
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	if cmd := saveVia(m, a); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question (%s)", m.mode, m.statusMsg)
	}
	_, save := m.handleKey(key("y"))
	if save != nil {
		runCmd(t, m, save)
	}
	assertSymlink(t, a, "b.csv")
	assertSymlink(t, b, "a.csv")
	if !m.dirty || m.statusKind != statusError {
		t.Errorf("dirty = %v, status = %q; want the edits kept and an error shown", m.dirty, m.statusMsg)
	}
}

// TestSavePrompt_LinkAndTargetAreOneFile covers piped input saved to a
// file, then to a symlink to it: they are one file, which this session
// saved and nothing has changed since, so the second save isn't asked
// about, like "out.csv" and "./out.csv".
func TestSavePrompt_LinkAndTargetAreOneFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.csv")
	link := filepath.Join(dir, "link.csv")
	m := newTestStdinModel(t, "h\na\n")
	runCmd(t, m, saveVia(m, target))
	symlink(t, "out.csv", link)
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	save := saveVia(m, link)
	if m.mode == modeConfirmOverwrite {
		t.Fatal("asked about the file this session just saved, reached through a link")
	}
	runCmd(t, m, save)
	assertSymlink(t, link, "out.csv")
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want the edit (%s)", got, m.statusMsg)
	}
}

// TestSave_HardLinkedFileAsksFirst covers a file with a second name (a
// hard link): the save renames a new file over the name it opened, so
// that name got the edit and the other kept the old contents, silently
// split in two. Now the save is refused like a read-only file, and "w"
// asks; "o" saves anyway, breaking the link, and later saves there don't
// ask again even if the file is hard-linked once more.
func TestSave_HardLinkedFileAsksFirst(t *testing.T) {
	// A relative name, as typed on a command line, keeps the footer from
	// cutting the path, and the reason after it, short.
	t.Chdir(t.TempDir())
	path := "test.csv"
	if err := os.WriteFile(path, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, path)
	other := "other.csv"
	hardLink(t, path, other)

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\na\n" {
		t.Fatalf("autosave replaced the hard-linked file: %q", got)
	}
	if !m.dirty {
		t.Error("the edit counts as saved")
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard link") {
		t.Errorf("the footer does not say the file has another hard link:\n%s", frame)
	}
	if save := edit(m, 0, 0, "EDIT", "AGAIN"); save != nil {
		t.Error("an edit after the refusal started another save")
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard link") {
		t.Errorf("after another edit, the footer no longer names the hard link:\n%s", frame)
	}
	if _, cmd := m.handleKey(key("w")); cmd != nil || m.mode != modeConfirmConflict {
		t.Fatalf("w started a save or didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard link") {
		t.Errorf("the question does not name the hard link:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nAGAIN\n" {
		t.Errorf("o did not save: %q (%s)", got, m.statusMsg)
	}
	if got := readFile(t, other); got != "h\na\n" {
		t.Errorf("the other name = %q, want the old contents (o breaks the link)", got)
	}
	if m.dirty {
		t.Errorf("the edit still counts as unsaved: %s", m.statusMsg)
	}
	hardLink(t, path, "again.csv")
	editAndAutosave(t, m, 0, 0, "AGAIN", "THIRD")
	if got := readFile(t, path); got != "h\nTHIRD\n" {
		t.Errorf("the next autosave asked again: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_HardLinkedFileCancelOrCopy covers the other answers to the
// question: any other key leaves both names as they were, and "c" saves
// a copy elsewhere, leaving them as they were too; the refusal stands.
func TestSave_HardLinkedFileCancelOrCopy(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	other := filepath.Join(filepath.Dir(path), "other.csv")
	hardLink(t, path, other)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")

	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if _, cmd := m.handleKey(key("x")); cmd != nil {
		t.Error("a key other than o or c started a save")
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "not saved") {
		t.Errorf("dirty = %v, status = %q; want the cancel shown and the edit kept", m.dirty, m.statusMsg)
	}
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	copyPath := filepath.Join(t.TempDir(), "copy.csv")
	m.input.SetValue(copyPath)
	_, save := m.handleKey(keyEnter())
	runCmd(t, m, save)
	if got := readFile(t, copyPath); got != "h\nEDIT\n" {
		t.Errorf("copy = %q, want the edit (%s)", got, m.statusMsg)
	}
	for _, p := range []string{path, other} {
		if got := readFile(t, p); got != "h\na\n" {
			t.Errorf("%s = %q, want it untouched", p, got)
		}
	}
	if !m.dirty {
		t.Error("the edit counts as saved, but only a copy was")
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Errorf("after the copy, w no longer asks about the hard-linked file (mode %v)", m.mode)
	}
}

// TestSave_HardLinkRemovedSinceTheRefusal covers the other name removed
// after the refusal: removing a name changes neither the size nor the
// modification time, so the file still looked like the refused one. The
// refusal is forgotten, by the next autosave and by "w".
func TestSave_HardLinkRemovedSinceTheRefusal(t *testing.T) {
	refuse := func(t *testing.T) (string, *Model) {
		t.Helper()
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		other := filepath.Join(filepath.Dir(path), "other.csv")
		hardLink(t, path, other)
		editAndAutosave(t, m, 0, 0, "a", "EDIT")
		if got := readFile(t, path); got != "h\na\n" || !strings.Contains(m.statusMsg, "hard link") {
			t.Fatalf("file = %q, status = %q; want the save refused for the hard link", got, m.statusMsg)
		}
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
		return path, m
	}
	t.Run("autosave", func(t *testing.T) {
		path, m := refuse(t)
		editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
		if got := readFile(t, path); got != "h\nAGAIN\n" {
			t.Errorf("file = %q, want the edit saved (%s)", got, m.statusMsg)
		}
	})
	t.Run("w", func(t *testing.T) {
		path, m := refuse(t)
		_, save := m.handleKey(key("w"))
		if m.mode == modeConfirmConflict {
			t.Fatal("w still asks about a file with no other name now")
		}
		runCmd(t, m, save)
		if got := readFile(t, path); got != "h\nEDIT\n" {
			t.Errorf("file = %q, want the edit saved (%s)", got, m.statusMsg)
		}
	})
}

// TestSave_OneOfSeveralHardLinksRemoved covers a file with three names:
// removing one leaves it linked, so the refusal stands until the last
// other name goes.
func TestSave_OneOfSeveralHardLinksRemoved(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	dir := filepath.Dir(path)
	one, two := filepath.Join(dir, "one.csv"), filepath.Join(dir, "two.csv")
	hardLink(t, path, one)
	hardLink(t, path, two)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if err := os.Remove(one); err != nil {
		t.Fatal(err)
	}
	if save := edit(m, 0, 0, "EDIT", "AGAIN"); save != nil {
		t.Error("autosave resumed while the file still has another name")
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Errorf("w didn't ask about a file that still has another name (mode %v)", m.mode)
	}
	m.handleKey(key("x"))
	if err := os.Remove(two); err != nil {
		t.Fatal(err)
	}
	editAndAutosave(t, m, 0, 0, "AGAIN", "THIRD")
	if got := readFile(t, path); got != "h\nTHIRD\n" {
		t.Errorf("file = %q, want the edit saved once no other name is left (%s)", got, m.statusMsg)
	}
}

// TestSave_HardLinkAddedAfterOpening covers a second name made while
// csvless has the file open: after a save landed, and between an
// autosave's start and its run. The check is made as each save runs.
func TestSave_HardLinkAddedAfterOpening(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	editAndAutosave(t, m, 0, 0, "a", "FIRST")
	if got := readFile(t, path); got != "h\nFIRST\n" {
		t.Fatalf("first autosave = %q (%s)", got, m.statusMsg)
	}
	save := edit(m, 0, 0, "FIRST", "SECOND")
	if save == nil {
		t.Fatalf("the edit started no autosave: %s", m.statusMsg)
	}
	hardLink(t, path, filepath.Join(filepath.Dir(path), "other.csv"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nFIRST\n" || !strings.Contains(m.statusMsg, "hard link") {
		t.Errorf("file = %q, status = %q; want the save refused for the hard link", got, m.statusMsg)
	}
}

// TestSave_ReadOnlyAndHardLinked covers a file that is both: the
// question says both, and one "o" covers both rather than a second
// question after the first yes. Removing the other name leaves it
// read-only, still asked about.
func TestSave_ReadOnlyAndHardLinked(t *testing.T) {
	t.Run("o covers both", func(t *testing.T) {
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		m.width = 400
		other := filepath.Join(filepath.Dir(path), "other.csv")
		hardLink(t, path, other)
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		editAndAutosave(t, m, 0, 0, "a", "EDIT")
		if got := readFile(t, path); got != "h\na\n" {
			t.Fatalf("autosave replaced the file: %q", got)
		}
		if m.handleKey(key("w")); m.mode != modeConfirmConflict {
			t.Fatalf("w didn't ask (mode %v)", m.mode)
		}
		if frame := m.View().Content; !strings.Contains(frame, "read-only") || !strings.Contains(frame, "hard link") {
			t.Errorf("the question does not say both read-only and hard link:\n%s", frame)
		}
		_, save := m.handleKey(key("o"))
		runCmd(t, m, save)
		if got := readFile(t, path); got != "h\nEDIT\n" || m.dirty {
			t.Errorf("file = %q, dirty = %v; want one o to have saved (%s)", got, m.dirty, m.statusMsg)
		}
		if got := readFile(t, other); got != "h\na\n" {
			t.Errorf("the other name = %q, want the old contents", got)
		}
	})
	t.Run("link removed, still read-only", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			// Removing a read-only name clears the attribute, which
			// Windows keeps per file, not per name: the file left is
			// writable.
			t.Skip("Windows clears the read-only attribute of a hard-linked file removed")
		}
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		other := filepath.Join(filepath.Dir(path), "other.csv")
		hardLink(t, path, other)
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		editAndAutosave(t, m, 0, 0, "a", "EDIT")
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
		if save := edit(m, 0, 0, "EDIT", "AGAIN"); save != nil {
			t.Error("autosave resumed on a file that is still read-only")
		}
		if m.handleKey(key("w")); m.mode != modeConfirmConflict {
			t.Errorf("w didn't ask about a file that is still read-only (mode %v)", m.mode)
		}
	})
}

// TestSave_QuitPromptOnAHardLinkedFile covers q, then w, with the edits
// refused for a hard link: w reaches the question, "o" saves and quits,
// and any other key neither saves nor quits.
func TestSave_QuitPromptOnAHardLinkedFile(t *testing.T) {
	setup := func(t *testing.T) (string, string, *Model) {
		t.Helper()
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		other := filepath.Join(filepath.Dir(path), "other.csv")
		hardLink(t, path, other)
		editAndAutosave(t, m, 0, 0, "a", "EDIT")
		m.handleKey(key("q"))
		if m.handleKey(key("w")); m.mode != modeConfirmConflict {
			t.Fatalf("q, w didn't reach the question (mode %v)", m.mode)
		}
		return path, other, m
	}
	t.Run("o", func(t *testing.T) {
		path, other, m := setup(t)
		_, save := m.handleKey(key("o"))
		quit := runCmd(t, m, save)
		if quit == nil || !isQuit(quit) {
			t.Errorf("o saved but did not quit (%s)", m.statusMsg)
		}
		if got := readFile(t, path); got != "h\nEDIT\n" {
			t.Errorf("file = %q, want the edit", got)
		}
		if got := readFile(t, other); got != "h\na\n" {
			t.Errorf("the other name = %q, want the old contents", got)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		path, _, m := setup(t)
		if _, cmd := m.handleKey(key("x")); cmd != nil {
			t.Error("cancelling started a save or quit")
		}
		if got := readFile(t, path); got != "h\na\n" || !m.dirty {
			t.Errorf("file = %q, dirty = %v; want nothing saved", got, m.dirty)
		}
	})
}

// TestSave_WorkbookHardLinkedAsksFirst is the hard link case for an xlsx
// workbook, saved with w.
func TestSave_WorkbookHardLinkedAsksFirst(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	waitIndexed(t, m)
	m.width = 400
	path := m.savePath
	other := filepath.Join(filepath.Dir(path), "other.xlsx")
	hardLink(t, path, other)
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	_, save := m.handleKey(key("w"))
	runCmd(t, m, save)
	if got := workbookCell(t, path, "one", "A2"); got != "a" || !strings.Contains(m.statusMsg, "hard link") {
		t.Fatalf("A2 = %q, status = %q; want the save refused for the hard link", got, m.statusMsg)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := workbookCell(t, path, "one", "A2"); got != "EDIT" || m.dirty {
		t.Errorf("A2 = %q, dirty = %v; want o to have saved the edit (%s)", got, m.dirty, m.statusMsg)
	}
	if got := workbookCell(t, other, "one", "A2"); got != "a" {
		t.Errorf("the other name's A2 = %q, want the old value", got)
	}
}

// TestSave_SymlinkToAHardLinkedFile covers a symlink whose target has a
// second name: the target is what would be split, so it is asked about,
// and "o" writes the target, keeping the symlink.
func TestSave_SymlinkToAHardLinkedFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.csv")
	hardLink(t, target, other)
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, target, link)
	m := newTestModelOpening(t, link)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, target); got != "h\na\n" || !strings.Contains(m.statusMsg, "hard link") {
		t.Fatalf("target = %q, status = %q; want the save refused for the hard link", got, m.statusMsg)
	}
	m.handleKey(key("w"))
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, link, target)
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Errorf("target = %q, want o to have saved there (%s)", got, m.statusMsg)
	}
	if got := readFile(t, other); got != "h\na\n" {
		t.Errorf("the other name = %q, want the old contents", got)
	}
}

// TestSavePrompt_AsksOnceAboutAHardLinkedFile covers piped input saved to
// a hard-linked file typed at the "save to:" prompt: the question says
// so, and its "y" saves without a second question, breaking the link.
func TestSavePrompt_AsksOnceAboutAHardLinkedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.csv")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.csv")
	hardLink(t, path, other)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if cmd := saveVia(m, path); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard link") {
		t.Errorf("the question does not name the hard link:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\na\n" {
		t.Errorf("y did not save: %q (%s)", got, m.statusMsg)
	}
	if got := readFile(t, other); got != "old\n" {
		t.Errorf("the other name = %q, want the old contents", got)
	}
}

// TestSavePrompt_SavedFileHardLinkedLater covers piped input saved to a
// file that is then given a second name: the path looks like this
// session's own save, so the prompt asked nothing and the save was
// refused, to be typed and agreed to again.
func TestSavePrompt_SavedFileHardLinkedLater(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.csv")
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	runCmd(t, m, saveVia(m, path))
	hardLink(t, path, filepath.Join(dir, "other.csv"))
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	if cmd := saveVia(m, path); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question (%s)", m.mode, m.statusMsg)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard link") {
		t.Errorf("the question does not name the hard link:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("y did not save: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_RelativeSymlinkBehindADirectorySymlink covers a relative link
// reached through a directory symlink: "dl/link.csv" with dl a symlink
// to real/sub and link.csv pointing at "../data.csv" means
// real/data.csv. The temp file was made, and the directory synced, in
// the parent of dl instead (the path cleaned before it was resolved), so
// with that directory read-only the save failed, and on another file
// system its rename would.
func TestSave_RelativeSymlinkBehindADirectorySymlink(t *testing.T) {
	skipAsRoot(t)
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(realDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(realDir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join("..", "data.csv"), filepath.Join(realDir, "sub", "link.csv"))
	lex := filepath.Join(root, "lex")
	if err := os.Mkdir(lex, 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(realDir, "sub"), filepath.Join(lex, "dl"))
	readOnlyDir(t, lex)
	var synced []string
	oldDir := syncDir
	t.Cleanup(func() { syncDir = oldDir })
	syncDir = func(dir string) error {
		synced = append(synced, dir)
		return oldDir(dir)
	}
	m := newTestModelOpening(t, filepath.Join(lex, "dl", "link.csv"))

	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Fatalf("target = %q, want the edit saved there (%s)", got, m.statusMsg)
	}
	for _, dir := range synced {
		if info, err := os.Stat(dir); err != nil || !os.SameFile(info, mustStat(t, realDir)) {
			t.Errorf("synced %q, want the target's directory %q", dir, realDir)
		}
	}
	if len(synced) == 0 {
		t.Error("no directory was synced")
	}
	assertNoTempFiles(t, realDir)
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestSave_HardLinkedThenChangedOnDisk covers a file refused for its hard
// link and then rewritten through its other name: the question went on
// saying only "hard-linked", and its "o", refused as changed on disk,
// said so too, so a second "o" overwrote the outside change without the
// user ever being told of it. The question names the change. "o" can't
// save either: the session reads its rows from the file written over.
func TestSave_HardLinkedThenChangedOnDisk(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	writeInPlace(t, "other.csv", "h\nEXTERNAL CHANGE\n")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "changed on disk") || !strings.Contains(frame, "hard link") {
		t.Errorf("the question does not say the file changed on disk and is hard-linked:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nEXTERNAL CHANGE\n" {
		t.Errorf("file = %q, want the outside change kept (%s)", got, m.statusMsg)
	}
	if got, _ := m.overlay.Get(0, 0); got != "EDIT" {
		t.Errorf("the edit is %q, want it kept", got)
	}
	if frame := m.View().Content; !strings.Contains(frame, "changed by another program") || !strings.Contains(frame, "y: reopen") {
		t.Errorf("the screen doesn't ask to reopen:\n%s", frame)
	}
	if got := readFile(t, "other.csv"); got != "h\nEXTERNAL CHANGE\n" {
		t.Errorf("the other name = %q, want the outside change kept there", got)
	}
}

// TestSave_ChangedAgainAfterTheQuestion covers the yes to a refusal
// re-read before "w" asked: it covers only the version the question
// showed, so a change made after it is refused, not overwritten.
func TestSave_ChangedAgainAfterTheQuestion(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes("other.csv", later, later); err != nil {
		t.Fatal(err)
	}
	m.handleKey(key("w"))
	replaceFile(t, "test.csv", "h\nSECOND CHANGE\n")
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nSECOND CHANGE\n" {
		t.Errorf("file = %q, want the change made after the question kept (%s)", got, m.statusMsg)
	}
	if !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("status = %q, want the save refused as changed on disk", m.statusMsg)
	}
}

// TestSave_WAgainWhileTheOverwriteLands covers "w" pressed again after
// "o", once its save has put the file in place but before its result
// has arrived: the session's own new file was taken for a change made
// outside, and the question said "changed on disk".
func TestSave_WAgainWhileTheOverwriteLands(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	m.handleKey(key("w"))
	_, save := m.handleKey(key("o"))
	if save == nil {
		t.Fatal("o started no save")
	}
	msg := save()
	m.handleKey(key("w"))
	if frame := m.View().Content; strings.Contains(frame, "changed on disk") {
		t.Errorf("the session's own save is called a change on disk:\n%s", frame)
	}
	m.handleKey(key("x"))
	m.Update(msg)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want the o save to have landed (%s)", got, m.dirty, m.statusMsg)
	}
}

// TestSave_RefusalReasonChangesBeforeW covers a file refused as
// read-only, then made writable and given a hard link outside: the
// question went on saying read-only, and its "o" was then refused for
// the hard link, to be asked and agreed to again. The question says what
// the file is now, and one "o" saves.
func TestSave_RefusalReasonChangesBeforeW(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if err := os.Chmod("test.csv", 0o644); err != nil {
		t.Fatal(err)
	}
	hardLink(t, "test.csv", "other.csv")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	frame := m.View().Content
	if !strings.Contains(frame, "hard link") || strings.Contains(frame, "read-only") {
		t.Errorf("the question does not say the file is hard-linked (and no longer read-only):\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" {
		t.Errorf("file = %q, want one o to have saved (%s)", got, m.statusMsg)
	}
	if got := readFile(t, "other.csv"); got != "h\na\n" {
		t.Errorf("the other name = %q, want the old contents", got)
	}
}

// TestSave_RefusalReasonChangesBeforeW_LinkedToReadOnly is the other way
// round: refused for a hard link, then the other name removed and the
// file made read-only. The question warned of a link no longer there,
// and its "o" was then refused as read-only.
func TestSave_RefusalReasonChangesBeforeW_LinkedToReadOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if err := os.Remove("other.csv"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod("test.csv", 0o444); err != nil {
		t.Fatal(err)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	frame := m.View().Content
	if !strings.Contains(frame, "read-only") || strings.Contains(frame, "hard link") {
		t.Errorf("the question does not say the file is read-only (and no longer hard-linked):\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" {
		t.Errorf("file = %q, want one o to have saved (%s)", got, m.statusMsg)
	}
}

// TestSavePrompt_SaysAChangeOnDiskSinceTheRefusal covers piped input
// saved to out.csv, which is then replaced outside twice: once before a
// save there (refused), and again before the path is typed once more.
// The question said only "file exists", so its "y" overwrote the outside
// change without saying so.
func TestSavePrompt_SaysAChangeOnDiskSinceTheRefusal(t *testing.T) {
	t.Chdir(t.TempDir())
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	runCmd(t, m, saveVia(m, "out.csv"))
	replaceFile(t, "out.csv", "h\nFIRST\n")
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	save := saveVia(m, "out.csv")
	if m.mode == modeConfirmOverwrite {
		m.handleKey(key("y"))
		t.Fatal("setup: asked before the refusal")
	}
	runCmd(t, m, save)
	if got := readFile(t, "out.csv"); got != "h\nFIRST\n" {
		t.Fatalf("setup: the save was not refused: %q (%s)", got, m.statusMsg)
	}
	replaceFile(t, "out.csv", "h\nSECOND\n")
	if cmd := saveVia(m, "out.csv"); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "changed on disk") {
		t.Errorf("the question does not say the file changed on disk:\n%s", frame)
	}
	_, save = m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, "out.csv"); got != "h\nEDIT\n" {
		t.Errorf("y did not save: %q (%s)", got, m.statusMsg)
	}
}

// emptyLink makes link a symlink whose target reads as empty, which
// Linux won't make but a FUSE or NTFS file system can report.
func emptyLink(t *testing.T, link string) {
	t.Helper()
	symlink(t, "placeholder", link)
	old := readLink
	t.Cleanup(func() { readLink = old })
	readLink = func(path string) (string, error) {
		if path == link {
			return "", nil
		}
		return old(path)
	}
}

// TestSavePrompt_SymlinkToNothingAtAll covers a link whose target is
// empty: resolving it indexed the empty target and crashed csvless,
// losing every unsaved edit. The question shows, "y" fails with the
// edits kept, and they can then be saved elsewhere.
func TestSavePrompt_SymlinkToNothingAtAll(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	link := filepath.Join(dir, "link.csv")
	emptyLink(t, link)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	if cmd := saveVia(m, link); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question (%s)", m.mode, m.statusMsg)
	}
	if frame := m.View().Content; !strings.Contains(frame, "link.csv") {
		t.Errorf("the question does not name the link:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if !m.dirty || m.statusKind != statusError || !strings.Contains(m.statusMsg, "link.csv") {
		t.Errorf("dirty = %v, status = %q; want the edits kept and an error naming the link", m.dirty, m.statusMsg)
	}
	assertSymlink(t, link, "placeholder")
	assertNoTempFiles(t, dir)
	assertNoTempFiles(t, ".")
	runCmd(t, m, saveVia(m, "out.csv"))
	if got := readFile(t, "out.csv"); got != "h\nEDIT\n" {
		t.Errorf("out.csv = %q, want the kept edit (%s)", got, m.statusMsg)
	}
}

// TestSave_OpenedSymlinkToNothingAtAll is the same for the file opened:
// a link whose target reads as empty once csvless has it open (as the
// first or the second link of a chain). The autosave and "w" fail with
// the edits kept.
func TestSave_OpenedSymlinkToNothingAtAll(t *testing.T) {
	for name, second := range map[string]bool{"first link": false, "second link": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "data.csv")
			if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, "link.csv")
			empty := link
			if second {
				empty = filepath.Join(dir, "mid.csv")
				symlink(t, "mid.csv", link)
			}
			m := newTestModelOpening(t, func() string {
				if !second {
					symlink(t, "data.csv", link)
				} else {
					symlink(t, "data.csv", empty)
				}
				return link
			}())
			if err := os.Remove(empty); err != nil {
				t.Fatal(err)
			}
			emptyLink(t, empty)
			save := edit(m, 0, 0, "a", "EDIT")
			if save != nil {
				runCmd(t, m, save)
			}
			m.handleKey(key("w"))
			if frame := m.View().Content; !strings.Contains(frame, "save failed, symbolic link to an empty path") || !strings.Contains(frame, "w: try again") {
				t.Errorf("w doesn't ask about the failed save:\n%s", frame)
			}
			_, again := m.handleKey(key("w"))
			runCmd(t, m, again)
			_ = m.View()
			if !m.dirty || m.statusKind != statusError || !strings.Contains(m.statusMsg, "empty path") {
				t.Errorf("dirty = %v, status = %q; want the edits kept and the empty link named", m.dirty, m.statusMsg)
			}
			if got := readFile(t, target); got != "h\na\n" {
				t.Errorf("target = %q, want it untouched", got)
			}
		})
	}
}

// TestSave_AllowedReadOnlyThenHardLinked covers a read-only file the user
// said "o" to, which is later given a second name: the refusal and the
// question said "read-only" too, a reason already allowed. They name
// only the hard link, one "o" saves, and the edit after that autosaves.
func TestSave_AllowedReadOnlyThenHardLinked(t *testing.T) {
	m := allowReadOnly(t)
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	if want := "test.csv has other hard links; edits kept, not saved — w to overwrite it or save a copy"; m.statusMsg != want {
		t.Errorf("status = %q, want %q", m.statusMsg, want)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard-linked: test.csv") {
		t.Errorf("the question does not name only the hard link:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nAGAIN\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want one o to have saved (%s)", got, m.dirty, m.statusMsg)
	}
	editAndAutosave(t, m, 0, 0, "AGAIN", "THIRD")
	if got := readFile(t, "test.csv"); got != "h\nTHIRD\n" {
		t.Errorf("the next autosave did not land: %q (%s)", got, m.statusMsg)
	}
}

// allowReadOnly opens a read-only test.csv in a fresh working directory
// and answers "o" to its refusal, so read-only is allowed from then on.
func allowReadOnly(t *testing.T) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("setup: w didn't ask about the read-only file (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" {
		t.Fatalf("setup: o did not save: %q (%s)", got, m.statusMsg)
	}
	return m
}

// TestSave_AllowedReadOnlyHardLinkRemoved covers the hard link removed
// again: what is left, read-only, is allowed, so the refusal is
// forgotten, by "w" and by the next autosave.
func TestSave_AllowedReadOnlyHardLinkRemoved(t *testing.T) {
	for _, via := range []string{"w", "autosave"} {
		t.Run(via, func(t *testing.T) {
			m := allowReadOnly(t)
			hardLink(t, "test.csv", "other.csv")
			editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
			if err := os.Remove("other.csv"); err != nil {
				t.Fatal(err)
			}
			want := "h\nAGAIN\n"
			if via == "w" {
				_, save := m.handleKey(key("w"))
				if m.mode == modeConfirmConflict {
					t.Fatalf("w asked: %s", m.View().Content)
				}
				runCmd(t, m, save)
			} else {
				editAndAutosave(t, m, 0, 0, "AGAIN", "THIRD")
				want = "h\nTHIRD\n"
			}
			if got := readFile(t, "test.csv"); got != want {
				t.Errorf("file = %q, want %q (%s)", got, want, m.statusMsg)
			}
		})
	}
}

// TestSave_AllowedHardLinkThenReadOnly is the other way round: "o" to a
// hard-linked file, which is later made read-only and linked again. The
// question names only read-only.
func TestSave_AllowedHardLinkThenReadOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	m.width = 400
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	m.handleKey(key("w"))
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	hardLink(t, "test.csv", "again.csv")
	if err := os.Chmod("test.csv", 0o444); err != nil {
		t.Fatal(err)
	}
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	frame := m.View().Content
	if !strings.Contains(frame, "read-only: test.csv") || strings.Contains(frame, "hard link") {
		t.Errorf("the question does not name only read-only:\n%s", frame)
	}
}

// TestSave_AllowedReadOnlyThenChangedOnDisk covers a change on disk to a
// read-only file already allowed, through a hard link: the question says
// changed on disk and hard-linked, not read-only.
func TestSave_AllowedReadOnlyThenChangedOnDisk(t *testing.T) {
	m := allowReadOnly(t)
	m.width = 400
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	if err := os.Chmod("other.csv", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("other.csv", []byte("h\nEXTERNAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod("other.csv", 0o444); err != nil {
		t.Fatal(err)
	}
	m.handleKey(key("w"))
	if frame := m.View().Content; !strings.Contains(frame, "changed on disk, hard-linked: test.csv") {
		t.Errorf("the question does not say changed on disk and hard-linked only:\n%s", frame)
	}
}

// TestSavePrompt_AllowedReadOnlyThenHardLinked is the piped-input case:
// "y" at the save prompt to a read-only file, which is then given a
// second name. The next save there asks about the hard link only.
func TestSavePrompt_AllowedReadOnlyThenHardLinked(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("out.csv", []byte("old\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("out.csv", 0o644) })
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if saveVia(m, "out.csv"); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, "out.csv"); got != "h\na\n" {
		t.Fatalf("setup: y did not save: %q (%s)", got, m.statusMsg)
	}
	hardLink(t, "out.csv", "other.csv")
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	if saveVia(m, "out.csv"); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard-linked: out.csv") {
		t.Errorf("the question does not name only the hard link:\n%s", frame)
	}
	_, save = m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, "out.csv"); got != "h\nEDIT\n" {
		t.Errorf("y did not save: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_WorkbookAllowedReadOnlyThenHardLinked is the xlsx case, saved
// with w only.
func TestSave_WorkbookAllowedReadOnlyThenHardLinked(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	waitIndexed(t, m)
	m.width = 400
	path := m.savePath
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	_, save := m.handleKey(key("w"))
	runCmd(t, m, save)
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("setup: w didn't ask about the read-only file (mode %v)", m.mode)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	hardLink(t, path, filepath.Join(filepath.Dir(path), "other.xlsx"))
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "EDIT", value: "AGAIN"})
	_, save = m.handleKey(key("w"))
	runCmd(t, m, save)
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard-linked: ") || strings.Contains(frame, "read-only") {
		t.Errorf("the question does not name only the hard link:\n%s", frame)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := workbookCell(t, path, "one", "A2"); got != "AGAIN" {
		t.Errorf("A2 = %q, want one o to have saved (%s)", got, m.statusMsg)
	}
}

// TestSave_QuestionShowsTheTargetItAsksAbout covers a link pointed
// elsewhere while the question is open: the footer read the link at
// each redraw and showed the new target, while "o" could replace only
// the file found when the question opened. It keeps showing that file;
// "o" is then refused, and the next "w" shows the new target.
func TestSave_QuestionShowsTheTargetItAsksAbout(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"first.csv", "second.csv", "third.csv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("h\n"+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	repoint := func(name string) {
		t.Helper()
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		symlink(t, filepath.Join(dir, name), link)
	}
	repoint("first.csv")
	m := newTestModelOpening(t, link)
	repoint("second.csv")
	editAndAutosave(t, m, 0, 0, "first.csv", "EDIT")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	repoint("third.csv")
	frame := m.View().Content
	if !strings.Contains(frame, "second.csv") || strings.Contains(frame, "third.csv") {
		t.Errorf("the question does not show the file it was opened for:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	for _, name := range []string{"second.csv", "third.csv"} {
		if got := readFile(t, filepath.Join(dir, name)); got != "h\n"+name+"\n" {
			t.Errorf("%s = %q, want it untouched", name, got)
		}
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("dirty = %v, status = %q; want o refused as changed on disk", m.dirty, m.statusMsg)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("the next w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "third.csv") {
		t.Errorf("the next question does not show the new target:\n%s", frame)
	}
}

// TestSavePrompt_QuestionShowsTheTargetItAsksAbout is the save prompt's
// question: the link typed is pointed elsewhere while it is open.
func TestSavePrompt_QuestionShowsTheTargetItAsksAbout(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"first.csv", "second.csv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, filepath.Join(dir, "first.csv"), link)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if saveVia(m, link); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(dir, "second.csv"), link)
	frame := m.View().Content
	if !strings.Contains(frame, "first.csv") || strings.Contains(frame, "second.csv") {
		t.Errorf("the question does not show the file it was opened for:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, filepath.Join(dir, "second.csv")); got != "old\n" {
		t.Errorf("second.csv = %q, want it untouched", got)
	}
}

// TestSave_AnswerCoversOnlyTheFileAsked covers a link pointed from one
// hard-linked file to another while the question about the first is
// open: the "o" was recorded for the file the link then led to, so the
// second file's hard link was no longer named, by the refusal or the
// next question, and the next "o" split it without a word. The answer
// covers the file asked about; the second is asked about as hard-linked.
func TestSave_AnswerCoversOnlyTheFileAsked(t *testing.T) {
	for _, via := range []string{"w", "save prompt"} {
		t.Run(via, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"a.csv", "b.csv"} {
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, []byte("h\na\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				hardLink(t, p, filepath.Join(dir, "other-"+name))
			}
			link := filepath.Join(t.TempDir(), "link.csv")
			symlink(t, filepath.Join(dir, "a.csv"), link)
			var m *Model
			if via == "w" {
				m = newTestModelOpening(t, link)
				editAndAutosave(t, m, 0, 0, "a", "EDIT")
				if m.handleKey(key("w")); m.mode != modeConfirmConflict {
					t.Fatalf("w didn't ask (mode %v)", m.mode)
				}
			} else {
				m = newTestStdinModel(t, "h\nEDIT\n")
				m.width = 400
				if saveVia(m, link); m.mode != modeConfirmOverwrite {
					t.Fatalf("the save prompt didn't ask (mode %v)", m.mode)
				}
			}
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(dir, "b.csv"), link)
			answer := "o"
			if via != "w" {
				answer = "y"
			}
			_, save := m.handleKey(key(answer))
			runCmd(t, m, save)
			if !strings.Contains(m.statusMsg, "hard link") {
				t.Errorf("status = %q, want b.csv's hard link named", m.statusMsg)
			}
			if via == "w" {
				m.handleKey(key("w"))
			} else {
				saveVia(m, link)
			}
			if frame := m.View().Content; !strings.Contains(frame, "hard link") {
				t.Errorf("the next question does not name b.csv's hard link:\n%s", frame)
			}
			if got := readFile(t, filepath.Join(dir, "b.csv")); got != "h\na\n" {
				t.Errorf("b.csv = %q, want it untouched until asked about", got)
			}
		})
	}
}

// TestSave_FileReplacedWhileTheQuestionIsOpen covers a hard-linked file
// replaced outside, by another file with a second name, while the
// question about the first is open: "o" was recorded as a yes to hard
// links at that path before its save was refused, so the refusal and the
// next question no longer named the second file's link, and the next
// "o" split it without a word. A yes counts once the save it was given
// for lands.
func TestSave_FileReplacedWhileTheQuestionIsOpen(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	m.width = 400
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if err := os.WriteFile("b.csv", []byte("h\nB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hardLink(t, "b.csv", "b2.csv")
	if err := os.Rename("b.csv", "test.csv"); err != nil {
		t.Fatal(err)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if !strings.Contains(m.statusMsg, "changed on disk") || !strings.Contains(m.statusMsg, "hard link") {
		t.Errorf("status = %q, want the change and the new file's hard link named", m.statusMsg)
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard-linked") {
		t.Errorf("the next question does not name the new file's hard link:\n%s", frame)
	}
	if got := readFile(t, "b2.csv"); got != "h\nB\n" {
		t.Errorf("b2.csv = %q, want it untouched", got)
	}
	if got := readFile(t, "test.csv"); got != "h\nB\n" {
		t.Errorf("test.csv = %q, want the outside file kept", got)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" || m.dirty {
		t.Errorf("test.csv = %q, dirty = %v; want the second o, asked about B, to save (%s)", got, m.dirty, m.statusMsg)
	}
	hardLink(t, "test.csv", "again.csv")
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	if got := readFile(t, "test.csv"); got != "h\nAGAIN\n" {
		t.Errorf("the yes that landed was not recorded: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_HardLinkAddedWhileTheSaveSyncs covers a second name made by
// another program while the save syncs its temp file, after the check
// and before the rename: the save went ahead and split the names.
func TestSave_HardLinkAddedWhileTheSaveSyncs(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		syncFile = old
		hardLink(t, "test.csv", "other.csv")
		return old(f)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, "test.csv"); got != "h\na\n" || !strings.Contains(m.statusMsg, "hard link") {
		t.Errorf("file = %q, status = %q; want the save refused for the hard link", got, m.statusMsg)
	}
	assertNoTempFiles(t, ".")
	m.width = 400
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "hard-linked") {
		t.Errorf("the question does not name the hard link:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, "other.csv"); got != "h\na\n" {
		t.Errorf("other.csv = %q, want the old contents", got)
	}
	if got := readFile(t, "test.csv"); got != "h\nEDIT\n" {
		t.Errorf("test.csv = %q, want o to have saved (%s)", got, m.statusMsg)
	}
}

// TestSave_LinkRepointedWhileTheSaveRuns covers the opened link pointed
// at another file while the save is written: it went on to replace the
// file the link had led to, and said saved, though the link now opens a
// file without the edit. It is refused as changed on disk, with the
// edits kept and neither file touched.
func TestSave_LinkRepointedWhileTheSaveRuns(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.csv"), filepath.Join(dir, "second.csv")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte("h\na\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, first, link)
	m := newTestModelOpening(t, link)
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		syncFile = old
		if err := os.Remove(link); err != nil {
			t.Error(err)
		}
		symlink(t, second, link)
		return old(f)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	for _, p := range []string{first, second} {
		if got := readFile(t, p); got != "h\na\n" {
			t.Errorf("%s = %q, want it untouched", p, got)
		}
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("dirty = %v, status = %q; want the save refused as changed on disk", m.dirty, m.statusMsg)
	}
	assertNoTempFiles(t, dir)
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "second.csv") {
		t.Errorf("the question does not name the file the link leads to now:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	assertSymlink(t, link, second)
	if got := readFile(t, second); got != "h\nEDIT\n" {
		t.Errorf("second = %q, want o to have saved there (%s)", got, m.statusMsg)
	}
}

// TestSavePrompt_DanglingLinkRepointedBeforeYes covers a link to a
// missing file, pointed at another missing file while the question about
// the first is open: "y" created the second, which no question named.
// It is refused, and the next question names the second.
func TestSavePrompt_DanglingLinkRepointedBeforeYes(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, filepath.Join(dir, "one.csv"), link)
	m := newTestStdinModel(t, "h\na\n")
	m.width = 400
	if saveVia(m, link); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(dir, "two.csv"), link)
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	for _, name := range []string{"one.csv", "two.csv"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was created", name)
		}
	}
	if saveVia(m, link); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "two.csv") {
		t.Errorf("the next question does not name the new target:\n%s", frame)
	}
}

// TestSave_CopyToTheSameFileSpelledDifferently covers "c" from a refused
// save, to the same file under another spelling ("./test.csv", its
// absolute path): the yes to it was refused as a change on disk, since
// the permit compared the path as typed, and the two spellings then
// refused each other's yes, so the edits could not be saved there.
func TestSave_CopyToTheSameFileSpelledDifferently(t *testing.T) {
	for name, linked := range map[string]bool{"read-only": false, "hard-linked": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
			m := newTestModelOpening(t, "test.csv")
			spelling := "./test.csv"
			if linked {
				hardLink(t, "test.csv", "other.csv")
				spelling = filepath.Join(dir, "test.csv")
			} else if err := os.Chmod("test.csv", 0o444); err != nil {
				t.Fatal(err)
			}
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			m.handleKey(key("w"))
			m.handleKey(key("c"))
			m.input.SetValue(spelling)
			if m.handleKey(keyEnter()); m.mode != modeConfirmOverwrite {
				t.Fatalf("mode = %v, want the overwrite question", m.mode)
			}
			if frame := m.View().Content; strings.Contains(frame, "→") {
				t.Errorf("the question shows a plain file as a symlink:\n%s", frame)
			}
			_, save := m.handleKey(key("y"))
			runCmd(t, m, save)
			if got := readFile(t, "test.csv"); got != "h\nEDIT\n" {
				t.Errorf("file = %q, want y to have saved (%s)", got, m.statusMsg)
			}
		})
	}
}

// TestSave_FileReplacedWhileTheSaveSyncs covers the file replaced by
// another program while the save syncs: the save is refused as changed
// on disk, and the other program's file is kept.
func TestSave_FileReplacedWhileTheSaveSyncs(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		syncFile = old
		replaceFile(t, path, "h\nOUTSIDE\n")
		return old(f)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\nOUTSIDE\n" || !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("file = %q, status = %q; want the outside file kept and the save refused", got, m.statusMsg)
	}
}

// TestSave_LinkLoopMadeWhileTheSaveSyncs covers the opened link turned
// into a loop while the save syncs: the save fails with the loop named
// and the edits kept, rather than a refusal of no file in particular.
func TestSave_LinkLoopMadeWhileTheSaveSyncs(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "data.csv")
	if err := os.WriteFile(target, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.csv")
	symlink(t, "data.csv", link)
	m := newTestModelOpening(t, link)
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		syncFile = old
		if err := os.Remove(link); err != nil {
			t.Error(err)
		}
		symlink(t, "link.csv", link)
		return old(f)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if !m.dirty || !strings.Contains(m.statusMsg, "symbolic links") {
		t.Errorf("dirty = %v, status = %q; want the edits kept and the loop named", m.dirty, m.statusMsg)
	}
	if got := readFile(t, target); got != "h\na\n" {
		t.Errorf("target = %q, want it untouched", got)
	}
}

// TestSave_DanglingLinkRepointedAfterTheRefusal covers an opened link
// whose target was deleted (refused), then pointed at another missing
// file before "w". The refusal is kept for the file the save found, so
// the first "w" may try once more and be refused (the documented limit
// for a link pointed elsewhere); the question then names the file the
// link leads to now, never the stale one, and "o" creates it.
func TestSave_DanglingLinkRepointedAfterTheRefusal(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.csv")
	if err := os.WriteFile(first, []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.csv")
	symlink(t, first, link)
	m := newTestModelOpening(t, link)
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	second := filepath.Join(dir, "second.csv")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, second, link)
	if _, save := m.handleKey(key("w")); m.mode != modeConfirmConflict {
		if save == nil {
			t.Fatalf("w neither asked nor saved: %s", m.statusMsg)
		}
		runCmd(t, m, save)
		if _, err := os.Stat(second); err == nil {
			t.Fatal("w created second.csv without asking")
		}
		if m.handleKey(key("w")); m.mode != modeConfirmConflict {
			t.Fatalf("w didn't ask (mode %v)", m.mode)
		}
	}
	if frame := m.View().Content; !strings.Contains(frame, "second.csv") {
		t.Errorf("the question does not name the file the link leads to now:\n%s", frame)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, second); got != "h\nEDIT\n" {
		t.Errorf("second = %q, want o to have created it (%s)", got, m.statusMsg)
	}
}

// TestSave_MadeReadOnlyWhileTheSaveSyncs covers the file made read-only
// while the save syncs: chmod keeps the size and modification time, so
// the file looked unchanged and was replaced without asking.
func TestSave_MadeReadOnlyWhileTheSaveSyncs(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		syncFile = old
		if err := os.Chmod(path, 0o444); err != nil {
			t.Error(err)
		}
		return old(f)
	}
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\na\n" || !strings.Contains(m.statusMsg, "read-only") {
		t.Errorf("file = %q, status = %q; want the save refused as read-only", got, m.statusMsg)
	}
}

// TestSave_QueuedOverwriteKeepsWhatWasAnswered covers an "o" to a
// hard-linked file queued behind a running copy, with the file made
// read-only before the "o" runs: an edit's autosave check re-read the
// refusal and changed the queued save's permit in place, so the "o"
// covered read-only too and replaced the file without asking about it.
func TestSave_QueuedOverwriteKeepsWhatWasAnswered(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue("copy.csv")
	_, copySave := m.handleKey(keyEnter())
	if copySave == nil {
		t.Fatal("the copy started no save")
	}
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	if _, cmd := m.handleKey(key("o")); cmd != nil {
		t.Fatal("the o did not wait behind the running copy")
	}
	if err := os.Chmod("test.csv", 0o444); err != nil {
		t.Fatal(err)
	}
	if cmd := edit(m, 0, 0, "EDIT", "AGAIN"); cmd != nil {
		t.Fatal("the edit started an autosave though the file is refused")
	}
	queued := runCmd(t, m, copySave)
	if queued == nil {
		t.Fatalf("the queued o did not start: %s", m.statusMsg)
	}
	runCmd(t, m, queued)
	if got := readFile(t, "test.csv"); got != "h\na\n" || !strings.Contains(m.statusMsg, "read-only") {
		t.Errorf("file = %q, status = %q; want the o refused as read-only, which it wasn't asked about", got, m.statusMsg)
	}
}

// TestSave_SuccessRecordedForTheFileWritten covers an "o" pressed while
// the link led elsewhere, its save running once the link led back to the
// file asked about: the save landed there, but was recorded under the
// file the link led to at the key press, so the refusal of the file
// written stayed and its next autosave was refused for nothing.
func TestSave_SuccessRecordedForTheFileWritten(t *testing.T) {
	dir := t.TempDir()
	target, elsewhere := filepath.Join(dir, "data.csv"), filepath.Join(dir, "x.csv")
	for _, p := range []string{target, elsewhere} {
		if err := os.WriteFile(p, []byte("h\na\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hardLink(t, target, filepath.Join(dir, "other.csv"))
	link := filepath.Join(t.TempDir(), "link.csv")
	repoint := func(to string) {
		t.Helper()
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		symlink(t, to, link)
	}
	repoint(target)
	m := newTestModelOpening(t, link)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	repoint(elsewhere)
	_, save := m.handleKey(key("o"))
	repoint(target)
	runCmd(t, m, save)
	if got := readFile(t, target); got != "h\nEDIT\n" {
		t.Fatalf("setup: o did not save the file asked about: %q (%s)", got, m.statusMsg)
	}
	editAndAutosave(t, m, 0, 0, "EDIT", "AGAIN")
	if got := readFile(t, target); got != "h\nAGAIN\n" {
		t.Errorf("the next autosave was refused: %q (%s)", got, m.statusMsg)
	}
	if got := readFile(t, elsewhere); got != "h\na\n" {
		t.Errorf("x.csv = %q, want it untouched", got)
	}
}

// TestSavePrompt_PathMadeASymlinkBeforeTheResultArrives covers piped
// input saved to out.csv, which is turned into a symlink to another file
// after the save landed and before its result was handled: the result
// was recorded under the file the link led to by then, so a later save
// typed to that file, which this session never wrote, was not asked
// about and replaced it.
func TestSavePrompt_PathMadeASymlinkBeforeTheResultArrives(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("victim.csv", []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestStdinModel(t, "h\na\n")
	save := saveVia(m, "out.csv")
	if save == nil {
		t.Fatal("the save to a new file did not start")
	}
	msg := save()
	if err := os.Remove("out.csv"); err != nil {
		t.Fatal(err)
	}
	symlink(t, "victim.csv", "out.csv")
	m.Update(msg)
	if saveVia(m, "victim.csv"); m.mode != modeConfirmOverwrite {
		t.Errorf("a save to victim.csv, which this session never wrote, was not asked about (mode %v)", m.mode)
	}
	if got := readFile(t, "victim.csv"); got != "keep\n" {
		t.Errorf("victim.csv = %q, want it untouched", got)
	}
}
