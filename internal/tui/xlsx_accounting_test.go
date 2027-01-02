package tui

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestXlsx_AccountingFormulaAfterASave: an accounting format shows an empty
// cell as blanks, so a formula in one, saved without its result, was taken
// for one that has it, and showed nothing once reopened.
func TestXlsx_AccountingFormulaAfterASave(t *testing.T) {
	for id, want := range map[int]string{41: " 6 ", 42: " $6 ", 43: " 6.00 ", 44: " $6.00 "} {
		path := filepath.Join(t.TempDir(), "t.xlsx")
		f := excelize.NewFile()
		style, err := f.NewStyle(&excelize.Style{NumFmt: id})
		if err := errors.Join(err,
			f.SetCellStr("Sheet1", "A1", "h"),
			f.SetCellInt("Sheet1", "A2", 4),
			f.SetCellFormula("Sheet1", "B2", "A2+1"),
			f.SetCellStyle("Sheet1", "B2", "B2", style),
			f.SaveAs(path), f.Close()); err != nil {
			t.Fatal(err)
		}
		m := newTestWorkbookModelOpening(t, path)
		edit(m, 0, 0, "4", "5")
		settlePreview(t, m)
		pressSave(t, m, "w")
		again := newTestWorkbookModelOpening(t, path)
		if got, _ := again.cellValue(0, 1); got != want {
			t.Errorf("format %d: reopened as %q, want %q", id, got, want)
		}
	}
}
