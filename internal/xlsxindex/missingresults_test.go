package xlsxindex

import (
	"slices"
	"testing"

	"github.com/xuri/excelize/v2"
)

// openRow opens a workbook whose first sheet has rows as its rows' XML, and
// the range merged if any, and returns its row n.
func openRow(t *testing.T, rows string, n int, merged string) []string {
	t.Helper()
	merges := ""
	if merged != "" {
		merges = `<mergeCells count="1"><mergeCell ref="` + merged + `"/></mergeCells>`
	}
	path := buildWorkbook(t, func(*excelize.File) {}, [2]string{"<sheetData></sheetData>", "<sheetData>" + rows + "</sheetData>" + merges})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatal(err)
	}
	row, err := file.Row(n)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// TestOpen_ResultsTheFileHolds: only a formula without a result is
// calculated. In each case A1 is 5 and A3 is empty; B1 holds the formula.
func TestOpen_ResultsTheFileHolds(t *testing.T) {
	const f = `<f>IF(A3="","",A3*2)</f>`
	for _, tc := range []struct{ name, cell, want string }{
		{"an empty text, as Excel writes it", `<c r="B1" t="str">` + f + `<v></v></c>`, ""},
		{"an empty text in a short element", `<c r="B1" t="str">` + f + `<v/></c>`, ""},
		{"an empty text that would show an error", `<c r="B1" t="str"><f>IF(A3="","",VLOOKUP(A3,A1:A1,1,FALSE))</f><v></v></c>`, ""},
		{"an empty text in a cell without a reference", `<c t="str">` + f + `<v></v></c>`, ""},
		{"an empty inline text", `<c r="B1" t="inlineStr">` + f + `<is><t></t></is></c>`, ""},
		{"an empty text of a shared formula", `<c r="B1" t="str"><f t="shared" ref="B1:B2" si="0">IF(A3="","",A3*2)</f><v></v></c>`, ""},
		{"no result, as openpyxl and XlsxWriter write it", `<c r="B1"><f>A1*2</f><v></v></c>`, "10"},
		{"no result, as excelize and csvless write it", `<c r="B1" t="str"><f>A1*2</f></c>`, "10"},
		{"no result and no type", `<c r="B1"><f>A1*2</f></c>`, "10"},
		{"a number", `<c r="B1"><f>A1*2</f><v>7</v></c>`, "7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := openRow(t, `<row r="1"><c r="A1"><v>5</v></c>`+tc.cell+`<c r="C1"><v>1</v></c></row>`, 0, "")
			if want := []string{"5", tc.want, "1"}; !slices.Equal(row, want) {
				t.Errorf("the row reads %q, want %q", row, want)
			}
		})
	}
}

// TestOpen_ResultsOfSharedAndMergedCells covers a follower, whose <f> has no
// text, and a merged range, whose other cells excelize gives the formula of
// the first.
func TestOpen_ResultsOfSharedAndMergedCells(t *testing.T) {
	row := openRow(t, `<row r="1"><c r="A1"><v>5</v></c><c r="B1"><f t="shared" ref="B1:B2" si="0">A1*2</f></c></row>`+
		`<row r="2"><c r="A2"><v>6</v></c><c r="B2"><f t="shared" si="0"/></c><c r="C2"><v>1</v></c></row>`, 1, "")
	if want := []string{"6", "12", "1"}; !slices.Equal(row, want) {
		t.Errorf("a follower's row reads %q, want %q", row, want)
	}
	for _, tc := range []struct{ v, want string }{{` t="str"><f>IF(A3="","",A3*2)</f><v></v>`, ""}, {`><f>A1*2</f>`, "10"}} {
		row = openRow(t, `<row r="1"><c r="A1"><v>5</v></c><c r="B1"`+tc.v+`</c><c r="C1"/><c r="D1"><v>1</v></c></row>`, 0, "B1:C1")
		if want := []string{"5", tc.want, tc.want, "1"}; !slices.Equal(row, want) {
			t.Errorf("a merged range's row reads %q, want %q", row, want)
		}
	}
}

// TestOpen_RowNumberWithZeros: XML allows zeros in front of a number, and
// cells without a reference are found by their row's.
func TestOpen_RowNumberWithZeros(t *testing.T) {
	row := openRow(t, `<row r="1"><c r="A1"><v>5</v></c></row><row r="03"><c><v>6</v></c><c><f>A1*2</f></c><c><v>1</v></c></row>`, 2, "")
	if want := []string{"6", "10", "1"}; !slices.Equal(row, want) {
		t.Errorf("the row reads %q, want %q", row, want)
	}
}

// TestSheetToCSV_UnreadableSource: which formulas have no result can't be
// told then, and leaving them empty would hide it.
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
	if csv, err := wb.sheetToCSV(0); err == nil {
		t.Errorf("the sheet reads %q without an error", csv)
	}
}
