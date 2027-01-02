package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// replaceFile puts content at path the way most editors save: a new file
// renamed over it.
func replaceFile(t *testing.T, path, content string) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(path), "external.tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// writeInPlace writes content over the start of the file at path without
// emptying it first, which Windows refuses for a file that is mapped.
func writeInPlace(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

// TestStartSave_RefusesAFileChangedOnDisk covers the file changing after
// csvless opened it: by another editor saving over it, by a write into it
// in place, or by being deleted. The session reads the file as it was
// opened, so its save wrote that old content, plus its own edits, over the
// newer file, and the other changes were lost without a word. The save is
// now refused and the file left as it is.
func TestStartSave_RefusesAFileChangedOnDisk(t *testing.T) {
	const writtenInPlace = "written in place, same size"
	cases := map[string]func(t *testing.T, path string){
		"replaced": func(t *testing.T, path string) { replaceFile(t, path, "h\nOTHER\n") },
		// The version opened can't be read any more, so there is no
		// overwriting with it either.
		writtenInPlace: func(t *testing.T, path string) {
			writeInPlace(t, path, "h\nb\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
		},
		"deleted": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			path, m := newTestModelAt(t, "test.csv", "h\na\n")
			m.overlay.Set(0, 0, "EDIT")
			change(t, path)
			before := readFile(t, path)

			msg := m.startSave(path)().(saveResultMsg)
			want := ErrChangedOnDisk
			if name == writtenInPlace {
				want = csvindex.ErrMoved
			}
			if !errors.Is(msg.err, want) {
				t.Errorf("save err = %v, want %v", msg.err, want)
			}
			if got := readFile(t, path); got != before {
				t.Errorf("file = %q after the refused save, want %q", got, before)
			}
		})
	}
}

// TestStartSave_OwnSavesInARowAreNotConflicts keeps the check from
// tripping over this session's own saves: each one replaces the file, so
// the next save finds a different file than the one opened.
func TestStartSave_OwnSavesInARowAreNotConflicts(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	for _, v := range []string{"one", "two", "three"} {
		m.overlay.Set(0, 0, v)
		msg := m.startSave(path)().(saveResultMsg)
		if msg.err != nil {
			t.Fatalf("saving %s: %v", v, msg.err)
		}
		m.Update(msg)
	}
	if got := readFile(t, path); got != "h\nthree\n" {
		t.Errorf("file = %q, want the last save", got)
	}
}

// TestStartSave_SecondSessionDoesNotUndoTheFirst covers two csvless
// sessions on one file editing different cells: the second session's
// autosave wrote the file as it opened it, undoing the first's edit.
func TestStartSave_SecondSessionDoesNotUndoTheFirst(t *testing.T) {
	path, first := newTestModelAt(t, "test.csv", "h\na\nb\n")
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	second := New(path, path, f, true, false, false, false)

	first.overlay.Set(0, 0, "FIRST")
	if msg := first.startSave(path)().(saveResultMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	second.overlay.Set(1, 0, "SECOND")
	if msg := second.startSave(path)().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("second session's save err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nFIRST\nb\n" {
		t.Errorf("file = %q, want the first session's edit kept", got)
	}
}

// TestStartSaveWorkbook_RefusesAWorkbookChangedOnDisk is the xlsx side of
// TestStartSave_RefusesAFileChangedOnDisk: a workbook saved over by Excel
// while csvless had it open was replaced by the version csvless opened.
func TestStartSaveWorkbook_RefusesAWorkbookChangedOnDisk(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	path := m.filename
	other := writeTestWorkbook(t, map[string][][]string{"one": {{"h"}, {"OTHER"}}}, []string{"one"})
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, path)

	m.overlay.Set(0, 0, "EDIT")
	msg := m.startSaveWorkbook(path, nil)().(saveResultMsg)
	if !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("save err = %v, want ErrChangedOnDisk", msg.err)
	}
	if readFile(t, path) != before {
		t.Error("the workbook changed on disk was replaced")
	}
}

// conflicted returns a model whose file changed on disk after it opened,
// with an edit whose autosave was refused because of that.
func conflicted(t *testing.T) (string, *Model) {
	t.Helper()
	path, m := newTestModelAt(t, "test.csv", "h\na\nb\n")
	replaceFile(t, path, "h\nOTHER\nb\n")
	_, save := m.Update(editorFinishedMsg{row: 1, col: 0, original: "b", value: "EDIT"})
	runCmd(t, m, save)
	return path, m
}

// TestConflict_PausesAutosaveAndKeepsEdits covers what follows a refused
// save: the edits stay unsaved, later edits don't keep trying to save
// over the changed file, and the footer says why.
func TestConflict_PausesAutosaveAndKeepsEdits(t *testing.T) {
	path, m := conflicted(t)
	if !m.dirty {
		t.Error("the refused edit is not marked unsaved")
	}
	if !strings.Contains(m.statusMsg, "changed on disk") {
		t.Errorf("status = %q, want it to say the file changed on disk", m.statusMsg)
	}
	if _, cmd := m.Update(editorFinishedMsg{row: 1, col: 0, original: "EDIT", value: "AGAIN"}); cmd != nil {
		t.Error("an edit after the conflict started another save")
	}
	if got := readFile(t, path); got != "h\nOTHER\nb\n" {
		t.Errorf("file = %q, want the changed file untouched", got)
	}
}

// TestConflict_WOverwritesOnlyWhenAsked covers "w" after a conflict: it
// asks first, and "o" replaces the changed file with this session's
// version.
func TestConflict_WOverwritesOnlyWhenAsked(t *testing.T) {
	path, m := conflicted(t)
	if _, cmd := m.handleKey(key("w")); cmd != nil || m.mode != modeConfirmConflict {
		t.Fatalf("w started a save or didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\na\nEDIT\n" {
		t.Errorf("file = %q, want this session's version", got)
	}
	if m.dirty {
		t.Error("still unsaved after overwriting")
	}
	if _, cmd := m.Update(editorFinishedMsg{row: 1, col: 0, original: "EDIT", value: "NEXT"}); cmd == nil {
		t.Error("autosave stayed paused after overwriting")
	}
}

// TestConflict_OverwriteRefusedIfItChangedAgain keeps "o" to the version
// the conflict reported: a file changed again while the question was up
// is refused again rather than replaced unseen.
func TestConflict_OverwriteRefusedIfItChangedAgain(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("w"))
	replaceFile(t, path, "h\nTHIRD\nb\n")
	_, save := m.handleKey(key("o"))
	msg := save().(saveResultMsg)
	if !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("overwrite err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nTHIRD\nb\n" {
		t.Errorf("file = %q, want the newest change kept", got)
	}
}

// TestConflict_SaveACopy covers "c": the session's version goes to a new
// path and the changed file stays as it is. The edits still count as
// unsaved, since their own file doesn't hold them: a copy counted as a
// save left later copies' fates to track (a copy saved over another open
// file and then overwritten lost the edits while q quit without asking).
func TestConflict_SaveACopy(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	if m.mode != modeSavePrompt {
		t.Fatalf("mode = %v after c, want the save prompt", m.mode)
	}
	copyPath := filepath.Join(filepath.Dir(path), "copy.csv")
	m.input.SetValue(copyPath)
	_, save := m.handleKey(keyEnter())
	runCmd(t, m, save)
	if got := readFile(t, copyPath); got != "h\na\nEDIT\n" {
		t.Errorf("copy = %q, want this session's version", got)
	}
	if got := readFile(t, path); got != "h\nOTHER\nb\n" {
		t.Errorf("file = %q, want the changed file untouched", got)
	}
	if !m.dirty {
		t.Error("the edits count as saved after saving a copy")
	}
	if !strings.Contains(m.statusMsg, "copy") {
		t.Errorf("status = %q, want it to say a copy was saved", m.statusMsg)
	}
}

// TestConflict_OtherKeyCancels leaves everything as it was.
func TestConflict_OtherKeyCancels(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("w"))
	if _, cmd := m.handleKey(key("n")); cmd != nil || m.mode != modeNormal {
		t.Errorf("cancel started something or left mode %v", m.mode)
	}
	if !m.dirty || readFile(t, path) != "h\nOTHER\nb\n" {
		t.Error("cancel saved or dropped the edits")
	}
}

// TestConflict_WAtTheQuitPromptOverwritesThenQuits covers "q", then "w":
// it goes through the same question, and quits once the overwrite lands.
func TestConflict_WAtTheQuitPromptOverwritesThenQuits(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("q"))
	if m.mode != modeConfirmQuit {
		t.Fatalf("mode = %v after q, want the quit prompt", m.mode)
	}
	m.handleKey(key("w"))
	if m.mode != modeConfirmConflict {
		t.Fatalf("mode = %v after w, want the overwrite question", m.mode)
	}
	_, save := m.handleKey(key("o"))
	if _, cmd := m.Update(save()); !isQuit(cmd) {
		t.Error("did not quit after the overwrite landed")
	}
	if got := readFile(t, path); got != "h\na\nEDIT\n" {
		t.Errorf("file = %q, want this session's version", got)
	}
}

// TestConflict_StdinSaveCanOverwriteAfterAsking covers piped input saved
// to a path that then changed on disk: the next save there was refused,
// and since piped input has no default path for "w" to offer the
// overwrite question on, and the prompt skipped asking about a path this
// session had saved to, the path could no longer be saved to at all. The
// prompt now asks about it, and "y" overwrites the change.
func TestConflict_StdinSaveCanOverwriteAfterAsking(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	path := filepath.Join(t.TempDir(), "out.csv")
	runCmd(t, m, saveVia(m, path))
	replaceFile(t, path, "h\nOTHER\n")
	m.overlay.Set(0, 0, "EDIT")
	runCmd(t, m, saveVia(m, path))
	if got := readFile(t, path); got != "h\nOTHER\n" {
		t.Fatalf("file = %q, want the change kept by the refused save", got)
	}

	if cmd := saveVia(m, path); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("saving there again didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("file = %q after y, want this session's version", got)
	}
}

// TestConflict_OverwriteOfADeletedFileDoesNotReplaceANewOne covers a file
// deleted after it was opened: "o" was taken as leave to write whatever
// was there by the time the save ran, so a file another program created
// in the meantime was overwritten unseen. "o" now only recreates a file
// that is still gone.
func TestConflict_OverwriteOfADeletedFileDoesNotReplaceANewOne(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	m.handleKey(key("w"))
	replaceFile(t, path, "h\nRECREATED\n")
	_, save = m.handleKey(key("o"))
	if msg := save().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("overwrite err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nRECREATED\n" {
		t.Errorf("file = %q, want the recreated file kept", got)
	}
}

// TestConflict_SecondOverwriteChecksTheFirst covers "o" pressed twice
// before either save ran: the first cleared the permission, which left
// the second free to replace a change made after the first landed.
func TestConflict_SecondOverwriteChecksTheFirst(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("w"))
	_, first := m.handleKey(key("o"))
	m.handleKey(key("w"))
	if _, cmd := m.handleKey(key("o")); cmd != nil {
		t.Fatal("the second overwrite started while the first ran")
	}
	_, second := m.Update(first())
	replaceFile(t, path, "h\nLATER\nb\n")
	if msg := second().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("second overwrite err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nLATER\nb\n" {
		t.Errorf("file = %q, want the later change kept", got)
	}
}

// TestConflict_StdinSaveCanRecreateADeletedPath covers piped input saved
// to a path that was then deleted: every save there was refused and the
// prompt never asked, since it only asked about a path that exists.
func TestConflict_StdinSaveCanRecreateADeletedPath(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	path := filepath.Join(t.TempDir(), "out.csv")
	runCmd(t, m, saveVia(m, path))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.overlay.Set(0, 0, "EDIT")
	runCmd(t, m, saveVia(m, path))
	if cmd := saveVia(m, path); cmd != nil || m.mode != modeConfirmOverwrite {
		t.Fatalf("saving to the deleted path again didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("y"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("file = %q, want it recreated with this session's version", got)
	}
}

// TestConflict_QueuedOverwritesFollowEachOther covers "o" pressed twice
// with nothing else changing the file: the second took the first's file
// for a change from elsewhere and refused it, pausing autosave again.
func TestConflict_QueuedOverwritesFollowEachOther(t *testing.T) {
	_, m := conflicted(t)
	m.handleKey(key("w"))
	_, first := m.handleKey(key("o"))
	m.handleKey(key("w"))
	m.handleKey(key("o"))
	_, second := m.Update(first())
	if msg := second().(saveResultMsg); msg.err != nil {
		t.Errorf("second overwrite: %v, want it to follow the first", msg.err)
	}
}

// TestConflict_OverwriteOnlyCoversTheReportedChange covers a second change
// on disk that a save found after the one the conflict reported, while
// its result had not reached the screen: o took its leave from what the
// save workers last saw, so it replaced that second change, which the
// user had never been told about. o now covers only the reported change.
func TestConflict_OverwriteOnlyCoversTheReportedChange(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("w"))
	replaceFile(t, path, "h\nEXTERNAL TWO\nb\n")
	_, over := m.handleKey(key("o"))
	if msg := over().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("overwrite err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nEXTERNAL TWO\nb\n" {
		t.Errorf("file = %q, want the unreported change kept", got)
	}
}

// TestConflict_QuestionKeepsTheChangeItShows covers a newer refusal
// arriving while the overwrite question is up: the screen still showed
// the first change, but o now allowed replacing the newer one. The
// question keeps what it was opened with.
func TestConflict_QuestionKeepsTheChangeItShows(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	_, first := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "one"})
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "one", value: "two"}) // waits
	replaceFile(t, path, "h\nEXTERNAL ONE\n")
	_, second := m.Update(first()) // refused; the waiting save starts
	m.handleKey(key("w"))
	replaceFile(t, path, "h\nEXTERNAL TWO\n")
	m.Update(second()) // refused too, finding TWO, while the question is up
	_, over := m.handleKey(key("o"))
	if msg := over().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
		t.Errorf("overwrite err = %v, want ErrChangedOnDisk", msg.err)
	}
	if got := readFile(t, path); got != "h\nEXTERNAL TWO\n" {
		t.Errorf("file = %q, want the change the question didn't show kept", got)
	}
}

// TestSavePrompt_AliasesShareSaveOrder covers one file saved under two
// spellings of its path: the saves were ordered per spelling, so an older
// save under one replaced a newer one under the other, and q quit.
func TestSavePrompt_AliasesShareSaveOrder(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	dir := t.TempDir()
	path := filepath.Join(dir, "out.csv")
	m.overlay.Set(0, 0, "OLDER")
	m.dirty = true
	older := saveVia(m, path)
	m.overlay.Set(0, 0, "NEWER")
	saveVia(m, dir+"/./out.csv") // waits
	next := runCmd(t, m, older)
	runCmd(t, m, next)
	if got := readFile(t, path); got != "h\nNEWER\n" {
		t.Errorf("file = %q, want the newer save", got)
	}
	if m.dirty {
		t.Error("still unsaved after both saves landed")
	}
}

// TestSavePrompt_SaveReplacesOnlyWhatWasThere covers the save prompt's
// path changing between the prompt and the save: a file confirmed for
// overwriting that was replaced again, or a file created at a path that
// was free, was overwritten unseen. The save now replaces only what the
// prompt saw there, and refuses otherwise.
func TestSavePrompt_SaveReplacesOnlyWhatWasThere(t *testing.T) {
	t.Run("confirmed file replaced again", func(t *testing.T) {
		m := newTestStdinModel(t, "h\na\n")
		path := filepath.Join(t.TempDir(), "out.csv")
		replaceFile(t, path, "h\nFIRST\n")
		m.overlay.Set(0, 0, "EDIT")
		saveVia(m, path)
		_, save := m.handleKey(key("y"))
		replaceFile(t, path, "h\nSECOND\n")
		if msg := save().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
			t.Errorf("save err = %v, want ErrChangedOnDisk", msg.err)
		}
		if got := readFile(t, path); got != "h\nSECOND\n" {
			t.Errorf("file = %q, want it kept", got)
		}
	})
	t.Run("file created at a free path", func(t *testing.T) {
		m := newTestStdinModel(t, "h\na\n")
		path := filepath.Join(t.TempDir(), "out.csv")
		save := saveVia(m, path)
		if err := os.WriteFile(path, []byte("EXTERNAL\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if msg := save().(saveResultMsg); !errors.Is(msg.err, ErrChangedOnDisk) {
			t.Errorf("save err = %v, want ErrChangedOnDisk", msg.err)
		}
		if got := readFile(t, path); got != "EXTERNAL\n" {
			t.Errorf("file = %q, want it kept", got)
		}
	})
}

// TestConflict_CopyAtTheQuitPromptSaysWhyItStays covers q, w, then c: the
// copy leaves the edits unsaved, so the session stays open, but the
// footer then blamed "other sheets" instead of saying a copy was saved.
func TestConflict_CopyAtTheQuitPromptSaysWhyItStays(t *testing.T) {
	path, m := conflicted(t)
	m.handleKey(key("q"))
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue(filepath.Join(filepath.Dir(path), "copy.csv"))
	_, save := m.handleKey(keyEnter())
	if cmd := runCmd(t, m, save); cmd != nil && isQuit(cmd) {
		t.Fatal("quit with the edits only in a copy")
	}
	if !strings.Contains(m.statusMsg, "copy") {
		t.Errorf("status = %q, want it to say a copy was saved", m.statusMsg)
	}
}
