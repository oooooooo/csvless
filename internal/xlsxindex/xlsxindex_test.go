package xlsxindex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// writeWorkbook builds an .xlsx file with sheets named (in order) and
// containing the given rows, returning its path.
func writeWorkbook(t *testing.T, sheets map[string][][]string, order []string) string {
	t.Helper()

	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })

	for i, name := range order {
		if i == 0 {
			if err := xf.SetSheetName("Sheet1", name); err != nil {
				t.Fatalf("SetSheetName: %v", err)
			}
		} else if _, err := xf.NewSheet(name); err != nil {
			t.Fatalf("NewSheet(%q): %v", name, err)
		}
		for r, row := range sheets[name] {
			for c, val := range row {
				cell, err := excelize.CoordinatesToCellName(c+1, r+1)
				if err != nil {
					t.Fatalf("CoordinatesToCellName: %v", err)
				}
				if err := xf.SetCellStr(name, cell, val); err != nil {
					t.Fatalf("SetCellStr(%q,%q): %v", name, cell, err)
				}
			}
		}
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	return path
}

func TestOpen_FirstSheetReadyImmediately(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{
		"one": {{"name", "age"}, {"alice", "30"}, {"bob", "40"}},
		"two": {{"x"}, {"1"}},
	}, []string{"one", "two"})

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	if got, want := wb.Names(), []string{"one", "two"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Names() = %v, want %v", got, want)
	}

	file, ready, err := wb.Sheet(0)
	if err != nil {
		t.Fatalf("Sheet(0) error: %v", err)
	}
	if !ready {
		t.Fatal("Sheet(0) not ready immediately after Open")
	}
	if file == nil {
		t.Fatal("Sheet(0) file is nil")
	}
	if got := file.RowCount(); got != 3 {
		t.Fatalf("RowCount() = %d, want 3", got)
	}
	row, err := file.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row) != 2 || row[0] != "alice" || row[1] != "30" {
		t.Fatalf("Row(1) = %v, want [alice 30]", row)
	}
}

func TestOpen_RestSheetsLoadInBackground(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{
		"one": {{"a"}},
		"two": {{"b"}, {"1"}, {"2"}},
	}, []string{"one", "two"})

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	deadline := time.Now().Add(2 * time.Second)
	for {
		file, ready, err := wb.Sheet(1)
		if err != nil {
			t.Fatalf("Sheet(1) error: %v", err)
		}
		if ready {
			if file == nil {
				t.Fatal("Sheet(1) ready but file is nil")
			}
			if got := file.RowCount(); got != 3 {
				t.Fatalf("RowCount() = %d, want 3", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Sheet(1) never became ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestIndexOf(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{
		"one": {{"a"}},
		"two": {{"b"}},
	}, []string{"one", "two"})

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	if i, ok := wb.IndexOf("two"); !ok || i != 1 {
		t.Fatalf("IndexOf(two) = (%d, %v), want (1, true)", i, ok)
	}
	if _, ok := wb.IndexOf("missing"); ok {
		t.Fatal("IndexOf(missing) reported found")
	}
}

func TestVisible(t *testing.T) {
	xf := excelize.NewFile()
	if err := xf.SetSheetName("Sheet1", "one"); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	if _, err := xf.NewSheet("two"); err != nil {
		t.Fatalf("NewSheet: %v", err)
	}
	if _, err := xf.NewSheet("three"); err != nil {
		t.Fatalf("NewSheet: %v", err)
	}
	if err := xf.SetSheetVisible("two", false); err != nil {
		t.Fatalf("SetSheetVisible: %v", err)
	}
	path := filepath.Join(t.TempDir(), "hidden.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	_ = xf.Close()

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	for i, want := range []bool{true, false, true} {
		if got := wb.Visible(i); got != want {
			t.Errorf("Visible(%d) = %v, want %v (sheet %q)", i, got, want, wb.Names()[i])
		}
	}
}

func TestOpen_DefaultSheet(t *testing.T) {
	// excelize always creates a default "Sheet1", so a freshly-saved
	// workbook with no explicit sheets still has exactly one.
	xf := excelize.NewFile()
	path := filepath.Join(t.TempDir(), "empty.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	_ = xf.Close()

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if wb.Len() != 1 {
		t.Fatalf("Len() = %d, want 1 (default sheet)", wb.Len())
	}
}

// TestSave_AppliesOverlaysAndPreservesOtherSheets covers the round trip a
// real "w" drives (see internal/tui's startSaveWorkbook): editing sheet
// "one" only should leave sheet "two" byte-for-byte as it was, while
// sheet "one" ends up with the edited cell changed and every untouched
// cell (including in the header row, which sits above headerRows and thus
// outside the overlay's own data-row indexing) unchanged.
func TestSave_AppliesOverlaysAndPreservesOtherSheets(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{
		"one": {{"name", "zip"}, {"alice", "007"}, {"bob", "013"}},
		"two": {{"x"}, {"1"}},
	}, []string{"one", "two"})

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ready, _ := wb.Sheet(1); ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sheet 1 never finished loading")
		}
		time.Sleep(time.Millisecond)
	}

	// Data row 1 (bob), column 1 (zip), on sheet "one" (index 0): headerRows
	// is 1, so this is worksheet row 1(header)+1(alice)+1(bob)+1(1-based) = B3.
	ov := edits.New()
	ov.Set(1, 1, "042") // a leading zero, to confirm SetCellStr keeps it literal

	outPath := filepath.Join(t.TempDir(), "saved.xlsx")
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("os.Create: %v", err)
	}
	if err := wb.Save(out, map[int]*edits.Overlay{0: ov}, 1); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("closing saved file: %v", err)
	}

	saved, err := Open(outPath)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	t.Cleanup(func() { _ = saved.Close() })
	deadline = time.Now().Add(2 * time.Second)
	for {
		if _, ready, _ := saved.Sheet(1); ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("saved sheet 1 never finished loading")
		}
		time.Sleep(time.Millisecond)
	}

	one, _, _ := saved.Sheet(0)
	if got, err := one.Row(0); err != nil || got[0] != "name" || got[1] != "zip" {
		t.Errorf("sheet one header = %v, %v; want [name zip] unchanged", got, err)
	}
	if got, err := one.Row(1); err != nil || got[0] != "alice" || got[1] != "007" {
		t.Errorf("sheet one row 1 = %v, %v; want [alice 007] unchanged", got, err)
	}
	if got, err := one.Row(2); err != nil || got[0] != "bob" || got[1] != "042" {
		t.Errorf("sheet one row 2 = %v, %v; want [bob 042] (edited, leading zero preserved)", got, err)
	}

	two, _, _ := saved.Sheet(1)
	if got, err := two.Row(0); err != nil || got[0] != "x" {
		t.Errorf("sheet two row 0 = %v, %v; want [x] unchanged", got, err)
	}
	if got, err := two.Row(1); err != nil || got[0] != "1" {
		t.Errorf("sheet two row 1 = %v, %v; want [1] unchanged", got, err)
	}
}

// TestSave_NilOrEmptyOverlaySkipsSheet covers the no-edits case Save's
// caller (startSaveWorkbook) hits for every sheet the user never edited:
// a nil entry, or a present-but-empty Overlay, must write that sheet back
// untouched rather than erroring or zeroing it out.
func TestSave_NilOrEmptyOverlaySkipsSheet(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{
		"one": {{"a"}, {"b"}},
	}, []string{"one"})

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	outPath := filepath.Join(t.TempDir(), "saved.xlsx")
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("os.Create: %v", err)
	}
	overlays := map[int]*edits.Overlay{0: nil, 1: edits.New()}
	if err := wb.Save(out, overlays, 0); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("closing saved file: %v", err)
	}

	saved, err := Open(outPath)
	if err != nil {
		t.Fatalf("reopening saved workbook: %v", err)
	}
	t.Cleanup(func() { _ = saved.Close() })
	one, _, _ := saved.Sheet(0)
	if got, err := one.Row(1); err != nil || got[0] != "b" {
		t.Errorf("row 1 = %v, %v; want [b] unchanged", got, err)
	}
}

// TestSheetToCSV_FormulaFallbackForMissingCache covers the gap found by
// hand: a formula cell written by something other than Excel/LibreOffice
// (here, SetCellFormula with no accompanying SetCellValue — the same shape
// a script using e.g. openpyxl would produce) has no cached result, so
// Rows/Columns alone returns "". fillFormulaFallbacks should recompute it.
func TestSheetToCSV_FormulaFallbackForMissingCache(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	mustSetCell(t, xf, sheet, "A1", "label")
	mustSetCell(t, xf, sheet, "B1", "value")
	mustSetCell(t, xf, sheet, "A2", "x")
	if err := xf.SetCellValue(sheet, "B2", 100); err != nil {
		t.Fatalf("SetCellValue: %v", err)
	}
	mustSetCell(t, xf, sheet, "A3", "y")
	if err := xf.SetCellFormula(sheet, "B3", "=B2+50"); err != nil {
		t.Fatalf("SetCellFormula: %v", err)
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatalf("Sheet(0): %v", err)
	}
	row, err := file.Row(2)
	if err != nil {
		t.Fatalf("Row(2): %v", err)
	}
	if len(row) != 2 || row[0] != "y" || row[1] != "150" {
		t.Fatalf("Row(2) = %v, want [y 150]", row)
	}
}

// TestSheetToCSV_FormulaFallbackLeavesUncomputableFormulaBlank ensures a
// formula excelize's calc engine can't evaluate doesn't fail the whole
// sheet load — the cell just stays blank, same as before this fallback
// existed.
func TestSheetToCSV_FormulaFallbackLeavesUncomputableFormulaBlank(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	mustSetCell(t, xf, sheet, "A1", "label")
	mustSetCell(t, xf, sheet, "B1", "value")
	mustSetCell(t, xf, sheet, "A2", "marker")
	if err := xf.SetCellFormula(sheet, "B2", "=NOSUCHFUNCTION(1)"); err != nil {
		t.Fatalf("SetCellFormula: %v", err)
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatalf("Sheet(0): %v", err)
	}
	row, err := file.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row) != 2 || row[0] != "marker" || row[1] != "" {
		t.Fatalf("Row(1) = %v, want [marker \"\"] (uncomputable formula left blank)", row)
	}
}

// TestSheetToCSV_MergedCellsFillValue covers both merge shapes found by
// hand to come back blank from Rows/Columns: a vertical merge (B2:B4) and
// a horizontal one (D2:E2) on the same sheet, plus a merge (F2:G2) whose
// right edge extends past what the row would otherwise report, requiring
// fillMergedCells to grow the record.
func TestSheetToCSV_MergedCellsFillValue(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	mustSetCell(t, xf, sheet, "A1", "id")
	mustSetCell(t, xf, sheet, "B1", "group")
	mustSetCell(t, xf, sheet, "C1", "note")
	mustSetCell(t, xf, sheet, "D1", "h1")
	mustSetCell(t, xf, sheet, "E1", "h2")

	mustSetCell(t, xf, sheet, "A2", "1")
	mustSetCell(t, xf, sheet, "B2", "Team A")
	mustSetCell(t, xf, sheet, "C2", "n2")
	mustSetCell(t, xf, sheet, "D2", "wide")
	if err := xf.MergeCell(sheet, "B2", "B4"); err != nil {
		t.Fatalf("MergeCell(B2:B4): %v", err)
	}
	if err := xf.MergeCell(sheet, "D2", "E2"); err != nil {
		t.Fatalf("MergeCell(D2:E2): %v", err)
	}

	mustSetCell(t, xf, sheet, "A3", "2")
	mustSetCell(t, xf, sheet, "C3", "n3")

	mustSetCell(t, xf, sheet, "A4", "3")
	mustSetCell(t, xf, sheet, "C4", "n4")

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatalf("Sheet(0): %v", err)
	}

	row2, err := file.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if want := []string{"1", "Team A", "n2", "wide", "wide"}; !equalRows(row2, want) {
		t.Fatalf("Row(1) = %v, want %v", row2, want)
	}

	row3, err := file.Row(2)
	if err != nil {
		t.Fatalf("Row(2): %v", err)
	}
	if want := []string{"2", "Team A", "n3"}; !equalRows(row3, want) {
		t.Fatalf("Row(2) = %v, want %v", row3, want)
	}

	row4, err := file.Row(3)
	if err != nil {
		t.Fatalf("Row(3): %v", err)
	}
	if want := []string{"3", "Team A", "n4"}; !equalRows(row4, want) {
		t.Fatalf("Row(3) = %v, want %v", row4, want)
	}
}

// TestFormulaAt covers Workbook.FormulaAt: a formula cell reports its
// formula text and ok=true, a plain value cell reports ok=false, and an
// out-of-range sheet index fails closed rather than panicking.
func TestFormulaAt(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	mustSetCell(t, xf, sheet, "A1", "label")
	mustSetCell(t, xf, sheet, "B1", "value")
	mustSetCell(t, xf, sheet, "A2", "x")
	if err := xf.SetCellValue(sheet, "B2", 100); err != nil {
		t.Fatalf("SetCellValue: %v", err)
	}
	mustSetCell(t, xf, sheet, "A3", "y")
	if err := xf.SetCellFormula(sheet, "B3", "=B2+50"); err != nil {
		t.Fatalf("SetCellFormula: %v", err)
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	// Data row 1 (0-based, header excluded) is worksheet row 3 ("y",
	// "=B2+50"), column 1 (B).
	if formula, ok := wb.FormulaAt(0, 1, 1, 1); !ok || formula != "=B2+50" {
		t.Fatalf("FormulaAt(formula cell) = (%q, %v), want (\"=B2+50\", true)", formula, ok)
	}
	// Data row 0 ("x", 100), column 1 (B): a plain value, not a formula.
	if formula, ok := wb.FormulaAt(0, 0, 1, 1); ok {
		t.Fatalf("FormulaAt(value cell) = (%q, true), want ok=false", formula)
	}
	if _, ok := wb.FormulaAt(5, 0, 0, 1); ok {
		t.Fatal("FormulaAt(out-of-range sheet index) reported ok=true")
	}
}

// TestFormulaAt_NormalizesLeadingEquals covers a formula stored without a
// leading "=" (the OOXML <f> element's actual on-disk shape — see
// FormulaAt's doc): FormulaAt should still report it in the "=..." form
// users expect from Excel's formula bar.
func TestFormulaAt_NormalizesLeadingEquals(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	sheet := "Sheet1"
	if err := xf.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	mustSetCell(t, xf, sheet, "A1", "x")
	if err := xf.SetCellValue(sheet, "B1", 10); err != nil {
		t.Fatalf("SetCellValue: %v", err)
	}
	if err := xf.SetCellFormula(sheet, "C1", "B1*2"); err != nil {
		t.Fatalf("SetCellFormula: %v", err)
	}

	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	wb, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	if formula, ok := wb.FormulaAt(0, 0, 2, 0); !ok || formula != "=B1*2" {
		t.Fatalf("FormulaAt = (%q, %v), want (\"=B1*2\", true)", formula, ok)
	}
}

// mustSetCell is a small wrapper around SetCellStr for tests that build an
// xlsx by hand rather than via writeWorkbook (formulas and merges have no
// place in writeWorkbook's plain [][]string shape).
func mustSetCell(t *testing.T, xf *excelize.File, sheet, cell, value string) {
	t.Helper()
	if err := xf.SetCellStr(sheet, cell, value); err != nil {
		t.Fatalf("SetCellStr(%q, %q): %v", cell, value, err)
	}
}

func equalRows(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestSave_NumbersStayNumbers covers an edited number that was saved as a
// text: SUM left it out in Excel and LibreOffice, and A1>5 was true for
// 2. What may be a code stays the text that was typed.
func TestSave_NumbersStayNumbers(t *testing.T) {
	var textStyle int
	path := buildWorkbook(t, func(xf *excelize.File) {
		var err error
		if textStyle, err = xf.NewStyle(&excelize.Style{NumFmt: 49}); err != nil {
			t.Fatal(err)
		}
		set(t, xf, "A1", 1)
		set(t, xf, "A2", "12")
		set(t, xf, "A3", true)
		formula(t, xf, "A4", `"x"`)
		set(t, xf, "A5", "")
		set(t, xf, "A6", 1)
		if err := xf.SetCellStyle("Sheet1", "A6", "A6", textStyle); err != nil {
			t.Fatal(err)
		}
		if err := xf.SetColStyle("Sheet1", "C", textStyle); err != nil {
			t.Fatal(err)
		}
		if err := xf.MergeCell("Sheet1", "A8", "B8"); err != nil {
			t.Fatal(err)
		}
		hidden := `0;0;0;""`
		hidesText, err := xf.NewStyle(&excelize.Style{CustomNumFmt: &hidden})
		if err != nil {
			t.Fatal(err)
		}
		set(t, xf, "A9", "12")
		if err := xf.SetCellStyle("Sheet1", "A9", "A9", hidesText); err != nil {
			t.Fatal(err)
		}
		// Only a merged range's first cell counts.
		if err := xf.SetCellStyle("Sheet1", "B8", "B8", textStyle); err != nil {
			t.Fatal(err)
		}
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	for _, tc := range []struct {
		ref, value string
		number     bool
	}{
		{"A1", "2", true},
		{"A1", "-1.50", true},
		{"A1", "0", true},
		{"A1", "0.05", true},
		{"A1", "007", false},
		{"A1", "1,000", false},
		{"A1", "1e3", false},
		{"A1", " 2", false},
		{"A1", "+2", false},
		{"A1", ".5", false},
		{"A1", "NaN", false},
		{"A1", "123456789012345", true},
		{"A1", "1234567890123456", false},
		{"A1", "", false},
		{"A2", "13", false}, // a code before
		{"A3", "3", true},
		{"A4", "3", true}, // a formula before
		{"A5", "3", true},
		{"A6", "3", false},  // formatted as text
		{"B1", "3", true},   // empty before
		{"C1", "3", false},  // in a column formatted as text
		{"B8", "3", true},   // in a merged range
		{"A9", "13", false}, // a code its format hides
	} {
		c := previewCell(t, tc.ref)
		ov := edits.New()
		ov.Set(c.Row, c.Col, tc.value)
		xf, err := excelize.OpenFile(saveTo(t, wb, ov))
		if err != nil {
			t.Fatal(err)
		}
		kind, err := xf.GetCellType("Sheet1", tc.ref)
		if err != nil {
			t.Fatal(err)
		}
		if number := kind == excelize.CellTypeUnset || kind == excelize.CellTypeNumber; number != tc.number {
			t.Errorf("%s set to %q is a number: %v, want %v", tc.ref, tc.value, number, tc.number)
		}
		if got, _ := xf.GetCellValue("Sheet1", tc.ref, excelize.Options{RawCellValue: true}); got != tc.value {
			t.Errorf("%s set to %q reads %q", tc.ref, tc.value, got)
		}
		_ = xf.Close()

		// The preview takes it for the same. B8 itself is empty, as in
		// Excel.
		sum := "=SUM(" + strings.Replace(tc.ref, "B8", "A8", 1) + ")"
		p := newTestPreviewer(t, wb)
		at := PreviewCell{0, 20, 0}
		p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{c: tc.value, at: sum}}, 1)
		if got := nextResult(t, p).Values[at]; (got.Err == nil && got.Value != "0") != (tc.number && tc.value != "0") {
			t.Errorf("SUM of %s set to %q previews %+v", tc.ref, tc.value, got)
		}
	}
}
