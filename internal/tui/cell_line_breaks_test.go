package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// editInEditor edits a cell as v does, through the editor's file: old, once,
// becomes changed. It returns what the editor was given.
func editInEditor(t *testing.T, m *Model, row, col int, old, changed string) string {
	t.Helper()
	seed, ok := m.editSeedValue(row, col)
	if !ok {
		t.Fatal("the cell can't be edited")
	}
	path, err := writeEditTempFile(seed)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()
	given := readFile(t, path)
	if err := os.WriteFile(path, []byte(strings.Replace(given, old, changed, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	value, err := readEditTempFile(path, seed)
	if err != nil {
		t.Fatal(err)
	}
	if cmd := edit(m, row, col, seed, value); cmd != nil {
		runCmd(t, m, cmd)
	}
	return given
}

// TestEdit_KeepsTheLineBreaksOfACell: an edit of one letter made every CRLF
// in the cell an LF. The editor is given LFs, and each line gets the line
// break it had back.
func TestEdit_KeepsTheLineBreaksOfACell(t *testing.T) {
	for _, tc := range []struct {
		name, cell, given, old, changed, saved string
	}{
		{"CRLF", "a\r\nb\r\nc", "a\nb\nc\n", "b", "B", "a\r\nB\r\nc"},
		{"CRLF and a line more", "a\r\nb", "a\nb\n", "b", "b\nc", "a\r\nb\r\nc"},
		{"CRLF, saved by a Windows editor", "a\r\nb", "a\nb\n", "a\nb\n", "A\r\nb\r\n", "A\r\nb"},
		{"CRLF at the end", "a\r\n", "a\n\n", "a", "A", "A\r\n"},
		{"CRLF and quotes", "a \"q\"\r\nb", "a \"q\"\nb\n", "b", "B", "a \"q\"\r\nB"},
		{"CRLF and a lone CR", "a\rb\r\nc", "a\rb\nc\n", "c", "C", "a\rb\r\nC"},
		{"both kinds", "a\r\nb\nc", "a\nb\nc\n", "c", "C", "a\r\nb\nC"},
		{"both kinds, a line more", "a\r\nb\nc\r\nd", "a\nb\nc\nd\n", "b", "b\nx", "a\r\nb\nx\r\nc\r\nd"},
		{"both kinds, a line less", "a\r\nb\nc\r\nd", "a\nb\nc\nd\n", "b\n", "", "a\r\nc\r\nd"},
		{"both kinds, two lines and one more", "a\nb\r\nc\nd\r\ne", "a\nb\nc\nd\ne\n", "b\nc\nd", "B\nx\nc\nD", "a\nB\r\nx\r\nc\nD\r\ne"},
		{"a CR typed", "a\nb", "a\nb\n", "a", "a\r", "a\r\nb"},
		{"CRs before a CRLF", "a\r\r\nb", "a\nb\n", "b", "B", "a\r\r\nB"},
		{"LF", "a\nb", "a\nb\n", "b", "B", "a\nB"},
		{"not changed", "a\r\nb", "a\nb\n", "-", "-", "a\r\nb"},
	} {
		quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
		t.Run("CSV/"+tc.name, func(t *testing.T) {
			m := openBytes(t, "h,i\r\n"+quote(tc.cell)+",2\r\n", csvindex.EncodingAuto)
			row := 1 - m.headerRows
			if given := editInEditor(t, m, row, 0, tc.old, tc.changed); given != tc.given {
				t.Errorf("the editor was given %q, want %q", given, tc.given)
			}
			want := "h,i\r\n" + quote(tc.saved) + ",2\r\n"
			if got := readFile(t, "t.csv"); got != want {
				t.Errorf("saved %q, want %q", got, want)
			}
			// As the file opened again shows it.
			shown := strings.ReplaceAll(tc.saved, "\r\n", "\n")
			if got, _ := m.cellValue(row, 0); got != shown {
				t.Errorf("shown as %q, want %q", got, shown)
			}
			scanned, _ := m.scanEdits()
			if got, ok := scanned.Get(row, 0); ok && got != shown {
				t.Errorf("searched as %q, want %q", got, shown)
			}
			again := strings.ReplaceAll(strings.ReplaceAll(shown, "\r\n", "\n"), "\r\n", "\n") + "\n"
			if given := editInEditor(t, m, row, 0, "", ""); given != again {
				t.Errorf("edited again, the editor was given %q, want %q", given, again)
			}
			if got := readFile(t, "t.csv"); got != want {
				t.Errorf("saved %q once edited again, want %q", got, want)
			}
		})
		t.Run("xlsx/"+tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.xlsx")
			f := excelize.NewFile()
			if err := f.SetCellStr("Sheet1", "A1", "h"); err != nil {
				t.Fatal(err)
			}
			if err := f.SetCellStr("Sheet1", "A2", tc.cell); err != nil {
				t.Fatal(err)
			}
			if err := f.SaveAs(path); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			m := newTestWorkbookModelOpening(t, path)
			if given := editInEditor(t, m, 0, 0, tc.old, tc.changed); given != tc.given {
				t.Errorf("the editor was given %q, want %q", given, tc.given)
			}
			settlePreview(t, m)
			shown := strings.ReplaceAll(tc.saved, "\r\n", "\n")
			if got, _ := m.cellValue(0, 0); got != shown {
				t.Errorf("shown as %q, want %q", got, shown)
			}
			scanned, _ := m.scanEdits()
			if got, ok := scanned.Get(0, 0); ok && got != shown {
				t.Errorf("searched as %q, want %q", got, shown)
			}
			pressSave(t, m, "w")
			if got := workbookCell(t, path, "Sheet1", "A2"); got != tc.saved {
				t.Errorf("saved %q, want %q", got, tc.saved)
			}
		})
	}
}

// TestEdit_AnEditorThatOnlySavesChangesNothing saves every short text of
// letters, CRs and LFs as it was given, as an editor that writes CRLFs does,
// and as nano does, which makes every line break of a file the same: each
// made an edit of a cell the user had only looked at.
func TestEdit_AnEditorThatOnlySavesChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cell.txt")
	editors := map[string]func(string) string{
		"as it is": func(s string) string { return s },
		"CRLF":     func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
		"nano": func(s string) string {
			first, _, _ := strings.Cut(s, "\n")
			s = strings.ReplaceAll(s, "\r\n", "\n")
			if strings.HasSuffix(first, "\r") {
				s = strings.ReplaceAll(s, "\n", "\r\n")
			}
			return s
		},
	}
	values := []string{""}
	for from := 0; len(values) < 1000; {
		end := len(values)
		for _, v := range values[from:end] {
			values = append(values, v+"a", v+"\r", v+"\n")
		}
		from = end
	}
	for _, v := range values {
		for name, save := range editors {
			if strings.HasSuffix(v, "\r") && name != "as it is" {
				continue // the CR is given, to be taken out; such an editor can't keep it
			}
			if err := os.WriteFile(path, []byte(save(editorText(v)+"\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := readEditTempFile(path, v); err != nil || got != v {
				t.Errorf("%s: %q became %q, %v", name, v, got, err)
			}
		}
	}
}
