package xlsxindex

import (
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/testenv"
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

// TestOpen_CalculatesLikeExcelOrShowsTheFormula: a formula shows
// Excel's result or itself, never another value. A1 is 5 and A3 is empty.
func TestOpen_CalculatesLikeExcelOrShowsTheFormula(t *testing.T) {
	for _, tc := range []struct{ formula, want string }{
		{`IF(A3="","",A3*2)`, ``},             // excelize gives 0
		{`IF(A3="",A3,1)`, `=IF(A3="",A3,1)`}, // 0 in Excel, empty in excelize
		{`IF(OR(A1="",A3=""),A3,1)`, `=IF(OR(A1="",A3=""),A3,1)`},
		{`IF(OR(A3="")=FALSE,1,A3)`, `=IF(OR(A3="")=FALSE,1,A3)`},
		{`IF(A3="",(A3),1)`, `=IF(A3="",(A3),1)`},
		{`IF(A3="",CHOOSE(1,A3),1)`, `=IF(A3="",CHOOSE(1,A3),1)`},
		{`IF(A3="",INDEX(A1:A3,3),1)`, `=IF(A3="",INDEX(A1:A3,3),1)`},
		{`IF(A3="",+A3,1)`, `=IF(A3="",+A3,1)`},
		{`IF(A3="","",A3)`, ``},
		{`IF(A3="","",INDEX(A1:A3,3))`, ``},
		{`IF(A1="","",INDEX(A1:A3,3))`, `=IF(A1="","",INDEX(A1:A3,3))`}, // 0 in Excel
		{`IF(A1="","",VLOOKUP(1,C1:G1,5,FALSE))`, `=IF(A1="","",VLOOKUP(1,C1:G1,5,FALSE))`},
		{`IF(AND(A1<>"",A3<>""),A3,"")`, ``},
		{`ROUND(2.675,2)`, `2.68`},
		{`SUM(B1,A1)`, `=SUM(B1,A1)`}, // reads itself
		{`NOSUCHFUNCTION(1)`, `=NOSUCHFUNCTION(1)`},
		{`D1+1`, `=D1+1`}, // D1 can't be calculated
		{`1/0`, `#DIV/0!`},
		{`E1*2`, `198`}, // E1 keeps the result the file holds
	} {
		row := openRow(t, `<row r="1"><c r="A1"><v>5</v></c><c r="B1"><f>`+escapeXML(tc.formula)+`</f></c><c r="C1"><v>1</v></c>`+
			`<c r="D1"><f>NOSUCHFUNCTION(2)</f></c><c r="E1"><f>F1+1</f><v>99</v></c><c r="F1"><f>A1</f></c></row>`, 0, "")
		if want := []string{"5", tc.want, "1", "=NOSUCHFUNCTION(2)", "99", "5"}; !slices.Equal(row, want) {
			t.Errorf("%s: the row reads %q, want %q", tc.formula, row, want)
		}
	}
}

// TestOpen_LongChainsDoNotOverflow covers formulas without results that each
// read the next one down (#31). See TestPreviewer_LongChainsDoNotOverflow
// for the process of its own.
func TestOpen_LongChainsDoNotOverflow(t *testing.T) {
	const rows = 3000
	if os.Getenv("CSVLESS_CHAIN") == "" {
		cmd := testenv.Command("-test.run=^TestOpen_LongChainsDoNotOverflow$", "-test.timeout=60s")
		cmd.Env = append(os.Environ(), "CSVLESS_CHAIN=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%.2000s", err, out)
		}
		return
	}
	var cells strings.Builder
	for r := 1; r < rows; r++ {
		fmt.Fprintf(&cells, `<row r="%d"><c r="A%d"><f>A%d+1</f></c></row>`, r, r, r+1)
	}
	fmt.Fprintf(&cells, `<row r="%d"><c r="A%d"><v>1</v></c></row>`, rows, rows)
	debug.SetMaxStack(1 << 20)
	if row := openRow(t, cells.String(), 0, ""); !slices.Equal(row, []string{strconv.Itoa(rows)}) {
		t.Errorf("the first row reads %q, want %d", row, rows)
	}
}

// TestOpen_LooksForATestedBoolean: excelize takes TRUE for 1, also where the
// formula first tests it for being empty.
func TestOpen_LooksForATestedBoolean(t *testing.T) {
	const f = `IF(A1="","",VLOOKUP(A1,C1:D1,2,FALSE))`
	row := openRow(t, `<row r="1"><c r="A1" t="b"><v>1</v></c><c r="B1"><f>`+escapeXML(f)+`</f></c><c r="C1"><v>1</v></c><c r="D1"><v>99</v></c></row>`, 0, "")
	if want := []string{"TRUE", "=" + f, "1", "99"}; !slices.Equal(row, want) {
		t.Errorf("the row reads %q, want %q", row, want)
	}
}

// TestOpen_ArrayFormulaWithSomeResults: a cell an array formula fills keeps
// the empty text the file holds where another has no result.
func TestOpen_ArrayFormulaWithSomeResults(t *testing.T) {
	row := openRow(t, `<row r="1"><c r="B1"><f t="array" ref="B1:B2">IF(A1:A2="","",1)</f></c><c r="C1"><v>1</v></c></row>`+
		`<row r="2"><c r="B2" t="str"><v></v></c><c r="C2"><v>1</v></c></row>`, 1, "")
	if want := []string{"", "", "1"}; !slices.Equal(row, want) {
		t.Errorf("the row reads %q, want %q", row, want)
	}
}

// TestOpen_AnotherSheetCannotBeRead: the sheets that can be read open.
// excelize calculates nothing then, so formulas show themselves.
func TestOpen_AnotherSheetCannotBeRead(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		if _, err := xf.NewSheet("other"); err != nil {
			t.Fatal(err)
		}
		if err := xf.MoveSheet("other", "Sheet1"); err != nil {
			t.Fatal(err)
		}
		if err := xf.SetCellValue("other", "A1", 5); err != nil {
			t.Fatal(err)
		}
		for ref, f := range map[string]string{"B1": "A1*2", "C1": "Sheet1!A1+1"} {
			if err := xf.SetCellFormula("other", ref, f); err != nil {
				t.Fatal(err)
			}
		}
	}, [2]string{`encoding="UTF-8"`, `encoding="unknown"`})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatal(err)
	}
	row, err := file.Row(0)
	if want := []string{"5", "=A1*2", "=Sheet1!A1+1"}; err != nil || !slices.Equal(row, want) {
		t.Errorf("the row reads %q, %v, want %q", row, err, want)
	}
}
