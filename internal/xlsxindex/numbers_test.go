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
			n := wb.Numbers(0)
			none := math.Inf(1)
			for at, want := range map[gridCell]float64{{1, 1}: none, {1, 2}: 1234.5, {1, 3}: none, {1, 4}: none, {1, 5}: -7, {1, 6}: -7, {2, 2}: 45300, {3, 2}: none, {1, 99}: none} {
				got, date, ok := n.At(at.row-1, at.col-1)
				if ok != (want != none) || ok && (got != want || date != (at.col == 2)) {
					t.Errorf("%v = %v, %v, %v, want %v", at, got, date, ok, want)
				}
			}
			for _, tc := range []struct {
				at           gridCell
				value, shown string
				want         float64
			}{
				{gridCell{1, 2}, "5.25", "$5", 5.25},
				{gridCell{1, 2}, "=B2", "$45,300", 45300},
				{gridCell{1, 4}, "", "$45,300", 45300}, // a formula's, reached by an edit
				{gridCell{2, 3}, "45301", "2024-01-10", 45301},
				{gridCell{2, 3}, "=B2", "2024-01-09", 45300},
				{gridCell{1, 2}, "abc", "abc", none},
				{gridCell{1, 2}, "=1/0", "#DIV/0!", none},
				{gridCell{3, 2}, "5", "5", none},
			} {
				if got, _, ok := n.Edited(tc.at.row-1, tc.at.col-1, tc.value, tc.shown); ok != (tc.want != none) || ok && got != tc.want {
					t.Errorf("%v edited to %s = %v, %v, want %v", tc.at, tc.value, got, ok, tc.want)
				}
			}
		})
	}
}
