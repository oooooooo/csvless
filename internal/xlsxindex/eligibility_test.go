package xlsxindex

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// buildWorkbook saves what setup writes into a new workbook whose one
// sheet is "Sheet1", then applies each patch (old, new) to that sheet's
// XML, for cell metadata excelize itself cannot write.
func buildWorkbook(t *testing.T, setup func(xf *excelize.File), patches ...[2]string) string {
	t.Helper()
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	setup(xf)
	var buf bytes.Buffer
	if err := xf.Write(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "xl/worksheets/sheet1.xml" {
			s := string(data)
			for _, p := range patches {
				if !strings.Contains(s, p[0]) {
					t.Fatalf("sheet XML has no %q:\n%s", p[0], s)
				}
				s = strings.Replace(s, p[0], p[1], 1)
			}
			data = []byte(s)
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "book.xlsx")
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func set(t *testing.T, xf *excelize.File, cell string, v any) {
	t.Helper()
	if err := xf.SetCellValue("Sheet1", cell, v); err != nil {
		t.Fatal(err)
	}
}

func formula(t *testing.T, xf *excelize.File, cell, f string, opts ...excelize.FormulaOpts) {
	t.Helper()
	if err := xf.SetCellFormula("Sheet1", cell, f, opts...); err != nil {
		t.Fatal(err)
	}
}

// eligibleCells reports, for each cell name, whether the original
// workbook at path lets a preview write to it directly.
func eligibleCells(t *testing.T, path string, cells ...string) map[string]bool {
	t.Helper()
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	idx, err := wb.sheetEligibility(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range cells {
		col, row, err := excelize.CellNameToCoordinates(c)
		if err != nil {
			t.Fatal(err)
		}
		got[c] = idx.ordinary(col, row)
	}
	return got
}

func checkEligible(t *testing.T, got map[string]bool, want map[string]bool) {
	t.Helper()
	for c, w := range want {
		if got[c] != w {
			t.Errorf("%s ordinary = %v, want %v", c, got[c], w)
		}
	}
}

// TestSheetEligibility_SharedArrayAndMergedCellsAreNotOrdinary pins the
// cells a direct write cannot match a fresh rebuild on: writing over one
// changes state shared with other cells (a shared formula's followers, an
// array's members, a merged range), which a rebuild would get back.
func TestSheetEligibility_SharedArrayAndMergedCellsAreNotOrdinary(t *testing.T) {
	shared, array := excelize.STCellFormulaTypeShared, excelize.STCellFormulaTypeArray
	sharedRef, arrayRef := "B1:B3", "D1:D2"
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", 1)
		set(t, xf, "A2", 2)
		set(t, xf, "A3", 3)
		formula(t, xf, "B1", "=A1+1", excelize.FormulaOpts{Type: &shared, Ref: &sharedRef})
		formula(t, xf, "C1", "=A1*2")
		formula(t, xf, "D1", "=A1:A2*10", excelize.FormulaOpts{Type: &array, Ref: &arrayRef})
		set(t, xf, "E1", "m")
		if err := xf.MergeCell("Sheet1", "E1", "F2"); err != nil {
			t.Fatal(err)
		}
	})
	checkEligible(t, eligibleCells(t, path, "A1", "B1", "B2", "B3", "C1", "D1", "D2", "E1", "F2", "G9"), map[string]bool{
		"A1": true, "C1": true, "G9": true, // plain value, plain formula, empty
		"B1": false, "B2": false, "B3": false, // shared master and followers
		"D1": false, "D2": false, // array parent and member
		"E1": false, "F2": false, // merged anchor and alias
	})
}

// TestSheetEligibility_CellMetadataIsNotOrdinary covers metadata a direct
// write may leave behind or that excelize keeps elsewhere: error values,
// cell/value metadata (even when zero), formula flags such as ca, and
// attributes this check does not know.
func TestSheetEligibility_CellMetadataIsNotOrdinary(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		for _, c := range []string{"A1", "A2", "A3", "A4", "A5", "A6"} {
			set(t, xf, c, 1)
		}
		formula(t, xf, "B1", "=A1")
	},
		[2]string{`<c r="A1"`, `<c r="A1" t="e"`},
		[2]string{`<c r="A2"`, `<c r="A2" cm="0"`},
		[2]string{`<c r="A3"`, `<c r="A3" vm="1"`},
		[2]string{`<c r="A4"`, `<c r="A4" foo="1"`},
		[2]string{`<f>`, `<f ca="1">`},
	)
	checkEligible(t, eligibleCells(t, path, "A1", "A2", "A3", "A4", "A5", "B1"), map[string]bool{
		"A1": false, "A2": false, "A3": false, "A4": false, "B1": false,
		"A5": true,
	})
}

// TestSheetEligibility_UnknownStructureMakesNoCellOrdinary covers a sheet
// this check cannot read with certainty: it says no cell is ordinary, so
// every preview is rebuilt rather than guessed.
func TestSheetEligibility_UnknownStructureMakesNoCellOrdinary(t *testing.T) {
	for name, patch := range map[string][2]string{
		"cell without a reference": {`<c r="A1"`, `<c`},
		"alternate content":        {`<sheetData>`, `<sheetData><mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"/>`},
	} {
		t.Run(name, func(t *testing.T) {
			path := buildWorkbook(t, func(xf *excelize.File) {
				set(t, xf, "A1", 1)
				set(t, xf, "A2", 2)
			}, patch)
			checkEligible(t, eligibleCells(t, path, "A2", "Z99"), map[string]bool{"A2": false, "Z99": false})
		})
	}
}

// TestSheetEligibility_FindsTheSheetByRelationshipNotPosition covers a
// workbook whose sheet parts are not numbered in sheet order, as after
// sheets are reordered or deleted in Excel.
func TestSheetEligibility_FindsTheSheetByRelationshipNotPosition(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	if _, err := xf.NewSheet("second"); err != nil {
		t.Fatal(err)
	}
	if err := xf.MergeCell("Sheet1", "A1", "B1"); err != nil {
		t.Fatal(err)
	}
	if err := xf.SetCellValue("second", "A1", 1); err != nil {
		t.Fatal(err)
	}
	if err := xf.MoveSheet("second", "Sheet1"); err != nil {
		t.Skipf("this excelize cannot reorder sheets: %v", err)
	}
	path := filepath.Join(t.TempDir(), "moved.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	idx := map[string]*sheetEligibility{}
	for i, name := range wb.names {
		e, err := wb.sheetEligibility(i, nil)
		if err != nil {
			t.Fatal(err)
		}
		idx[name] = e
	}
	if !idx["second"].ordinary(1, 1) || idx["Sheet1"].ordinary(1, 1) {
		t.Errorf("A1 ordinary: second %v, Sheet1 %v; want true, false (Sheet1's A1 is merged)",
			idx["second"].ordinary(1, 1), idx["Sheet1"].ordinary(1, 1))
	}
}
