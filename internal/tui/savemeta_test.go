package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// TestSave_KeepsTheFileMode covers the mode of a file saved over: a save
// writes a temp file and renames it into place, and os.CreateTemp makes
// it 0600, so every save left a 0644 or 0640 file readable only by its
// owner.
func TestSave_KeepsTheFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits beyond read-only")
	}
	t.Run("csv", func(t *testing.T) {
		path, m := newTestModelAt(t, "test.csv", "h\na\n")
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
		runCmd(t, m, save)
		if got := readFile(t, path); got != "h\nEDIT\n" {
			t.Fatalf("file = %q, want the edit saved", got)
		}
		if got := fileMode(t, path); got != 0o640 {
			t.Errorf("mode after save = %o, want 0640", got)
		}
	})
	t.Run("xlsx", func(t *testing.T) {
		m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
		path := m.savePath
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
		runCmd(t, m, m.startSaveWorkbook(path, nil))
		if m.dirty {
			t.Fatalf("the workbook was not saved: %s", m.statusMsg)
		}
		if got := fileMode(t, path); got != 0o640 {
			t.Errorf("mode after save = %o, want 0640", got)
		}
	})
}

// TestSave_NewFileGetsTheUsualMode covers saving to a path with no file:
// the new file should get the mode any program creating it gets (0666
// less the umask), not os.CreateTemp's 0600.
func TestSave_NewFileGetsTheUsualMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits beyond read-only")
	}
	_, m := newTestModelAt(t, "test.csv", "h\na\n")
	dir := t.TempDir()
	ref := filepath.Join(dir, "ref")
	f, err := os.OpenFile(ref, os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if fileMode(t, ref) == 0o600 {
		t.Skip("with umask 077 a new file is 0600 either way")
	}
	path := filepath.Join(dir, "copy.csv")
	runCmd(t, m, m.startSave(path))
	if got, want := fileMode(t, path), fileMode(t, ref); got != want {
		t.Errorf("new file's mode = %o, want %o (0666 less the umask)", got, want)
	}
}

// TestSave_ReadOnlyFileAsksFirst covers a file without write permission
// in a directory that has it: renaming over the file needs only the
// directory's permission, so autosave replaced a 0444 file without a
// word. Now the save is refused like a file changed on disk, and "w"
// asks before overwriting it; the file stays read-only.
func TestSave_ReadOnlyFileAsksFirst(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\na\n" {
		t.Fatalf("autosave replaced the read-only file: %q", got)
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "read-only") {
		t.Errorf("dirty = %v, status = %q; want the edit kept and the footer to say the file is read-only", m.dirty, m.statusMsg)
	}
	if _, cmd := m.Update(editorFinishedMsg{row: 0, col: 0, original: "EDIT", value: "AGAIN"}); cmd != nil {
		t.Error("an edit after the refusal started another save")
	}
	// The footer kept saying why: an edit after the refusal said the
	// file had changed on disk instead.
	if !strings.Contains(m.statusMsg, "read-only") {
		t.Errorf("status after another edit = %q, want it to still say read-only", m.statusMsg)
	}
	if _, cmd := m.handleKey(key("w")); cmd != nil || m.mode != modeConfirmConflict {
		t.Fatalf("w started a save or didn't ask (mode %v)", m.mode)
	}
	if frame := m.View().Content; !strings.Contains(frame, "read-only") {
		t.Errorf("the question does not say the file is read-only:\n%s", frame)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nAGAIN\n" {
		t.Errorf("o did not overwrite the read-only file: %q", got)
	}
	if runtime.GOOS != "windows" {
		if got := fileMode(t, path); got != 0o444 {
			t.Errorf("mode after overwriting = %o, want 0444 kept", got)
		}
	}
	// Once told to overwrite it, autosave doesn't ask again.
	_, save = m.Update(editorFinishedMsg{row: 0, col: 0, original: "AGAIN", value: "THIRD"})
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nTHIRD\n" {
		t.Errorf("the next autosave did not land: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_SyncsBeforeAndAfterTheRename covers durability: a save only
// closed the temp file and renamed it, so after a power loss the file
// could be empty or the old one, though the footer said saved. The temp
// file must reach the disk before the rename, and the directory entry
// after it.
func TestSave_SyncsBeforeAndAfterTheRename(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	var events []string
	oldFile, oldDir := syncFile, syncDir
	t.Cleanup(func() { syncFile, syncDir = oldFile, oldDir })
	syncFile = func(f *os.File) error {
		events = append(events, "file:"+readFile(t, path))
		return oldFile(f)
	}
	syncDir = func(dir string) error {
		if dir != filepath.Dir(path) {
			t.Errorf("synced directory %q, want %q", dir, filepath.Dir(path))
		}
		events = append(events, "dir:"+readFile(t, path))
		return oldDir(dir)
	}
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	want := []string{"file:h\na\n", "dir:h\nEDIT\n"}
	if strings.Join(events, "|") != strings.Join(want, "|") {
		t.Errorf("sync order = %q, want the temp file synced before the rename and the directory after", events)
	}
}

// readOnlyFile is a 0444 file at name in a fresh directory.
func readOnlyFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("old\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	return path
}

// TestSave_PromptAsksOnceAboutAReadOnlyFile covers piped input saved to a
// read-only file typed at the "save to:" prompt. The question said only
// that the file existed, and its "y" was then refused as read-only, so
// the path had to be typed and agreed to a second time; a "w" at the
// quit prompt had been used up by then, and the session stayed open.
func TestSave_PromptAsksOnceAboutAReadOnlyFile(t *testing.T) {
	path := readOnlyFile(t, "ro.csv")
	m := newTestStdinModel(t, "h\na\n")
	m.handleKey(key("w"))
	m.input.SetValue(path)
	m.handleKey(keyEnter())
	if m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	m.width = 400
	if frame := m.View().Content; !strings.Contains(frame, "read-only") {
		t.Errorf("the question does not say the file is read-only:\n%s", frame)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\na\n" {
		t.Errorf("y did not overwrite the read-only file: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_CopyToReadOnlyFileSaysHowToRetry covers "c" to a read-only
// file. The footer said "w to overwrite it", but w asks about the
// session's own file, not the copy's.
func TestSave_CopyToReadOnlyFileSaysHowToRetry(t *testing.T) {
	_, m := newTestModelAt(t, "test.csv", "h\na\n")
	path := readOnlyFile(t, "ro.csv")
	runCmd(t, m, m.startSave(path))
	if got := readFile(t, path); got != "old\n" {
		t.Fatalf("the copy replaced the read-only file: %q", got)
	}
	if !strings.Contains(m.statusMsg, "read-only") || strings.Contains(m.statusMsg, "w to overwrite") {
		t.Errorf("status = %q, want it to say the file is read-only without pointing at w", m.statusMsg)
	}
}

// TestSave_WriteAllowedSinceTheRefusal covers a read-only file made
// writable (chmod u+w) after its save was refused: a mode change keeps
// the size and modification time, so "w" went on asking about a
// read-only file that no longer was one.
func TestSave_WriteAllowedSinceTheRefusal(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	_, save = m.handleKey(key("w"))
	if m.mode == modeConfirmConflict {
		t.Fatal("w still asks about a file that is writable now")
	}
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("file = %q, want the edit saved", got)
	}
}

// TestSave_PromptAsksAboutASavedFileMadeReadOnly covers piped input saved
// to a file, which is then made read-only outside: a mode change keeps
// the file looking like this session's own save, so the prompt asked
// nothing and the save was refused, to be typed and agreed to again.
func TestSave_PromptAsksAboutASavedFileMadeReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.csv")
	m := newTestStdinModel(t, "h\na\n")
	runCmd(t, m, m.startSave(path))
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	m.handleKey(key("w"))
	m.input.SetValue(path)
	if m.handleKey(keyEnter()); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question (%s)", m.mode, m.statusMsg)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("y did not overwrite the read-only file: %q (%s)", got, m.statusMsg)
	}
}

// TestSave_AutosaveResumesOnceWritable covers a refused read-only file
// made writable outside: only "w" noticed, and autosave went on saying
// the file was read-only and not saving.
func TestSave_AutosaveResumesOnceWritable(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	_, save = m.Update(editorFinishedMsg{row: 0, col: 0, original: "EDIT", value: "AGAIN"})
	if save == nil {
		t.Fatalf("autosave stayed off: %s", m.statusMsg)
	}
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nAGAIN\n" {
		t.Errorf("file = %q, want the edit saved", got)
	}
}

// TestSave_ChangedOnDiskToAReadOnlyFile covers a file replaced outside
// by a read-only one: the conflict question's "o" was then refused as
// read-only, and the question had to be answered twice.
func TestSave_ChangedOnDiskToAReadOnlyFile(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\nb\n")
	replaceFile(t, path, "h\nOTHER\nb\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	_, save := m.Update(editorFinishedMsg{row: 1, col: 0, original: "b", value: "EDIT"})
	runCmd(t, m, save)
	m.handleKey(key("w"))
	m.width = 400
	if frame := m.View().Content; !strings.Contains(frame, "read-only") {
		t.Errorf("the question does not say the file is read-only:\n%s", frame)
	}
	_, save = m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\na\nEDIT\n" {
		t.Errorf("o did not overwrite the file: %q (%s)", got, m.statusMsg)
	}
}
