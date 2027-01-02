package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// endUnasked ends m's session as a signal does, and returns what is said.
func endUnasked(m *Model) string {
	m.Close(context.Background())
	return strings.Join(m.KeepUnsaved(), "\n")
}

// TestKeepUnsaved covers csvless ended by a signal, as by a closed terminal:
// the edits not saved yet were gone without a word.
func TestKeepUnsaved(t *testing.T) {
	open := func(t *testing.T) *Model {
		t.Helper()
		t.Chdir(t.TempDir())
		writeSJIS(t, "t.csv", "h\r\na\r\nb\r\n")
		m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
		m.Init()
		return m
	}
	const want = "h\r\na\r\nEDIT\r\n"

	t.Run("a file", func(t *testing.T) {
		m := open(t)
		m.row = 1
		typeCell(t, m, "EDIT") // its autosave never runs
		said := endUnasked(m)
		if got := readFile(t, "t.csv.save"); got != want {
			t.Errorf("t.csv.save is %q, want %q (%s)", got, want, said)
		}
		if got := readFile(t, "t.csv"); got != "h\r\na\r\nb\r\n" {
			t.Errorf("t.csv is %q, want it left alone", got)
		}
		if !strings.Contains(said, "t.csv with its 1 unsaved edit(s) is in ") || !strings.HasSuffix(said, "t.csv.save") {
			t.Errorf("said %q", said)
		}
	})
	t.Run("one is there already", func(t *testing.T) {
		m := open(t)
		writeSJIS(t, "t.csv.save", "older")
		m.row = 1
		typeCell(t, m, "EDIT")
		endUnasked(m)
		if got := readFile(t, "t.csv.save"); got != "older" {
			t.Errorf("t.csv.save is %q, want the older one kept", got)
		}
		if got := readFile(t, "t.csv.save.1"); got != want {
			t.Errorf("t.csv.save.1 is %q, want %q", got, want)
		}
	})
	t.Run("piped input", func(t *testing.T) {
		m := open(t)
		m.filename, m.savePath = "(stdin)", ""
		m.row = 1
		typeCell(t, m, "EDIT")
		if said := endUnasked(m); !strings.Contains(said, "piped input with its 1 unsaved") {
			t.Errorf("said %q", said)
		}
		if got := readFile(t, "csvless.save"); got != want {
			t.Errorf("csvless.save is %q, want %q", got, want)
		}
	})
	t.Run("nothing unsaved", func(t *testing.T) {
		m := open(t)
		m.row = 1
		save := typeCell(t, m, "EDIT")
		if save == nil {
			t.Fatal("no autosave")
		}
		save() // lands, but the session ends before its result arrives
		if said := endUnasked(m); said != "" {
			t.Errorf("said %q", said)
		}
		if got := readFile(t, "t.csv"); got != want {
			t.Errorf("t.csv is %q, want %q", got, want)
		}
		if got, _ := filepath.Glob("*.save*"); got != nil {
			t.Errorf("left %q", got)
		}
	})
	t.Run("undone during its autosave", func(t *testing.T) {
		m := open(t)
		m.row = 1
		save := typeCell(t, m, "EDIT")
		if save == nil {
			t.Fatal("no autosave")
		}
		m.handleKey(key("U"))
		save() // lands, but the session ends before its result arrives
		said := endUnasked(m)
		if got := readFile(t, "t.csv"); got != want {
			t.Errorf("t.csv is %q, want %q", got, want)
		}
		if got, _ := os.ReadFile("t.csv.save"); string(got) != "h\r\na\r\nb\r\n" {
			t.Errorf("t.csv.save is %q, want the file without the edit (%s)", got, said)
		}
	})
	t.Run("a folder that is gone", func(t *testing.T) {
		m := open(t)
		t.Setenv("TMPDIR", t.TempDir())
		t.Setenv("TMP", os.Getenv("TMPDIR"))
		m.savePath = filepath.Join("gone", "t.csv")
		m.overlay.Set(1, 0, "EDIT")
		m.dirty = true
		said := endUnasked(m)
		if got := readFile(t, filepath.Join(os.TempDir(), "t.csv.save")); got != want {
			t.Errorf("the temp folder's t.csv.save is %q, want %q (%s)", got, want, said)
		}
	})
	t.Run("rows that are gone", func(t *testing.T) {
		m := open(t)
		m.overlay.Set(1, 0, "EDIT, x")
		m.dirty = true
		cutTo(t, "t.csv", "other\nrows\n")
		said := endUnasked(m)
		if got := readFile(t, "t.csv.edits"); got != "cell,value\nA3,\"EDIT, x\"\n" {
			t.Errorf("the edits kept are %q (%s)", got, said)
		}
		if !strings.Contains(said, "changed by another program") && !strings.Contains(said, "cut short") || !strings.Contains(said, "t.csv.edits") {
			t.Errorf("said %q", said)
		}
		if got, _ := filepath.Glob("*.save*"); got != nil {
			t.Errorf("left %q", got)
		}
	})
	t.Run("a value the encoding hasn't", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeSJIS(t, "t.csv", "h\n\x82\xa0\nb\n")
		m := openWithOptions(t, "t.csv", csvindex.Options{Encoding: csvindex.EncodingShiftJIS}, false)
		m.overlay.Set(0, 0, "GOOD")
		m.overlay.Set(1, 0, "😀")
		m.dirty = true
		said := endUnasked(m)
		if got := readFile(t, "t.csv.edits"); got != "cell,value\nA2,GOOD\nA3,😀\n" {
			t.Errorf("the edits kept are %q (%s)", got, said)
		}
	})
	t.Run("a long name", func(t *testing.T) {
		m := open(t)
		m.savePath = strings.Repeat("あ", 83) + ".csv"
		m.overlay.Set(1, 0, "EDIT")
		m.dirty = true
		said := endUnasked(m)
		kept, _ := filepath.Glob("あ*.save")
		if len(kept) != 1 || readFile(t, kept[0]) != want {
			t.Errorf("kept %q (%s)", kept, said)
		}
	})
	t.Run("a save that failed after one that landed", func(t *testing.T) {
		m := open(t)
		m.row = 1
		runCmd(t, m, typeCell(t, m, "EDIT"))
		replaceFile(t, "t.csv", "theirs\n")
		pressSave(t, m, "w") // refused
		setForTest(t, &syncFile, func(*os.File) error { return os.ErrPermission })
		m.Update(key("w"))
		_, save := m.Update(key("o"))
		save() // fails, and the session ends before its result arrives
		syncFile = (*os.File).Sync
		endUnasked(m)
		if got := readFile(t, "t.csv.save"); got != want {
			t.Errorf("t.csv.save is %q, want %q", got, want)
		}
	})
	t.Run("piped input still coming", func(t *testing.T) {
		m, finish := newGrowingTestModel(t, "h\na\n")
		t.Chdir(t.TempDir())
		m.savePath = ""
		m.overlay.Set(0, 0, "EDIT")
		m.dirty = true
		finish() // its sender ends by the same signal
		if said := endUnasked(m); !strings.Contains(said, "may not be all") {
			t.Errorf("said %q", said)
		}
	})
}

// TestKeepUnsaved_Files keeps each open file with edits, the ones not on
// screen too.
func TestKeepUnsaved_Files(t *testing.T) {
	t.Chdir(t.TempDir())
	_, m := newTestFilesModel(t, "h\na\n", "h\nb\n", "h\nc\n")
	typeCell(t, m, "A")
	m.switchSheet(1, 1)
	typeCell(t, m, "B")
	said := endUnasked(m)
	if got := strings.Count(said, ".save"); got != 2 {
		t.Errorf("%d files kept, want 2:\n%s", got, said)
	}
	for i, want := range []string{"h\nA\n", "h\nB\n", ""} {
		got := readFile(t, m.files.Path(i)+".save")
		if want == "" && !strings.HasPrefix(got, "<") || want != "" && got != want {
			t.Errorf("file %d is kept as %q, want %q", i, got, want)
		}
	}
}

// TestKeepUnsaved_Workbook keeps a workbook, which is saved only when told
// to, under a name it can be opened by.
func TestKeepUnsaved_Workbook(t *testing.T) {
	t.Chdir(t.TempDir())
	m := newTestWorkbookModel(t, map[string][][]string{"S": {{"h"}, {"a"}}}, []string{"S"})
	path := m.savePath
	typeCell(t, m, "EDIT")
	said := endUnasked(m)
	kept := strings.TrimSuffix(path, ".xlsx") + ".save.xlsx"
	wb, err := xlsxindex.Open(kept)
	if err != nil {
		t.Fatalf("%v (%s)", err, said)
	}
	_ = wb.Close()
	if got := savedCell(t, kept, 0, 1, 0); got != "EDIT" {
		t.Errorf("the cell kept is %q, want EDIT", got)
	}
}

// TestEndNotes: the footer's word on how a saved file is opened goes with the
// screen when the save is the one before quitting.
func TestEndNotes(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "3;4,5\n1,5;2,5\n")
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	runCmd(t, m, typeCell(t, m, "2"))
	if got, want := strings.Join(m.EndNotes(), "\n"), "open t.csv with -d ';' from now on"; got != want {
		t.Errorf("the notes are %q, want %q", got, want)
	}
	runCmd(t, m, typeCell(t, m, "1,5"))
	if got := m.EndNotes(); len(got) != 0 {
		t.Errorf("the notes are %q once it is as before", got)
	}
}
