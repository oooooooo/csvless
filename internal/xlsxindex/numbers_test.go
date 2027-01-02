package xlsxindex

import (
	"math"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestNumbers reads the numbers of the cells in a number format, in the ways
// a sheet may be written.
func TestNumbers(t *testing.T) {
	money, day := `"$"#,##0`, "yyyy-mm-dd"
	src := buildWorkbook(t, func(xf *excelize.File) {
		for col, format := range []*string{&money, &day} {
			style, err := xf.NewStyle(&excelize.Style{CustomNumFmt: format})
			if err != nil {
				t.Fatal(err)
			}
			name := string(rune('A' + col))
			if err := xf.SetCellStyle("Sheet1", name+"1", name+"9", style); err != nil {
				t.Fatal(err)
			}
		}
		for at, v := range map[string]any{"A1": "text", "A2": 1234.5, "A3": true, "A5": -7, "B2": 45300, "C2": 9} {
			if err := xf.SetCellValue("Sheet1", at, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := xf.MergeCell("Sheet1", "A5", "A6"); err != nil {
			t.Fatal(err)
		}
	})
	for name, rewrite := range map[string]func(string) string{
		"as excelize writes it": func(s string) string { return s },
		"in single quotes": func(s string) string {
			if !strings.Contains(s, "<sheetData") {
				return s
			}
			return strings.ReplaceAll(s, `"`, "'")
		},
		"with one that is none": func(s string) string {
			return strings.Replace(s, `<c r="A4" s="1"`, `<c r="A4" s="1"><v>nan</v></c><c r="Z4"`, 1)
		},
		"without references": func(s string) string {
			return strings.NewReplacer(`<c r="A2"`, "<c", `<c r="B2"`, "<c").Replace(s)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := t.TempDir() + "/n.xlsx"
			rewriteArchive(t, src, path, rewrite)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			n, err := wb.Numbers(0, func() bool { return false })
			if err != nil {
				t.Fatal(err)
			}
			none := math.Inf(1)
			for at, want := range map[gridCell]float64{{1, 1}: none, {1, 2}: 1234.5, {1, 3}: none, {1, 4}: none, {1, 5}: -7, {1, 6}: -7, {2, 2}: 45300, {3, 2}: none, {1, 99}: none} {
				got, date, ok := n.At(at.row-1, at.col-1)
				if ok != (want != none) || ok && (got != want || date != (at.col == 2)) {
					t.Errorf("%v = %v, %v, %v, want %v", at, got, date, ok, want)
				}
			}
		})
	}
}

// TestPreviewer_Numbers covers the number a calculated cell in a number
// format goes with: the one it shows, and none for a text of more digits
// than a number has.
func TestPreviewer_Numbers(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		money := `"$"#,##0`
		style, err := xf.NewStyle(&excelize.Style{CustomNumFmt: &money})
		if err != nil {
			t.Fatal(err)
		}
		if err := xf.SetCellStyle("Sheet1", "B1", "B9", style); err != nil {
			t.Fatal(err)
		}
		for at, v := range map[string]string{"A1": "9007199254740993", "A2": "60"} {
			if err := xf.SetCellStr("Sheet1", at, v); err != nil {
				t.Fatal(err)
			}
		}
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	p := newTestPreviewer(t, wb)
	values := map[PreviewCell]string{
		{Row: 0, Col: 1}: "=A1", {Row: 1, Col: 1}: "=A2*20",
		{Row: 2, Col: 1}: "=RANDBETWEEN(1,1000000000)", {Row: 3, Col: 1}: "=1234.5",
	}
	p.Request(PreviewSnapshot{Edits: values}, 1)
	got := nextResult(t, p).Values
	for row, want := range []float64{0, 1200, -1, 1234.5} {
		v := got[PreviewCell{Row: row, Col: 1}]
		number, _, ok := wb.CalculatedNumber(v)
		if want < 0 {
			if shown := wb.entries.show(wb.entries.of(wb.xf, v.style), v.number); !ok || shown != v.Value {
				t.Errorf("B%d shows %q, and its number is %v, %v", row+1, v.Value, number, ok)
			}
		} else if ok != (want > 0) || ok && number != want {
			t.Errorf("B%d = %+v, number %v, %v, want %v", row+1, v, number, ok, want)
		}
	}
}
