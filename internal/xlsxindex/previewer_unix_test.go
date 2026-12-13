//go:build unix

package xlsxindex

import (
	"os"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

// TestPreviewer_RebuildsWhenTheFileChangesInPlace covers another program
// rewriting the workbook file in place (same file, new contents) during
// a session: a save reads the new contents, but new edits were written
// into the workbook built from the old ones, so a formula showed the old
// value. The file's size and modification time are checked before
// building on the kept workbook.
func TestPreviewer_RebuildsWhenTheFileChangesInPlace(t *testing.T) {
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
	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{b1: "=A1", c1: "=A1+1"}}, 2)
}

// TestPreviewer_InPlaceChangeRereadsEligibilityWithoutAWorkbook covers the
// same change when no workbook is kept at that moment (U removed the last
// formula): the check only ran with a kept workbook, so eligibility read
// from the old file survived, and an edit to a cell the new file merges
// was written directly, showing 9 where the saved file gives 7.
func TestPreviewer_InPlaceChangeRereadsEligibilityWithoutAWorkbook(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "E1", 1)
		set(t, xf, "E2", 2)
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	p := newTestPreviewer(t, wb)

	e1, e2, f1 := PreviewCell{0, 0, 4}, PreviewCell{0, 1, 4}, PreviewCell{0, 0, 5}
	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{f1: "=E1"}}, 1)
	for !p.eligibilityRead(0) {
		time.Sleep(time.Millisecond)
	}
	p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{}}, 2) // no formulas: no workbook kept
	nextResult(t, p)

	merged := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "E1", 1)
		set(t, xf, "E2", 2)
		if err := xf.MergeCell("Sheet1", "E1", "E2"); err != nil {
			t.Fatal(err)
		}
	})
	data, err := os.ReadFile(merged)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{f1: "=E1", e2: "7"}}, 3)
	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{f1: "=E1", e2: "7", e1: "9"}}, 4)
}
