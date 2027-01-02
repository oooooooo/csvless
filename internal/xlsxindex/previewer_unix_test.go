//go:build unix

package xlsxindex

import (
	"os"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestPreviewer_RereadsAFileChangedInPlace covers another program
// rewriting the workbook file in place (same file, new contents) during
// a session: the formulas and values read for an earlier request must not be
// used any more. The values are checked against a session of the new file, as
// this one's save is refused (see Workbook.changed).
func TestPreviewer_RereadsAFileChangedInPlace(t *testing.T) {
	write := func(path string, a1 int) string {
		xf := excelize.NewFile()
		defer func() { _ = xf.Close() }()
		if err := xf.SetCellValue("Sheet1", "A1", a1); err != nil {
			t.Fatal(err)
		}
		if path == "" {
			path = t.TempDir() + "/book.xlsx"
			if err := xf.SaveAs(path); err != nil {
				t.Fatal(err)
			}
			return path
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := xf.Write(f); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := write("", 10)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	p := newTestPreviewer(t, wb)

	b1, c1 := PreviewCell{0, 0, 1}, PreviewCell{0, 0, 2}
	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{b1: "=A1"}}, 1)
	write(path, 2000) // a different size too
	now, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = now.Close() })
	checkAgainstSave(t, now, p, PreviewSnapshot{Edits: map[PreviewCell]string{b1: "=A1", c1: "=A1+1"}}, 2)
}
