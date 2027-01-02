package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
)

// slowSet is open files of which the ones after the first are ready only
// once open is true.
type slowSet struct {
	*fileset.Set
	open bool
}

func (s *slowSet) Sheet(i int) (*csvindex.File, bool, error) {
	if i > 0 && !s.open {
		return nil, false, nil
	}
	return s.Set.Sheet(i)
}

// TestSaveQuestion_StaysWithItsFile covers a file that finishes opening, for
// a gt before it, while w asks about the one on screen: it took the screen,
// and the answer saved it instead, over whatever was named.
func TestSaveQuestion_StaysWithItsFile(t *testing.T) {
	paths, m := newTestFilesModel(t, "h\na\n", "h\nb\n")
	slow := &slowSet{Set: m.files.(*fileset.Set)}
	m.files, m.sheets = slow, slow
	if err := os.Chmod(paths[0], 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(paths[0], 0o644) })
	runCmd(t, m, typeCell(t, m, "EDIT"))
	m.switchSheet(1, 1)
	m.Update(key("w"))
	m.Update(key("c"))
	slow.open = true
	m.Update(tickMsg{})
	if m.sheetIndex != 0 {
		t.Fatal("the other file took the screen under the prompt")
	}
	m.input.SetValue("copy.csv")
	pressSave(t, m, "enter")
	if got := readFile(t, "copy.csv"); got != "h\nEDIT\n" {
		t.Errorf("the copy is %q", got)
	}
	m.Update(tickMsg{})
	if m.sheetIndex != 1 {
		t.Error("the other file never came")
	}
}

// TestSavePrompt_RefusesAnotherType: a workbook is written as the type it
// was, whatever it is called.
func TestSavePrompt_RefusesAnotherType(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"S": {{"h"}, {"a"}}}, []string{"S"})
	t.Chdir(t.TempDir())
	resize(m, 100, 10)
	csv := newTestStdinModel(t, "h\na\n")
	for path, m := range map[string]*Model{"d.xlsm": m, "d.csv": m, "d": m, "d.XLSX": csv, "e.xlsm": csv} {
		m.input.SetValue(path)
		m.mode = modeSavePrompt
		m.input = newInput()
		m.input.SetValue(path)
		if _, cmd := m.handleKey(keyEnter()); cmd != nil {
			t.Errorf("%s: a save started", path)
		}
		if !strings.Contains(m.statusMsg, "not saved: ") {
			t.Errorf("%s: status %q", path, m.statusMsg)
		}
	}
	m.mode, m.input = modeSavePrompt, newInput()
	m.input.SetValue("d.xlsx")
	pressSave(t, m, "enter")
	if _, err := os.Stat("d.xlsx"); err != nil {
		t.Error(err)
	}
}

// TestGt_PassesAFileThatCantBeOpened: gt stayed before one for good.
func TestGt_PassesAFileThatCantBeOpened(t *testing.T) {
	t.Chdir(t.TempDir())
	paths := []string{"a.csv", "b.csv", "c.csv"}
	for _, p := range paths {
		writeSJIS(t, p, "h\n1\n")
	}
	set, err := fileset.Open(paths, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	m := NewFiles(set, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	if err := os.Remove("b.csv"); err != nil {
		t.Skip(err) // open elsewhere
	}
	gt := func() {
		m.switchSheet(1, 1)
		for m.pendingSheet >= 0 {
			m.Update(tickMsg{})
		}
	}
	gt()
	if m.sheetIndex != 0 || !strings.Contains(m.statusMsg, "b.csv") {
		t.Errorf("on file %d, status %q", m.sheetIndex, m.statusMsg)
	}
	gt()
	if m.sheetIndex != 2 {
		t.Errorf("gt again went to file %d, want the one after", m.sheetIndex)
	}
}

// TestCopyOverAFileNotOpenedYet: the copy is what it will be read as.
func TestCopyOverAFileNotOpenedYet(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "a.csv", "h\na\n")
	writeSJIS(t, "b.csv", "h\nb\n")
	set, err := fileset.Open([]string{"a.csv", "b.csv"}, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	m := NewFiles(set, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	runCmd(t, m, m.requestSave("b.csv", m.saves.found("b.csv", allowance{}), false))
	if m.anyDirty() {
		t.Error("b.csv has unsaved edits, which nobody made")
	}
}
