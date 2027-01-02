package xlsxindex

import (
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/edits"
)

// TestOddReferences covers sheets whose cells excelize finds in one place
// when it lists the rows, and in another when it is asked for one cell.
func TestOddReferences(t *testing.T) {
	const shared = `<f t="shared" ref="D1:D3" si="4">1+1</f>`
	for name, tc := range map[string]struct{ rows, merges string }{
		"a cell after a gap":           {`<row r="1"><c r="B1"><v>1</v></c><c r="D1">` + shared + `<v>2</v></c><c><v>7</v></c></row>`, ""},
		"a row without a number too":   {`<row><c r="B1"><v>1</v></c><c r="D1">` + shared + `<v>2</v></c><c><v>7</v></c></row>`, ""},
		"no result":                    {`<row><c r="B1"><v>1</v></c><c r="D1">` + shared + `</c><c><v>7</v></c></row>`, ""},
		"after a row without a number": {`<row/><row><c r="B2"><v>1</v></c><c><v>4</v></c><c>` + shared + `</c><c><v>7</v></c></row>`, ""},
		"a merged range the other way": {`<row r="1"><c r="B1"><v>1</v></c><c r="D1"><f>1+1</f></c><c><v>7</v></c></row>`, "D2:D1"},
	} {
		t.Run(name, func(t *testing.T) {
			merges := ""
			if tc.merges != "" {
				merges = `<mergeCells><mergeCell ref="` + tc.merges + `"/></mergeCells>`
			}
			path := rowsBook(t, `<sheetData>`+tc.rows+`</sheetData>`+merges, keptSST, nil)
			row := strings.Count(tc.rows, "<row") - 1
			check := func(path string) {
				t.Helper()
				if got := shown(t, path)[row]; len(got) != 5 || got[1] != "1" || got[3] != "2" || got[4] != "7" {
					t.Errorf("shown as %q", got)
				}
			}
			check(path)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			for col := range 6 {
				if f, _ := wb.FormulaAt(0, row, col, 0); (f == "=1+1") != (col == 3) {
					t.Errorf("the formula of column %d is %q", col+1, f)
				}
			}
			ov := edits.New()
			ov.Set(6, 0, "edited")
			saved := saveTo(t, wb, ov)
			check(saved)
			// What the sheet left out stays so.
			sheet := partOf(t, saved, "xl/worksheets/sheet1.xml")
			if !strings.Contains(sheet, `<c><v>7</v></c></row>`) || !strings.Contains(sheet, merges) {
				t.Errorf("saved as %s", sheet)
			}
		})
	}
}
