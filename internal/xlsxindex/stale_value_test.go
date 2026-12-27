package xlsxindex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// TestSave_FormulaOverAValueDropsTheOldValue covers a formula entered
// over a cell that held something. The saved cell kept what it held as the
// formula's result: a text cell's index into the shared strings (12, say),
// a number, an earlier formula's result. Every reader that trusts stored
// results showed it, csvless included.
func TestSave_FormulaOverAValueDropsTheOldValue(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  string // the cell's XML before the edit
	}{
		{"text", ""}, // B1 as excelize writes it: an index into the shared strings
		{"inline text", `<c r="B1" t="inlineStr"><is><t>old</t></is></c>`},
		{"number", `<c r="B1"><v>42</v></c>`},
		{"bool", `<c r="B1" t="b"><v>1</v></c>`},
		{"error", `<c r="B1" t="e"><v>#N/A</v></c>`},
		{"date", `<c r="B1" t="d"><v>2026-12-26</v></c>`},
		{"formula with a number", `<c r="B1"><f>A1*2</f><v>42</v></c>`},
		{"formula with text", `<c r="B1" t="str"><f>A1&amp;"x"</f><v>7x</v></c>`},
		{"array formula", `<c r="B1"><f t="array" ref="B1">A1*2</f><v>42</v></c>`},
		{"empty", `<c r="B1"/>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patches [][2]string
			if tc.old != "" {
				patches = append(patches, [2]string{`<c r="B1" t="s"><v>0</v></c>`, tc.old})
			}
			path := buildWorkbook(t, func(xf *excelize.File) {
				set(t, xf, "A1", 7)
				set(t, xf, "B1", "old")
				set(t, xf, "C1", "kept")
			}, patches...)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(0, 1, "=A1*3")
			saved := saveTo(t, wb, ov)

			xf, err := excelize.OpenFile(saved)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = xf.Close() })
			if got, err := xf.GetCellFormula("Sheet1", "B1"); err != nil || got != "=A1*3" {
				t.Errorf("saved formula = %q, %v, want =A1*3", got, err)
			}
			if got, err := xf.GetCellValue("Sheet1", "B1", excelize.Options{RawCellValue: true}); err != nil || got != "" {
				t.Errorf("saved result = %q, %v, want none", got, err)
			}
			again, err := Open(saved)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = again.Close() })
			csv, err := sheetToCSV(again.xf, "Sheet1")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(csv)); got != "7,21,kept" {
				t.Errorf("reopened sheet = %q, want 7,21,kept", got)
			}
		})
	}
}

// TestSave_FormulaOverASharedFormulaWithoutAnIndex covers a malformed
// shared formula (no si): emptying such a cell through excelize panics, so
// the save would end csvless with the edits unsaved.
func TestSave_FormulaOverASharedFormulaWithoutAnIndex(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", 7)
		set(t, xf, "B1", 1)
		set(t, xf, "C1", 2)
	}, [2]string{`<c r="B1"><v>1</v></c>`, `<c r="B1"><f t="shared" ref="B1:C1">A1*2</f><v>14</v></c>`},
		[2]string{`<c r="C1"><v>2</v></c>`, `<c r="C1"><f t="shared" si="0"/><v>28</v></c>`})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 1, "=A1*3")
	xf, err := excelize.OpenFile(saveTo(t, wb, ov))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = xf.Close() })
	if got, err := xf.CalcCellValue("Sheet1", "B1"); err != nil || got != "21" {
		t.Errorf("saved B1 calculates to %q, %v, want 21", got, err)
	}
}

// TestSave_FormulaOverAFormulaKeepsTheCalcChain covers the workbook's list
// of formula cells. An entry without a sheet (i) takes the one before it,
// so dropping B1's entry would move B2's to no sheet; B1 still holds a
// formula, so the list stays right as it is.
func TestSave_FormulaOverAFormulaKeepsTheCalcChain(t *testing.T) {
	const part = "xl/calcChain.xml"
	const chain = `<calcChain xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<c r="B1" i="1"></c><c r="B2"></c></calcChain>`
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", 7)
		set(t, xf, "C1", "text")
		formula(t, xf, "B1", "A1*2")
		formula(t, xf, "B2", "A1*4")
		xf.Pkg.Store(part, []byte(chain))
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 1, "=A1*3")
	ov.Set(0, 2, "=A1*5")
	xf, err := excelize.OpenFile(saveTo(t, wb, ov))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = xf.Close() })
	got, _ := xf.Pkg.Load(part)
	if b, _ := got.([]byte); !strings.Contains(string(b), chain) {
		t.Errorf("saved calc chain = %q, want %q", b, chain)
	}
}

// saveTo saves wb with ov on its first sheet, and returns the new file.
func saveTo(t *testing.T, wb *Workbook, ov *edits.Overlay) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved.xlsx")
	saveSheets(t, wb, path, map[int]*edits.Overlay{0: ov})
	return path
}

func saveSheets(t *testing.T, wb *Workbook, path string, overlays map[int]*edits.Overlay) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.Save(f, overlays, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
