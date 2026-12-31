package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// typeCell has $EDITOR return value for the cell under the cursor.
func typeCell(t *testing.T, m *Model, value string) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(editorFinishedMsg{sheet: m.sheetIndex, row: m.dataRow(m.row), col: m.col, value: value, original: "\x00"})
	if m.workbook != nil {
		settlePreview(t, m)
	}
	return cmd
}

// pressSave presses the keys of a save and handles its result.
func pressSave(t *testing.T, m *Model, keys ...string) tea.Cmd {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		_, cmd = m.Update(key(k))
	}
	if cmd == nil {
		t.Fatalf("%v started no save; screen:\n%s", keys, stripANSI(m.View().Content))
	}
	_, cmd = m.Update(cmd())
	return cmd
}

// savedCell is what the workbook at path holds.
func savedCell(t *testing.T, path string, sheet, row, col int) string {
	t.Helper()
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wb.Close() }()
	waitForSheets(t, wb)
	f, _, err := wb.Sheet(sheet)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.Cell(row, col)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func waitForSheets(t *testing.T, wb *xlsxindex.Workbook) {
	t.Helper()
	for i := range wb.Len() {
		for {
			if _, ready, err := wb.Sheet(i); ready || err != nil {
				break
			}
		}
	}
}

// TestSave_XlsxRefusesATextTooLong: a cell of an xlsx file holds 32,767
// characters, and excelize cut a longer text there without a word, the
// save reported as done.
func TestSave_XlsxRefusesATextTooLong(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h", "i"}, {"a", "b"}}}, []string{"one"})
	m.width, m.height = 80, 10
	before, err := os.ReadFile(m.savePath)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(key("l"))
	typeCell(t, m, strings.Repeat("x", 32768))
	pressSave(t, m, "w")
	screen := screenLines(m)
	if got, want := screen[len(screen)-1], "save failed: cell B2 over 32767"; !strings.Contains(got, want) {
		t.Errorf("footer %q, want it to say %q", got, want)
	}
	m.width = 60
	screen = screenLines(m)
	if got, want := screen[len(screen)-1], "cell B2 over"; !strings.Contains(got, want) {
		t.Errorf("at 60 columns: footer %q, want it to say %q", got, want)
	}
	if after, err := os.ReadFile(m.savePath); err != nil || string(after) != string(before) {
		t.Errorf("the file changed (%v)", err)
	}
	if !m.anyDirty() {
		t.Error("the edit counts as saved")
	}
	// Shortened, it saves.
	typeCell(t, m, strings.Repeat("x", 32767))
	pressSave(t, m, "w")
	if got := savedCell(t, m.savePath, 0, 1, 1); got != strings.Repeat("x", 32767) {
		t.Errorf("saved %d characters, want 32767", len(got))
	}
}

// TestSave_XlsxTooLongOnAnotherSheet: "w" writes every sheet, so the cell
// that stops it may not be on the one on screen.
func TestSave_XlsxTooLongOnAnotherSheet(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}, "two": {{"h"}, {"b"}}}, []string{"one", "two"})
	m.width, m.height = 80, 10
	typeCell(t, m, strings.Repeat("x", 40000))
	m.Update(key("g"))
	m.Update(key("t"))
	pressSave(t, m, "w")
	screen := screenLines(m)
	if got, want := screen[len(screen)-1], "save failed: cell one!A2 over 32767"; !strings.Contains(got, want) {
		t.Errorf("footer %q, want it to say %q", got, want)
	}
}

// TestSave_XlsxCountsCharactersAsExcel: in UTF-16, so an emoji is two and
// a kana, of 3 bytes in UTF-8, one.
func TestSave_XlsxCountsCharactersAsExcel(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		ok    bool
	}{
		"kana that fit":       {strings.Repeat("あ", 32767), true},
		"one kana too many":   {strings.Repeat("あ", 32768), false},
		"emoji that fit":      {strings.Repeat("😀", 16383) + "x", true},
		"half an emoji over":  {strings.Repeat("😀", 16384), false},
		"digits, a long code": {strings.Repeat("1", 32768), false},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
			typeCell(t, m, tc.value)
			pressSave(t, m, "w")
			want := "a"
			if tc.ok {
				want = tc.value
			}
			if got := savedCell(t, m.savePath, 0, 1, 0); got != want {
				t.Errorf("saved %d bytes, want %d", len(got), len(want))
			}
			if m.anyDirty() == tc.ok {
				t.Errorf("unsaved edits: %v, want %v", m.anyDirty(), !tc.ok)
			}
		})
	}
}

// TestSave_XlsxTooLongDoesNotQuit: "w" at the quit question saves, then
// quits; a save that failed must not take the edit with it.
func TestSave_XlsxTooLongDoesNotQuit(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	m.width, m.height = 80, 10
	typeCell(t, m, strings.Repeat("x", 40000))
	if cmd := pressSave(t, m, "q", "w"); cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("csvless quit")
		}
	}
	screen := screenLines(m)
	if got, want := screen[len(screen)-1], "cell A2 over 32767"; !strings.Contains(got, want) {
		t.Errorf("footer %q, want it to say %q", got, want)
	}
}

// TestSave_CSVHasNoLimit: only xlsx has one.
func TestSave_CSVHasNoLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	m := New(path, path, f, false, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 80, 10
	cmd := typeCell(t, m, strings.Repeat("x", 40000))
	if cmd == nil {
		t.Fatal("no autosave")
	}
	m.Update(cmd())
	if got, err := os.ReadFile(path); err != nil || len(got) != 40003 {
		t.Errorf("saved %d bytes, %v; want 40003", len(got), err)
	}
}
