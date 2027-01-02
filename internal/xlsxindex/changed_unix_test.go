//go:build unix

package xlsxindex

import (
	"errors"
	"io"
	"os"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

// TestSave_WorkbookWrittenOver covers another program writing another
// workbook over the open file in place: the edit would be put into it, in a
// row that may hold something else now. Elsewhere than on Unix the workbook
// is read whole when it is opened.
func TestSave_WorkbookWrittenOver(t *testing.T) {
	one := rowsBook(t, `<sheetData><row r="1"><c r="A1"><v>1</v></c></row></sheetData>`, keptSST, nil)
	other := rowsBook(t, `<sheetData><row r="1"><c r="A1"><v>0</v></c></row><row r="2"><c r="A2"><v>1</v></c></row></sheetData>`, keptSST, nil)
	for name, tc := range map[string]struct {
		now  string
		want error
	}{"another": {other, csvindex.ErrMoved}, "the same": {one, nil}} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(one)
			if err != nil {
				t.Fatal(err)
			}
			path := t.TempDir() + "/t.xlsx"
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			if data, err = os.ReadFile(tc.now); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			ov := edits.New()
			ov.Set(0, 0, "7")
			if err := wb.Save(io.Discard, map[int]*edits.Overlay{0: ov}, 0); !errors.Is(err, tc.want) {
				t.Errorf("Save = %v, want %v", err, tc.want)
			}
		})
	}
}
