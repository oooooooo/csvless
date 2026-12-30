package tui

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
)

// newTestFilesModel opens contents as separate CSV files in one session,
// as `csvless a.csv b.csv` does, and waits until every file is open and
// indexed so a test's gt lands immediately. A file whose content starts
// with "1" is treated as having no header row.
func newTestFilesModel(t *testing.T, contents ...string) (paths []string, m *Model) {
	t.Helper()
	// Relative names, as typed on a command line, keep the footer from
	// shortening them, so a test can see the whole name there.
	t.Chdir(t.TempDir())
	for i, c := range contents {
		p := string(rune('a'+i)) + ".csv"
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		paths = append(paths, p)
	}
	noHeader := func(f *csvindex.File) bool {
		row, _ := f.Row(0)
		return len(row) > 0 && row[0] == "1"
	}
	set, err := fileset.Open(paths, csvindex.Options{}, noHeader)
	if err != nil {
		t.Fatalf("fileset.Open: %v", err)
	}
	t.Cleanup(func() { _ = set.Close() })

	deadline := time.Now().Add(2 * time.Second)
	for i := range paths {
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

	m = NewFiles(set, true, false, false)
	m.width, m.height = 80, 10
	m.indexingDone = true
	return paths, m
}

// TestNewFiles_SwitchingFilesSwitchesNamePathAndHeader covers what a CSV
// file carries that an xlsx sheet doesn't: its own name in the footer,
// its own save path, and its own header detection.
func TestNewFiles_SwitchingFilesSwitchesNamePathAndHeader(t *testing.T) {
	paths, m := newTestFilesModel(t, "name\nx\n", "1\n2\n")

	if m.filename != paths[0] || m.savePath != paths[0] || m.headerRows != 1 {
		t.Fatalf("start: filename=%q savePath=%q headerRows=%d", m.filename, m.savePath, m.headerRows)
	}

	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 1 {
		t.Fatalf("after gt, sheetIndex = %d, want 1", m.sheetIndex)
	}
	if m.filename != paths[1] || m.savePath != paths[1] {
		t.Errorf("after gt: filename=%q savePath=%q, want both %q", m.filename, m.savePath, paths[1])
	}
	if m.headerRows != 0 {
		t.Errorf("after gt: headerRows = %d, want 0 (b.csv starts with data)", m.headerRows)
	}
}

// TestNewFiles_FooterShowsFileNameOnly covers the footer's "file:Sheet"
// form, which for separate files would repeat the path as its own sheet
// name.
func TestNewFiles_FooterShowsFileNameOnly(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\n1\n", "h\n2\n")

	name := paths[0]
	footer := stripANSI(m.View().Content)
	if !strings.Contains(footer, name) {
		t.Fatalf("view does not show %q:\n%s", name, footer)
	}
	if strings.Contains(footer, name+":") {
		t.Errorf("footer shows %q as file:sheet:\n%s", name, footer)
	}
}

// TestNewFiles_AutosaveWritesCurrentFile covers an edit after switching
// files: it has to land in the file on screen, not the first one.
func TestNewFiles_AutosaveWritesCurrentFile(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.switchSheet(1, 1)

	_, cmd := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "B"})
	runCmd(t, m, cmd)

	if got, _ := os.ReadFile(paths[1]); string(got) != "h\nB\n" {
		t.Errorf("b.csv = %q, want %q", got, "h\nB\n")
	}
	if got, _ := os.ReadFile(paths[0]); string(got) != "h\na\n" {
		t.Errorf("a.csv = %q, want it untouched", got)
	}
}

// TestUpdate_SaveResultClearsDirtyOfTheFileSaved covers a save that
// finishes after the reader has moved to another file and edited it: the
// result must clear the saved file's dirty flag, not the current file's,
// or quitting would drop the current file's edit without asking.
func TestUpdate_SaveResultClearsDirtyOfTheFileSaved(t *testing.T) {
	_, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	save := m.startSave(m.savePath)

	m.switchSheet(1, 1)
	m.overlay.Set(0, 0, "B")
	m.dirty = true

	m.Update(save())
	if !m.dirty {
		t.Error("saving a.csv cleared b.csv's dirty flag")
	}
	if m.sheetDirty[0] {
		t.Error("a.csv is still marked dirty after its save finished")
	}
}

// TestNewFiles_SaysFileNotSheet covers the words on screen: with several
// CSV files open, what gt/gT moves between is a file, and calling it a
// sheet would send the reader looking for a workbook that isn't there.
func TestNewFiles_SaysFileNotSheet(t *testing.T) {
	_, m := newTestFilesModel(t, "h\n1\n", "h\n2\n")

	m.pendingSheet = 1
	if view := stripANSI(m.View().Content); !strings.Contains(view, "loading file...") {
		t.Errorf("footer while switching does not say %q:\n%s", "loading file...", view)
	}
	m.pendingSheet = -1

	m.mode = modeHelp
	m.height = 100 // the whole help on one screen
	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "Files") || strings.Contains(view, "Sheets") {
		t.Errorf("help lists the open files under the wrong heading:\n%s", view)
	}
}

// TestNewFiles_DueAutosaveRunsOnReturn covers an autosave a file missed
// while it was not on screen: an edit made while it was still indexing
// whose indexing finished while another file was shown (no tick then
// looks at it), or an $EDITOR result that arrived after switching away.
// Its edits stayed unsaved after returning to it, unlike every other
// CSV edit.
func TestNewFiles_DueAutosaveRunsOnReturn(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.switchSheet(1, 1)
	m.Update(editorFinishedMsg{sheet: 0, row: 0, col: 0, original: "a", value: "A"})

	m.handleKey(key("g"))
	_, cmd := m.handleKey(key("T"))
	if m.sheetIndex != 0 {
		t.Fatalf("sheetIndex = %d, want 0", m.sheetIndex)
	}
	if cmd == nil {
		t.Fatal("returning to a.csv started no save")
	}
	runCmd(t, m, cmd)
	if got, _ := os.ReadFile(paths[0]); string(got) != "h\nA\n" {
		t.Errorf("a.csv = %q, want %q", got, "h\nA\n")
	}
}

// TestNewFiles_DeferredQuitWaitsForTheTabStrip covers g pressed while q
// waits for a save: with several files, g keeps the file tab strip open
// until the next key picks one, but the mode stays normal, so the save
// landing quit under the strip.
func TestNewFiles_DeferredQuitWaitsForTheTabStrip(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.indexingDone = true
	m.overlay.Set(0, 0, "A")
	m.dirty = true
	save := m.startSave(paths[0])
	m.handleKey(key("q"))
	m.handleKey(key("g"))

	if _, cmd := m.Update(save()); cmd != nil && isQuit(cmd) {
		t.Fatal("quit with the file tab strip open")
	}
	if m.pending != "g" {
		t.Errorf("pending = %q, want the tab strip still waiting for a file", m.pending)
	}
}

// TestNewFiles_OtherFileDoesNotUndoACopySavedOverIt covers a.csv's edits
// saved as a copy over b.csv, also open: b.csv's next autosave wrote
// b.csv as it was opened, plus its own edit, over the copy. Its check
// took the copy for one of its own saves. Neither file kept a.csv's edits,
// yet both counted as saved and q quit. b.csv's save is now refused.
func TestNewFiles_OtherFileDoesNotUndoACopySavedOverIt(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.indexingDone = true
	replaceFile(t, paths[0], "h\nEXTERNAL\n")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, save)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue(paths[1])
	m.handleKey(keyEnter())
	_, copyA := m.handleKey(key("y"))
	runCmd(t, m, copyA)
	if got := readFile(t, paths[1]); got != "h\nEDIT A\n" {
		t.Fatalf("b.csv = %q after the copy, want EDIT A", got)
	}

	m.switchSheet(1, 1)
	_, save = m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B"})
	runCmd(t, m, save)
	if got := readFile(t, paths[1]); got != "h\nEDIT A\n" {
		t.Errorf("b.csv = %q, want the copy of a.csv's edits kept", got)
	}
	if !m.anyDirty() {
		t.Error("b.csv's refused edit counts as saved")
	}
}

// TestNewFiles_CopyChecksTheChangeItWasAllowedOver covers a copy allowed
// over b.csv after b.csv's save was refused, when b.csv changed again
// before the copy ran: the copy wrote over that newer change unchecked.
func TestNewFiles_CopyChecksTheChangeItWasAllowedOver(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.indexingDone = true
	replaceFile(t, paths[0], "h\nEXTERNAL A\n")
	_, a := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, a) // refused: a.csv is conflicted

	m.switchSheet(1, 1)
	_, b1 := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B1"})
	m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "EDIT B1", value: "EDIT B2"}) // waits
	replaceFile(t, paths[1], "h\nEXTERNAL B1\n")
	b2 := runCmd(t, m, b1) // refused; b.csv's waiting save starts

	m.switchSheet(-1, 1)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue(paths[1])
	m.handleKey(keyEnter())
	if m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	m.handleKey(key("y")) // waits, allowed over EXTERNAL B1
	replaceFile(t, paths[1], "h\nEXTERNAL B2\n")
	next := runCmd(t, m, b2) // refused, finding EXTERNAL B2; the copy starts
	for next != nil {
		next = runCmd(t, m, next)
	}
	if got := readFile(t, paths[1]); got != "h\nEXTERNAL B2\n" {
		t.Errorf("b.csv = %q, want the newer change kept", got)
	}
}

// TestNewFiles_CopyOverAnotherFilesOwnSave covers c naming another open
// file that this session saved and nothing has changed since: the copy
// was refused, as if that save had come from elsewhere.
func TestNewFiles_CopyOverAnotherFilesOwnSave(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	m.indexingDone = true
	m.switchSheet(1, 1)
	_, saveB := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B"})
	runCmd(t, m, saveB)
	m.switchSheet(-1, 1)
	replaceFile(t, paths[0], "h\nEXTERNAL A\n")
	_, saveA := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, saveA)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue(paths[1])
	_, copyA := m.handleKey(keyEnter())
	if copyA == nil {
		t.Fatalf("no save started (mode %v)", m.mode)
	}
	if msg := copyA().(saveResultMsg); msg.err != nil {
		t.Errorf("copy over b.csv: %v", msg.err)
	}
}

// TestNewFiles_FileOpenedAfterACopyOwnsIt covers b.csv first opened after
// a copy of a.csv's edits was saved over it: b.csv's buffer then holds
// that copy, yet its first autosave was refused, since the copy had been
// written from a.csv's buffer.
func TestNewFiles_FileOpenedAfterACopyOwnsIt(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, content := range map[string]string{"a.csv": "h\na\n", "b.csv": "h\nb\n"} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Not newTestFilesModel: that opens b.csv up front, and this needs it
	// opened only when switched to.
	set, err := fileset.Open([]string{"a.csv", "b.csv"}, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	m := NewFiles(set, true, false, false)
	m.width, m.height = 80, 10
	for !m.file.Indexed() {
		time.Sleep(time.Millisecond)
	}
	m.indexingDone = true

	replaceFile(t, "a.csv", "h\nEXTERNAL\n")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, save)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue("b.csv")
	m.handleKey(keyEnter())
	_, copyA := m.handleKey(key("y"))
	runCmd(t, m, copyA)

	m.switchSheet(1, 1)
	deadline := time.Now().Add(2 * time.Second)
	for m.sheetIndex != 1 || !m.file.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("b.csv never opened")
		}
		m.Update(tickMsg(time.Now()))
		time.Sleep(time.Millisecond)
	}
	if got, _ := m.file.Row(1); len(got) == 0 || got[0] != "EDIT A" {
		t.Fatalf("b.csv opened as %v, want the copy", got)
	}
	_, save = m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "EDIT A", value: "EDIT B"})
	if msg := save().(saveResultMsg); msg.err != nil {
		t.Errorf("b.csv's first save: %v", msg.err)
	}
}

// TestNewFiles_CopyOverwrittenLeavesItsSourceUnsaved covers a.csv's edits
// saved only as a copy over b.csv, which b.csv's own overwrite then
// replaced: a.csv's edits were in no file, yet a.csv still counted as
// saved and q quit without asking.
func TestNewFiles_CopyOverwrittenLeavesItsSourceUnsaved(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	replaceFile(t, paths[0], "h\nEXTERNAL A\n")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, save)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue(paths[1])
	m.handleKey(keyEnter())
	_, copyA := m.handleKey(key("y"))
	runCmd(t, m, copyA)

	m.switchSheet(1, 1)
	_, save = m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B"})
	runCmd(t, m, save) // refused: b.csv now holds a.csv's copy
	m.handleKey(key("w"))
	_, over := m.handleKey(key("o"))
	runCmd(t, m, over)
	if !m.anyDirty() {
		t.Errorf("a.csv's edits count as saved, but a.csv = %q and b.csv = %q", readFile(t, paths[0]), readFile(t, paths[1]))
	}
}

// TestNewFiles_CopiesNeverCountAsSaved covers a.csv's edits saved only as
// a copy, which later saves then replaced without anything noticing: over
// b.csv, which an outside program replaced before b.csv's own copy was
// saved elsewhere; or at a path whose directory symlink was pointed
// elsewhere before the copy ran, so it landed somewhere other than where
// it was recorded, and b.csv's copy was saved over it. Either way a.csv's
// edits were in no file, yet a.csv counted as saved and q quit. A copy
// no longer makes its buffer saved.
func TestNewFiles_CopiesNeverCountAsSaved(t *testing.T) {
	saveCopy := func(t *testing.T, m *Model, path string) {
		t.Helper()
		m.handleKey(key("w"))
		if m.mode != modeConfirmConflict {
			t.Fatalf("mode = %v, want the conflict question", m.mode)
		}
		m.handleKey(key("c"))
		m.input.SetValue(path)
		_, cmd := m.handleKey(keyEnter())
		if m.mode == modeConfirmOverwrite {
			_, cmd = m.handleKey(key("y"))
		}
		runCmd(t, m, cmd)
	}
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	replaceFile(t, paths[0], "h\nEXTERNAL A\n")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT A"})
	runCmd(t, m, save)
	saveCopy(t, m, paths[1])
	if got := readFile(t, paths[1]); got != "h\nEDIT A\n" {
		t.Fatalf("b.csv = %q, want the copy", got)
	}
	replaceFile(t, paths[1], "h\nEXTERNAL B\n")
	m.switchSheet(1, 1)
	_, save = m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 0, original: "b", value: "EDIT B"})
	runCmd(t, m, save)
	saveCopy(t, m, filepath.Join(t.TempDir(), "copy-b.csv"))
	if _, quit := m.handleKey(key("q")); quit != nil && isQuit(quit) {
		t.Errorf("q quit, but a.csv = %q and b.csv = %q", readFile(t, paths[0]), readFile(t, paths[1]))
	}
}

// TestNewFiles_RefusedSaveNamesItsFile covers a save refused after the
// user moved to another file: the footer showed "save failed: cell B2:
// ..." over b.csv, which has a B2 too, so it read as b's. Like vim and
// nano, a failed save now always names its file first, the only file
// open included.
func TestNewFiles_RefusedSaveNamesItsFile(t *testing.T) {
	const want = "a.csv: save failed: cell B2: '😀' (U+1F600) has no Shift_JIS code"
	t.Run("after moving to another file", func(t *testing.T) {
		_, m := newTestFilesModel(t, "h,x\n\x82\xa0,b\n", "h,x\n1,b\n")
		_, save := m.Update(editorFinishedMsg{sheet: 0, row: 0, col: 1, original: "b", value: "😀"})
		if save == nil {
			t.Fatalf("the edit started no save: %s", m.statusMsg)
		}
		m.handleKey(key("g"))
		m.handleKey(key("t"))
		if m.filename != "b.csv" {
			t.Fatalf("gt went to %q, want b.csv", m.filename)
		}
		runCmd(t, m, save)
		if m.statusMsg != want {
			t.Errorf("status = %q, want %q", m.statusMsg, want)
		}
		// At width 80 the reason is cut short; which file and which cell
		// must still show.
		if footer, named := stripANSI(m.View().Content), "a.csv: save failed: cell B2:"; !strings.Contains(footer, named) {
			t.Errorf("the footer at width %d doesn't show %q:\n%s", m.width, named, footer)
		}
	})
	t.Run("the only file open", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeSJIS(t, "a.csv", "h,x\n\x82\xa0,b\n")
		m := openWith(t, "a.csv", csvindex.EncodingAuto)
		m.width = 80
		editAndAutosave(t, m, 0, 1, "b", "😀")
		if m.statusMsg != want {
			t.Errorf("status = %q, want %q", m.statusMsg, want)
		}
	})
}

// TestUpdate_RefusedSaveFooterKeepsTheReason covers a failed save of a
// file under a long path: the file goes first in the footer, so its name
// only, or the path would push which cell and why out of an 80-column
// footer; and a save error that names the file itself isn't followed by
// the same path again.
func TestUpdate_RefusedSaveFooterKeepsTheReason(t *testing.T) {
	t.Run("a long path", func(t *testing.T) {
		t.Chdir(t.TempDir())
		dir := filepath.Join(strings.Repeat("d", 40), strings.Repeat("e", 40))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "a.csv")
		writeSJIS(t, path, "h,x\n\x82\xa0,b\n")
		m := openWith(t, path, csvindex.EncodingAuto)
		m.width = 80
		editAndAutosave(t, m, 0, 1, "b", "😀")
		if want := "a.csv: save failed: cell B2: '😀'"; !strings.Contains(stripANSI(m.View().Content), want) {
			t.Errorf("status %q; the footer doesn't show %q:\n%s", m.statusMsg, want, stripANSI(m.View().Content))
		}
	})
	t.Run("an error naming the file", func(t *testing.T) {
		_, m := newTestFilesModel(t, "h\na\n")
		m.Update(saveResultMsg{path: "a.csv", err: &fs.PathError{Op: "save", Path: "a.csv", Err: errLinkLoop}})
		if want := "a.csv: save failed: too many levels of symbolic links"; m.statusMsg != want {
			t.Errorf("status = %q, want %q", m.statusMsg, want)
		}
	})
}

// TestNewFiles_RefusedSaveNamesThePathWhenNamesMatch covers two files
// open with the same name: "a.csv: save failed" would not say which, so
// the notice names as much of the path as tells them apart, and no more,
// so a long shared directory doesn't push the reason out of the footer.
func TestNewFiles_RefusedSaveNamesThePathWhenNamesMatch(t *testing.T) {
	for _, tc := range []struct{ name, x, y, want string }{
		{"different directories", "x/a.csv", "y/a.csv", "x/a.csv"},
		{"a long shared directory", "long-shared-directory-name/of/the-data/x/a.csv", "long-shared-directory-name/of/the-data/y/a.csv", "x/a.csv"},
		{"one inside the other", "a.csv", "y/a.csv", "a.csv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, p := range []string{tc.x, tc.y} {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("h\n1\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			set, err := fileset.Open([]string{tc.x, tc.y}, csvindex.Options{}, func(*csvindex.File) bool { return false })
			if err != nil {
				t.Fatalf("fileset.Open: %v", err)
			}
			t.Cleanup(func() { _ = set.Close() })
			m := NewFiles(set, true, false, false)
			m.width, m.height = 80, 10
			m.switchSheet(1, 1)
			m.Update(saveResultMsg{path: tc.x, err: errLinkLoop})
			want := tc.want + ": save failed: too many levels of symbolic links"
			if m.statusMsg != want {
				t.Errorf("status = %q, want %q", m.statusMsg, want)
			}
			if footer, named := stripANSI(m.View().Content), tc.want+": save failed: too many"; !strings.Contains(footer, named) {
				t.Errorf("the footer doesn't show %q:\n%s", named, footer)
			}
		})
	}
}
