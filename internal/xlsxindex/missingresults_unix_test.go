//go:build unix

package xlsxindex

import (
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestSheetToCSV_UnreadableSource: which formulas have no result can't be
// told then, and leaving them empty would hide it. Elsewhere the source is
// kept in memory, and stays readable.
func TestSheetToCSV_UnreadableSource(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", 5)
		formula(t, xf, "B1", "A1*2")
		set(t, xf, "C1", 1)
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.src.close(); err != nil {
		t.Fatal(err)
	}
	if csv, _, _, err := wb.sheetToCSV(0); err == nil {
		t.Errorf("the sheet reads %q without an error", csv)
	}
}
