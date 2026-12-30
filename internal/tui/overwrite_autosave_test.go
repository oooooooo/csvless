package tui

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// hardLinkedRefusal opens test.csv, gives it a second name and edits it,
// so its autosave is refused for the hard link.
func hardLinkedRefusal(t *testing.T) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "test.csv")
	hardLink(t, "test.csv", "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if !m.conflicts[saveKey("test.csv")] {
		t.Fatalf("setup: the autosave was not refused: %s", m.statusMsg)
	}
	return m
}

// overwrite answers "w", "o" and returns the save "o" started.
func overwrite(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("w didn't ask (mode %v)", m.mode)
	}
	_, save := m.handleKey(key("o"))
	if save == nil {
		t.Fatal("o started no save")
	}
	return save
}

// deliver hands msg to the model as the runtime would and returns what
// it starts next. A command must run once only: running it is a save.
func deliver(m *Model, msg tea.Msg) tea.Cmd {
	_, next := m.Update(msg)
	return next
}

// TestOverwrite_EditWhileItRunsIsAutosaved covers an edit made while the
// save "o" asked for runs: autosave skipped it, the file being refused,
// and nothing saved it once the "o" landed and lifted the refusal, so
// the footer said saved while the edit was in no file. The edit is made
// before the "o" writes and, separately, after it wrote but before its
// result arrived.
func TestOverwrite_EditWhileItRunsIsAutosaved(t *testing.T) {
	for _, when := range []string{"before the write", "after the write"} {
		t.Run(when, func(t *testing.T) {
			m := hardLinkedRefusal(t)
			save := overwrite(t, m)
			var msg tea.Msg
			if when == "after the write" {
				msg = save()
			}
			if cmd := edit(m, 1, 0, "b", "WHILE"); cmd != nil {
				t.Fatal("the edit started a save of its own while the file is refused")
			}
			if msg == nil {
				msg = save()
			}
			if got := readFile(t, "test.csv"); got != "h\nEDIT\nb\n" {
				t.Fatalf("setup: o did not save its own contents: %q", got)
			}
			next := deliver(m, msg)
			if next == nil {
				t.Fatalf("nothing saved the edit made while o ran: dirty = %v, status = %q", m.dirty, m.statusMsg)
			}
			if !m.dirty {
				t.Error("the edit counts as saved before its save landed")
			}
			if more := deliver(m, next()); more != nil {
				t.Errorf("a further save started after the edit was saved")
			}
			if got := readFile(t, "test.csv"); got != "h\nEDIT\nWHILE\n" || m.dirty {
				t.Errorf("file = %q, dirty = %v; want the edit made while o ran saved (%s)", got, m.dirty, m.statusMsg)
			}
			if got := readFile(t, "other.csv"); got != "h\na\nb\n" {
				t.Errorf("other.csv = %q, want the old contents (o broke the link)", got)
			}
			if !strings.Contains(m.statusMsg, "saved to") || m.conflicts[saveKey("test.csv")] {
				t.Errorf("status = %q, conflict = %v; want saved, the refusal gone", m.statusMsg, m.conflicts[saveKey("test.csv")])
			}
		})
	}
}

// TestOverwrite_UndoWhileItRuns covers U while the "o" runs, on the cell
// the "o" writes: the file must end up with the original value, since
// dirty is a difference from the file, not an edit history.
func TestOverwrite_UndoWhileItRuns(t *testing.T) {
	m := hardLinkedRefusal(t)
	save := overwrite(t, m)
	m.row, m.col = 0, 0
	if _, cmd := m.handleKey(key("U")); cmd != nil {
		t.Fatal("U started a save of its own while the file is refused")
	}
	next := deliver(m, save())
	if next == nil {
		t.Fatalf("nothing saved the U made while o ran: %s", m.statusMsg)
	}
	deliver(m, next())
	if got := readFile(t, "test.csv"); got != "h\na\nb\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want the U saved", got, m.dirty)
	}
}

// TestOverwrite_ReadOnlyFile is the read-only refusal's case: the save
// of the edit made while the "o" ran is covered by that "o" too.
func TestOverwrite_ReadOnlyFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.csv", []byte("h\na\nb\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("test.csv", 0o644) })
	m := newTestModelOpening(t, "test.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	next := deliver(m, save())
	if next == nil {
		t.Fatalf("nothing saved the edit made while o ran: %s", m.statusMsg)
	}
	deliver(m, next())
	if got := readFile(t, "test.csv"); got != "h\nEDIT\nWHILE\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want the edit saved (%s)", got, m.dirty, m.statusMsg)
	}
}

// TestOverwrite_QuitWaitsForTheEditWhileItRuns is the same at the quit
// prompt: q, w, o, and an edit while the "o" runs. The session quits
// once that edit is saved too, not before and not never.
func TestOverwrite_QuitWaitsForTheEditWhileItRuns(t *testing.T) {
	m := hardLinkedRefusal(t)
	m.handleKey(key("q"))
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	next := deliver(m, save())
	if next == nil {
		t.Fatalf("nothing saved the edit made while o ran: %s", m.statusMsg)
	}
	msg := next()
	if _, quit := msg.(tea.QuitMsg); quit {
		t.Fatal("quit before the edit made while o ran was saved")
	}
	next = deliver(m, msg)
	if got := readFile(t, "test.csv"); got != "h\nEDIT\nWHILE\n" {
		t.Errorf("file = %q, want the edit made while o ran saved", got)
	}
	if next == nil || !isQuit(next) {
		t.Errorf("did not quit once everything was saved (dirty = %v, %s)", m.dirty, m.statusMsg)
	}
}

// TestOverwrite_QuitWhenTheFollowUpIsRefused covers the save of that
// edit refused in turn (another program changed the file again): the
// session stays open and asks, with the edit kept.
func TestOverwrite_QuitWhenTheFollowUpIsRefused(t *testing.T) {
	m := hardLinkedRefusal(t)
	m.handleKey(key("q"))
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	next := deliver(m, save())
	if next == nil {
		t.Fatalf("nothing saved the edit made while o ran: %s", m.statusMsg)
	}
	replaceFile(t, "test.csv", "h\nOUTSIDE\nb\n")
	if last := deliver(m, next()); last != nil && isQuit(last) {
		t.Fatal("quit with the edit refused and unsaved")
	}
	if got := readFile(t, "test.csv"); got != "h\nOUTSIDE\nb\n" || !m.dirty {
		t.Errorf("file = %q, dirty = %v; want the edit kept unsaved", got, m.dirty)
	}
	if m.mode != modeConfirmQuit {
		t.Errorf("mode = %v, want the quit question asked again", m.mode)
	}
}

// TestOverwrite_OtherFileOnScreenWhenItLands covers `csvless a.csv
// b.csv` with a.csv refused, "o" given for it, an edit on a.csv while it
// runs, and b.csv on screen when the "o" lands: a.csv's edit is saved to
// a.csv, not left for a switch back.
func TestOverwrite_OtherFileOnScreenWhenItLands(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\nb\n", "h\nx\n")
	m.width = 400
	hardLink(t, paths[0], "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	m.switchSheet(1, 1)
	next := deliver(m, save())
	if next == nil {
		t.Fatalf("nothing saved a.csv's edit made while o ran: %s", m.statusMsg)
	}
	deliver(m, next())
	if got := readFile(t, paths[0]); got != "h\nEDIT\nWHILE\n" {
		t.Errorf("a.csv = %q, want the edit made while o ran", got)
	}
	if got := readFile(t, paths[1]); got != "h\nx\n" {
		t.Errorf("b.csv = %q, want it untouched", got)
	}
	if m.anyDirty() {
		t.Errorf("a file still counts as unsaved: %s", m.statusMsg)
	}
}

// TestOverwrite_CopyDoesNotSaveTheRefusedFile covers "c" instead of "o":
// a copy that lands leaves the refused file as it is, and starts no save
// of it; the footer keeps saying the copy was saved.
func TestOverwrite_CopyDoesNotSaveTheRefusedFile(t *testing.T) {
	m := hardLinkedRefusal(t)
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	m.input.SetValue("copy.csv")
	_, save := m.handleKey(keyEnter())
	edit(m, 1, 0, "b", "WHILE")
	if next := deliver(m, save()); next != nil {
		t.Error("the copy started a save of the refused file")
	}
	if got := readFile(t, "test.csv"); got != "h\na\nb\n" || !m.dirty {
		t.Errorf("file = %q, dirty = %v; want the refused file untouched", got, m.dirty)
	}
	if !strings.Contains(m.statusMsg, "saved a copy") {
		t.Errorf("status = %q, want the copy's", m.statusMsg)
	}
}

// TestOverwrite_RefusedEditStaysUnsavedUntilAsked keeps the refusal's
// point: an edit made while the file is refused, with no "o" given, is
// saved by nothing but the user's answer, however the session goes on.
func TestOverwrite_RefusedEditStaysUnsavedUntilAsked(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\nb\n", "h\nx\n")
	hardLink(t, paths[0], "other.csv")
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if cmd := edit(m, 1, 0, "b", "LATER"); cmd != nil {
		t.Fatal("the edit started a save while the file is refused")
	}
	steps := []func() tea.Cmd{
		func() tea.Cmd { _, c := m.handleKey(key("q")); _, d := m.handleKey(key("x")); return tea.Batch(c, d) },
		func() tea.Cmd { m.handleKey(key("w")); _, c := m.handleKey(key("x")); return c },
		func() tea.Cmd { m.switchSheet(1, 1); m.switchSheet(-1, 1); return nil },
		func() tea.Cmd { _, c := m.Update(tickMsg{}); return c },
	}
	for _, step := range steps {
		if cmd := step(); cmd != nil {
			if msg := cmd(); msg != nil {
				if _, ok := msg.(saveResultMsg); ok {
					t.Error("a save started without an o")
				}
			}
		}
	}
	if got := readFile(t, paths[0]); got != "h\na\nb\n" || !m.anyDirty() {
		t.Errorf("a.csv = %q, dirty = %v; want nothing saved before o", got, m.anyDirty())
	}
}

// TestOverwrite_RefusedAgainSavesNothingMore covers the "o" itself
// refused (the file changed again before it landed): no save of the
// edit made meanwhile starts, and the next "o" saves everything.
func TestOverwrite_RefusedAgainSavesNothingMore(t *testing.T) {
	m := hardLinkedRefusal(t)
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	replaceFile(t, "test.csv", "h\nOUTSIDE\nb\n")
	if next := deliver(m, save()); next != nil {
		t.Fatal("a save started after the o was refused")
	}
	if got := readFile(t, "test.csv"); got != "h\nOUTSIDE\nb\n" {
		t.Fatalf("file = %q, want the outside change kept", got)
	}
	next := deliver(m, overwrite(t, m)())
	if next != nil {
		deliver(m, next())
	}
	if got := readFile(t, "test.csv"); got != "h\nEDIT\nWHILE\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want the next o to save everything", got, m.dirty)
	}
}

// TestOverwrite_PipedInputHasNoAutosave covers piped input, which saves
// only on "w": a save that lands after a yes starts no other save, even
// with an edit made while it ran.
func TestOverwrite_PipedInputHasNoAutosave(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("out.csv", []byte("old\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("out.csv", 0o644) })
	m := newTestStdinModel(t, "h\na\nb\n")
	if saveVia(m, "out.csv"); m.mode != modeConfirmOverwrite {
		t.Fatalf("mode = %v, want the overwrite question", m.mode)
	}
	_, save := m.handleKey(key("y"))
	edit(m, 1, 0, "b", "WHILE")
	if next := deliver(m, save()); next != nil {
		t.Error("a save started without a w")
	}
	if got := readFile(t, "out.csv"); got != "h\na\nb\n" || !m.dirty {
		t.Errorf("file = %q, dirty = %v; want only the yes saved", got, m.dirty)
	}
}

// TestOverwrite_WorkbookHasNoAutosave is the xlsx case: a workbook saves
// only on "w", so a save that lands after "o" starts no other save.
func TestOverwrite_WorkbookHasNoAutosave(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}, {"b"}}}, []string{"one"})
	waitIndexed(t, m)
	path := m.savePath
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	_, save := m.handleKey(key("w"))
	runCmd(t, m, save)
	save = overwrite(t, m)
	m.Update(editorFinishedMsg{row: 1, col: 0, original: "b", value: "WHILE"})
	if next := deliver(m, save()); next != nil {
		t.Error("a save started without a w")
	}
	if got := workbookCell(t, path, "one", "A2"); got != "EDIT" || !m.dirty {
		t.Errorf("A2 = %q, dirty = %v; want the o saved and the later edit kept for w", got, m.dirty)
	}
}

// TestOverwrite_AskedTwiceWritesOnce covers "o" pressed again while the
// first runs, with an edit made between: the second "o" takes the
// buffer when it starts, edit included, so no further save of the same
// contents follows it.
func TestOverwrite_AskedTwiceWritesOnce(t *testing.T) {
	m := hardLinkedRefusal(t)
	save := overwrite(t, m)
	edit(m, 1, 0, "b", "WHILE")
	if m.handleKey(key("w")); m.mode != modeConfirmConflict {
		t.Fatalf("the second w didn't ask (mode %v)", m.mode)
	}
	if _, cmd := m.handleKey(key("o")); cmd != nil {
		t.Fatal("the second o did not wait behind the first")
	}
	second := deliver(m, save())
	if second == nil {
		t.Fatal("the second o did not start")
	}
	if more := deliver(m, second()); more != nil {
		t.Error("another save followed the second o, which already held the edit")
	}
	if got := readFile(t, "test.csv"); got != "h\nEDIT\nWHILE\n" || m.dirty {
		t.Errorf("file = %q, dirty = %v; want the edit saved by the second o", got, m.dirty)
	}
}
