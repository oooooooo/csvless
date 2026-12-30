package xlsxindex

import (
	"fmt"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/testenv"
)

// recalcCase edits a workbook holding cells and checks what every cell a
// result names shows. A cell is "ref: content", with the result the file
// stores after "->" for a formula; one without a result has none stored.
type recalcCase struct {
	name  string
	cells []string
	xml   [][2]string // patches to the sheet, see buildWorkbook
	setup func(t *testing.T, xf *excelize.File)
	edits map[string]string
	want  map[string]string
}

// kept is a result as a file would never hold it, so that a formula
// calculated again can be told from one that kept its result.
const kept = "777"

func openCase(t *testing.T, tc recalcCase) *Workbook {
	t.Helper()
	type cell struct{ ref, formula, value string }
	var cells []cell
	patches := slices.Clone(tc.xml)
	for _, line := range tc.cells {
		ref, content, _ := strings.Cut(line, ": ")
		f, isFormula := strings.CutPrefix(content, "=")
		if !isFormula {
			cells = append(cells, cell{ref: ref, value: content})
			continue
		}
		f, result, hasResult := strings.Cut(f, " -> ")
		cells = append(cells, cell{ref: ref, formula: f})
		if !hasResult {
			continue
		}
		typ := ""
		if strings.HasPrefix(result, "#") {
			typ = ` t="e"`
		} else if _, err := strconv.ParseFloat(result, 64); err != nil {
			typ = ` t="str"`
		}
		rest := `><f>` + escapeXML(f) + `</f>`
		patches = append(patches, [2]string{`<c r="` + ref + `" t="str"` + rest, `<c r="` + ref + `"` + typ + rest + `<v>` + result + `</v>`})
	}
	path := buildWorkbook(t, func(xf *excelize.File) {
		for _, c := range cells {
			if c.formula != "" {
				formula(t, xf, c.ref, c.formula)
			} else if n, err := strconv.ParseFloat(c.value, 64); err == nil {
				set(t, xf, c.ref, n)
			} else {
				set(t, xf, c.ref, c.value)
			}
		}
		if tc.setup != nil {
			tc.setup(t, xf)
		}
	}, patches...)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

func previewCell(t *testing.T, ref string) PreviewCell {
	t.Helper()
	col, row, err := excelize.CellNameToCoordinates(ref)
	if err != nil {
		t.Fatal(err)
	}
	return PreviewCell{0, row - 1, col - 1}
}

func requestCase(t *testing.T, p *Previewer, edits map[string]string, gen uint64) PreviewResult {
	t.Helper()
	snap := PreviewSnapshot{Edits: map[PreviewCell]string{}}
	for ref, v := range edits {
		snap.Edits[previewCell(t, ref)] = v
	}
	p.Request(snap, gen)
	r := nextResult(t, p)
	if r.Generation != gen || r.Err != nil {
		t.Fatalf("result = generation %d, err %v", r.Generation, r.Err)
	}
	return r
}

// TestPreviewer_CalculatesWhatEditsReach covers formulas that read an
// edited cell keeping their result from before the edit on screen: 777
// stands for one here, so seeing it again means the formula kept it. want
// lists every cell whose content changes, and nothing else may.
func TestPreviewer_CalculatesWhatEditsReach(t *testing.T) {
	arrayType := excelize.STCellFormulaTypeArray
	array := func(ref, f string) func(*testing.T, *excelize.File) {
		return func(t *testing.T, xf *excelize.File) {
			first, _, _ := strings.Cut(ref, ":")
			formula(t, xf, first, f, excelize.FormulaOpts{Type: &arrayType, Ref: &ref})
		}
	}
	merge := func(from, to string) func(*testing.T, *excelize.File) {
		return func(t *testing.T, xf *excelize.File) {
			if err := xf.MergeCell("Sheet1", from, to); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []recalcCase{
		{
			name:  "directly, through another, and not at all",
			cells: []string{"A1: 7", "A2: 8", "B1: =A1*10 -> 777", "C1: =B1+1 -> 777", "B2: =A2*10 -> 777"},
			edits: map[string]string{"A1": "100"},
			want:  map[string]string{"B1": "1000", "C1": "1001"},
		},
		{
			name:  "one that keeps its result is read as the file has it",
			cells: []string{"A1: 7", "A2: 8", "B2: =A2*10 -> 777", "C1: =B2+A1 -> 0", "D1: =NOSUCH(A2) -> 5", "D2: =D1+A1 -> 0"},
			edits: map[string]string{"A1": "1"},
			want:  map[string]string{"C1": "778", "D2": "6"},
		},
		{
			name:  "a text kept is read as one",
			cells: []string{"A1: 7", "B1: =\"x\" -> text", "B2: =B1&A1 -> 0"},
			edits: map[string]string{"A1": "1"},
			want:  map[string]string{"B2": "text1"},
		},
		{
			name:  "an edited formula replaces the one read before",
			cells: []string{"A1: 1", "A2: 2", "B1: =A1 -> 777", "C1: =B1*2 -> 777"},
			edits: map[string]string{"B1": "=A2+5"},
			want:  map[string]string{"B1": "7", "C1": "14"},
		},
		{
			name:  "a formula overwritten with a value",
			cells: []string{"A1: 1", "B1: =A1 -> 777", "C1: =B1*2 -> 777"},
			edits: map[string]string{"B1": "3", "A1": "9"},
			want:  map[string]string{"C1": "6"},
		},
		{
			name:  "an error is a result",
			cells: []string{"A1: 1", "B1: =10/A1 -> 10", "C1: =B1+1 -> 11"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "#DIV/0!", "C1": "#DIV/0!"},
		},
		{
			name:  "a value taken from an error is not trusted",
			cells: []string{"A1: 1", "B1: =10/A1 -> 10", "C1: =SUM(B1:B1) -> 10", "D1: =C1+1 -> 11", "E1: =NA() -> #N/A", "F1: =SUM(E1:E1,A1) -> #N/A"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "#DIV/0!", "C1": "=SUM(B1:B1)", "D1": "=C1+1", "F1": "=SUM(E1:E1,A1)"},
		},
		{
			name: "an empty cell is an empty text",
			cells: []string{
				"A1: 1", "B1: =IF(A2=\"\",\"none\",A2*A1) -> none", "C1: =IF( A1 <> \"\" ,A1,0) -> 1", "D1: =A1&A2=\"\" -> FALSE",
				"E1: =IF(A1>5,A2) -> FALSE", "F1: =A1*(Sheet1!A2=\"\") -> 1",
			},
			edits: map[string]string{"A1": "7"},
			want: map[string]string{
				"B1": "none", "C1": "7", "D1": `=A1&A2=""`, "E1": "=IF(A1>5,A2)", "F1": "7",
			},
		},
		{
			name: "texts among numbers",
			cells: []string{
				"A1: qty", "A2: 1", "A3: 5", "B1: =COUNTIFS(A1:A3,\">3\") -> 1", "C1: =COUNTIFS(A2:A3,\">3\") -> 1",
				"D1: =COUNTIF(A1:A3,\"qty\") -> 1", "E1: =SUM(A1:A3) -> 6", "F1: =SUMSQ(A1:A3) -> 26", "G1: =A2<\"b\" -> TRUE",
				"H2: a", "H3: b", "H1: =SUMIFS(A2:A3,H2:H3,\"a\",A2:A3,\">3\") -> 0", "I1: =SUMIF(A2:A3,\">\"&A2,A2:A3) -> 5",
			},
			edits: map[string]string{"A2": "7"},
			want: map[string]string{
				"B1": `=COUNTIFS(A1:A3,">3")`, "C1": "2", "D1": "1", "E1": "12", "F1": "=SUMSQ(A1:A3)", "G1": `=A2<"b"`,
				"H1": "7", "I1": "0",
			},
		},
		{
			name: "a number kept as a text",
			cells: []string{
				"A1: 1", "B1: =SUM(A1:A2) -> 1", "C1: =A1*A2 -> 5", "D1: =A2&A1 -> 51", "E1: =VLOOKUP(A2,A2:A3,1,FALSE)&A1 -> 51",
				"F1: =VLOOKUP(A2,A1:A3,1,FALSE)&A1 -> 51",
			},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "A2", "5") },
			edits: map[string]string{"A1": "7"},
			want:  map[string]string{"B1": "=SUM(A1:A2)", "C1": "35", "D1": "57", "E1": "57", "F1": "=VLOOKUP(A2,A1:A3,1,FALSE)&A1"},
		},
		{
			name: "TRUE and FALSE among numbers",
			cells: []string{
				"A1: 1", "B1: =SUM(A1:A2) -> 1", "C1: =AND(A1>0,A2) -> TRUE", "D1: =A1>5 -> FALSE", "E1: =COUNT(D1) -> 0",
				"F1: =IF(D1,1,2) -> 2", "G1: =IF(AND(D1,A1>0),1,2) -> 2", "H1: =A2&A1 -> TRUE1",
			},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "A2", true) },
			edits: map[string]string{"A1": "7"},
			want: map[string]string{
				"B1": "=SUM(A1:A2)", "C1": "TRUE", "D1": "TRUE", "E1": "=COUNT(D1)", "F1": "=IF(D1,1,2)", "G1": "1", "H1": "TRUE7",
			},
		},
		{
			name: "an error inside a function",
			cells: []string{
				"A1: 1", "B1: =ROUND(10/A1,2) -> 10", "C1: =IF(A1=0,0,ROUND(10/A1,2)) -> 10", "D1: =IFERROR(ROUND(10/A1,2),5) -> 10",
				"E1: =IF(A1<5,VLOOKUP(9,A1:A2,1,FALSE),1) -> #N/A", "F1: =IFERROR(10/A1,5) -> 10", "G1: =10/A1 -> 10",
				"H1: =ROUND(A1/2,0)+LEN(TEXT(A1,\"0\")) -> 2",
			},
			edits: map[string]string{"A1": "0"},
			want: map[string]string{
				"B1": "=ROUND(10/A1,2)", "C1": "0", "D1": "=IFERROR(ROUND(10/A1,2),5)", "E1": "=IF(A1<5,VLOOKUP(9,A1:A2,1,FALSE),1)",
				"F1": "5", "G1": "#DIV/0!", "H1": "1",
			},
		},
		{
			name: "a formula that gives a number as a text",
			cells: []string{
				"A1: 1", "B1: =IF(A1>0,\"7\",\"8\") -> 7", "C1: =SUM(B1:B1) -> 0", "D1: =LEFT(A1,1) -> 1", "E1: =SUM(D1,1) -> 1", "F1: =D1+1 -> 2",
			},
			edits: map[string]string{"A1": "2"},
			want:  map[string]string{"B1": "7", "C1": "=SUM(B1:B1)", "D1": "2", "E1": "=SUM(D1,1)", "F1": "3"},
		},
		{
			name: "comparing what it calculates",
			cells: []string{
				"A1: 1", "B1: =A1+0.2=0.3 -> FALSE", "C1: =A1+1=A2 -> FALSE", "D1: =A1=A3 -> FALSE", "E1: =ROW(E1)+A1 -> 2", "F1: =A1+1=A4 -> FALSE", "A2: 3", "A4: 2.5",
			},
			edits: map[string]string{"A1": "2"},
			want:  map[string]string{"B1": "=A1+0.2=0.3", "C1": "TRUE", "D1": "=A1=A3", "E1": "3", "F1": "=A1+1=A4"},
		},
		{
			name: "looking for a cell's value",
			cells: []string{
				"A1: 1", "B1: =VLOOKUP(A1,A1:A3,1,FALSE) -> 1", "C1: =VLOOKUP(A3,A1:A3,1,FALSE) -> #N/A",
				"D1: =IF(A3=\"\",\"\",VLOOKUP(A3,A1:A3,1,FALSE)) -> x", "E1: =IF(A1>0,A3,\"\") -> 0", "F1: =VLOOKUP(5,A1:A3,1,FALSE) -> #N/A",
			},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "A2", "5") },
			edits: map[string]string{"A1": "7"},
			want: map[string]string{
				"B1": "=VLOOKUP(A1,A1:A3,1,FALSE)", "C1": "=VLOOKUP(A3,A1:A3,1,FALSE)", "D1": "",
				"E1": `=IF(A1>0,A3,"")`, "F1": "=VLOOKUP(5,A1:A3,1,FALSE)",
			},
		},
		{
			name:  "looking for 0 beside an empty cell",
			cells: []string{"A1: 1", "A3: 0", "B3: 9", "C1: =VLOOKUP(A1,A2:B3,2,FALSE) -> #N/A", "D1: =VLOOKUP(A1,A3:B3,2,FALSE) -> #N/A"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"C1": "=VLOOKUP(A1,A2:B3,2,FALSE)", "D1": "9"},
		},
		{
			name:  "an error an IFNA passes on",
			cells: []string{"A1: 1", "B1: =IFNA(1/A1,ROUND(1/A1,2)) -> 1", "C1: =IFNA(MATCH(A1,A2:A2,0),ROUND(1/A1,2)) -> 1", "A2: 5"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "#DIV/0!", "C1": "=IFNA(MATCH(A1,A2:A2,0),ROUND(1/A1,2))"},
		},
		{
			name:  "COLUMN() in a text",
			cells: []string{"A1: 1", "B1: =ROUND(1/(SEARCH(\")\",\"COLUMN()\")-8),2)+A1 -> #DIV/0!"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "=ROUND(1/(SEARCH(\")\",\"COLUMN()\")-8),2)+A1"},
		},
		{
			name:  "looking for TRUE or FALSE, which excelize takes for 1 and 0",
			cells: []string{"A1: 1", "A2: 0", "B2: 9", "C1: =A1>0 -> TRUE", "D1: =VLOOKUP(C1,A2:B2,2,FALSE) -> #N/A", "E1: =MATCH(C1,A2:A2,0) -> #N/A"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"C1": "FALSE", "D1": "=VLOOKUP(C1,A2:B2,2,FALSE)", "E1": "=MATCH(C1,A2:A2,0)"},
		},
		{
			name:  "looking along a row",
			cells: []string{"A1: 1", "A2: 10", "B2: 20", "C1: 1", "D1: =HLOOKUP(C1,A1:B2,2,FALSE) -> 10", "E1: =HLOOKUP(C1,A2:B2,1,FALSE) -> #N/A"},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "B1", "5") },
			edits: map[string]string{"C1": "10"},
			want:  map[string]string{"D1": "=HLOOKUP(C1,A1:B2,2,FALSE)", "E1": "10"},
		},
		{
			name:  "looking for what an edited formula gives",
			cells: []string{"A1: x", "D1: =VLOOKUP(A1,B1:B1,1,FALSE) -> #N/A", "E1: =VLOOKUP(A1,B2:B2,1,FALSE) -> #N/A", "B2: 5"},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "B1", "5") },
			edits: map[string]string{"A1": "=5"},
			want:  map[string]string{"A1": "5", "D1": "=VLOOKUP(A1,B1:B1,1,FALSE)", "E1": "5"},
		},
		{
			name:  "its own column inside a function",
			cells: []string{"A1: 1", "B1: =ROUND(1/(COLUMN()-2),0)+A1 -> #DIV/0!", "C1: =ROUND(1/(COLUMN()-2),0)+A1 -> 2"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "=ROUND(1/(COLUMN()-2),0)+A1", "C1": "1"},
		},
		{
			name:  "a number made from a text",
			cells: []string{"B1: =LEN(A1) -> 1", "C1: =SUM(B1:B1) -> 1", "D1: =VALUE(A1) -> 5", "E1: =SUM(D1:D1) -> 5"},
			setup: func(t *testing.T, xf *excelize.File) { set(t, xf, "A1", "5") },
			edits: map[string]string{"A1": "6"},
			want:  map[string]string{"B1": "1", "C1": "1", "D1": "6", "E1": "6"},
		},
		{
			name:  "digits of a rounded number",
			cells: []string{"A1: 1", "B1: =ROUND(A1/3,2) -> 0.33", "C1: =B1&\"\" -> 0.33", "D1: =LEN(B1) -> 4", "E1: =TEXT(B1,\"0.0\") -> 0.3"},
			edits: map[string]string{"A1": "15"},
			want:  map[string]string{"B1": "5", "C1": "=B1&\"\"", "D1": "=LEN(B1)", "E1": "5.0"},
		},
		{
			name:  "one typed as a code",
			cells: []string{"A1: 1", "A2: 5", "B1: =SUM(A1:A2) -> 6", "C1: =LEN(A1) -> 1"},
			edits: map[string]string{"A1": "007"},
			want:  map[string]string{"B1": "=SUM(A1:A2)", "C1": "3"},
		},
		{
			name: "numbers compared for being equal",
			cells: []string{
				"A1: 1", "A2: 5", "B1: =ROUND(A1/3,2) -> 0.33", "C1: =IF(B1=A2,1,2) -> 2", "D1: =IF(ROUND(A1/3,2)=A2,1,2) -> 2",
				"E1: =IF(A1=\"x\",1,ROUND(A1/3,2)) -> 0.33", "F1: =IF(B1=0,0,A2/B1) -> 15", "G1: =IF(ROUND(A1,0)=A2,1,2) -> 2",
				"H1: =VLOOKUP(B1,A2:A2,1,FALSE) -> #N/A", "I1: =B1+1 -> 1.33", "J1: =IF(A1=A2,1,2) -> 2", "K1: =B1>4 -> FALSE",
			},
			edits: map[string]string{"A1": "15"},
			want: map[string]string{
				"B1": "5", "C1": "=IF(B1=A2,1,2)", "D1": "=IF(ROUND(A1/3,2)=A2,1,2)", "E1": "5", "F1": "1", "G1": "2",
				"H1": "=VLOOKUP(B1,A2:A2,1,FALSE)", "I1": "6", "J1": "2", "K1": "TRUE",
			},
		},
		{
			name:  "errors of two kinds",
			cells: []string{"A1: 1", "B1: =10/A1 -> 10", "C1: =NA() -> #N/A", "D1: =B1+C1 -> #N/A", "E1: =IF(A1<5,B1,\"no\") -> 10", "F1: =E1*2 -> 20"},
			edits: map[string]string{"A1": "0"},
			want:  map[string]string{"B1": "#DIV/0!", "D1": "=B1+C1", "E1": "#DIV/0!", "F1": "=E1*2"},
		},
		{
			name: "a function made for errors is given one",
			cells: []string{
				"A1: 1", "B1: =10/A1 -> 10", "C1: =IFERROR(B1,5)+1 -> 11", "D1: =ISERROR(B1) -> FALSE", "E1: =IFERROR(SUM(B1:B1),5) -> 10",
				"F1: =IFERROR(B1=0,5) -> 10", "G1: =IF(ISNA(B1),1,2) -> 9",
			},
			edits: map[string]string{"A1": "0"},
			want: map[string]string{
				"B1": "#DIV/0!", "C1": "6", "D1": "TRUE", "E1": "=IFERROR(SUM(B1:B1),5)", "F1": "=IFERROR(B1=0,5)", "G1": "2",
			},
		},
		{
			name:  "what excelize can't calculate, and what reads it",
			cells: []string{"A1: 1", "B1: =NOSUCH(A1) -> 1", "C1: =SUM(B1:B1) -> 1", "D1: =IFERROR(B1,99) -> 1", "E1: =A1+1 -> 2"},
			edits: map[string]string{"A1": "3"},
			want:  map[string]string{"B1": "=NOSUCH(A1)", "C1": "=SUM(B1:B1)", "D1": "=IFERROR(B1,99)", "E1": "4"},
		},
		{
			name:  "one without a stored result is calculated for what reads it, but not shown",
			cells: []string{"A1: 1", "A2: 4", "B1: =A2*2", "C1: =B1+A1 -> 0", "B2: =FILTER(A2:A2,A2:A2>0)", "C2: =SUM(B2:B2)+A1 -> 0"},
			edits: map[string]string{"A1": "3"},
			want:  map[string]string{"C1": "11", "C2": "=SUM(B2:B2)+A1"},
		},
		{
			name:  "circles",
			cells: []string{"A1: 1", "B1: =C1+A1 -> 1", "C1: =B1 -> 1", "D1: =C1+1 -> 2", "E1: =E1+A1 -> 1", "F1: =A1 -> 1"},
			edits: map[string]string{"A1": "3"},
			want:  map[string]string{"B1": "=C1+A1", "C1": "=B1", "D1": "=C1+1", "E1": "=E1+A1", "F1": "3"},
		},
		{
			name:  "a formula that may read any cell, alone",
			cells: []string{"A1: 1", "B1: =INDIRECT(\"A\"&1) -> 777"},
			edits: map[string]string{"C9": "3"},
			want:  map[string]string{"B1": "1"},
		},
		{
			name:  "a formula that may read any cell, among others",
			cells: []string{"A1: 1", "B1: =INDIRECT(\"C\"&1) -> 777", "C1: =A1 -> 777", "D1: =B1 -> 777"},
			edits: map[string]string{"A1": "3"},
			want:  map[string]string{"B1": `=INDIRECT("C"&1)`, "C1": "3", "D1": "=B1"},
		},
		{
			name:  "one that asks about a formula",
			cells: []string{"A1: 1", "B1: =2 -> 2", "C1: =A1+IF(ISFORMULA(B1),1,0) -> 2"},
			edits: map[string]string{"A1": "3"},
			want:  map[string]string{"C1": "=A1+IF(ISFORMULA(B1),1,0)"},
		},
		{
			name:  "merged cells",
			cells: []string{"A1: 7", "C1: =A1+1 -> 777", "C2: =B1+1 -> 1", "D1: =A1*2 -> 777", "E3: 1"},
			setup: func(t *testing.T, xf *excelize.File) {
				merge("A1", "B1")(t, xf)
				merge("D1", "E2")(t, xf)
			},
			edits: map[string]string{"B1": "9"}, // a save writes it to A1
			want:  map[string]string{"C1": "10", "D1": "18", "E1": "18", "D2": "18", "E2": "18"},
		},
		{
			name:  "an array formula's cells",
			cells: []string{"A1: 2", "A2: 3", "E1: =D2 -> 30"},
			setup: array("D1:D2", "A1:A2*10"),
			xml:   [][2]string{{`<row r="2">`, `<row r="2"><c r="D2"><v>30</v></c>`}},
			edits: map[string]string{"A1": "4"},
			want:  map[string]string{"D1": "=A1:A2*10", "D2": "=A1:A2*10", "E1": "=D2"},
		},
		{
			name:  "an array formula overwritten leaves its other cells empty",
			cells: []string{"A1: 2", "A2: 3", "E1: =D2+1 -> 31"},
			setup: array("D1:D2", "A1:A2*10"),
			xml:   [][2]string{{`<row r="2">`, `<row r="2"><c r="D2"><v>30</v></c>`}},
			edits: map[string]string{"D1": "4"},
			want:  map[string]string{"D2": "", "E1": "1"},
		},
		{
			name:  "a data table",
			cells: []string{"A1: 2", "B1: =A1*3 -> 6", "C2: =B1 -> 6", "B3: 5", "E1: =C3 -> 15"},
			xml:   [][2]string{{`</c></row></sheetData>`, `</c><c r="C3"><f t="dataTable" ref="C3:C3" dt2D="0" dtr="0" r1="A1"/><v>15</v></c></row></sheetData>`}},
			edits: map[string]string{"A1": "4"},
			want:  map[string]string{"B1": "12", "C2": "12", "C3": "=TABLE()", "E1": "=C3"},
		},
		{
			name:  "past the last cell of a row and of the sheet",
			cells: []string{"A1: 2", "F1: =Z50*2 -> 777"},
			edits: map[string]string{"Z50": "4"},
			want:  map[string]string{"F1": "8"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wb := openCase(t, tc)
			r := requestCase(t, newTestPreviewer(t, wb), tc.edits, 1)
			got := map[string]string{}
			for c, v := range r.Values {
				ref, err := CellRef(c.Col, c.Row, 0)
				if err != nil {
					t.Fatal(err)
				}
				got[ref] = v.Value
				if withheld := strings.HasPrefix(v.Value, "="); withheld != (v.Err != nil) {
					t.Errorf("%s = %+v", ref, v)
				}
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("after %v:\n got %v\nwant %v", tc.edits, got, tc.want)
			}
		})
	}
}

// TestPreviewer_CalculatesNowAfterEveryEdit covers formulas whose result
// changes on its own, which Excel calculates after every edit.
func TestPreviewer_CalculatesNowAfterEveryEdit(t *testing.T) {
	wb := openCase(t, recalcCase{cells: []string{"A1: 1", "B1: =TODAY() -> 777", "C1: =B1*0 -> 777"}})
	r := requestCase(t, newTestPreviewer(t, wb), map[string]string{"A9": "x"}, 1)
	if v := r.Values[previewCell(t, "B1")]; v.Err != nil || v.Value == kept || r.Values[previewCell(t, "C1")].Value != "0" {
		t.Errorf("results = %v", r.Values)
	}
}

// TestPreviewer_EachRequestStandsAlone covers edits made, changed and taken
// back in turn: a result must not depend on the requests before it.
func TestPreviewer_EachRequestStandsAlone(t *testing.T) {
	wb := openCase(t, recalcCase{cells: []string{"A1: 42", "B1: =A1+1 -> 43", "C1: =B1*2 -> 86"}})
	p := newTestPreviewer(t, wb)
	for i, step := range []struct{ edits, want map[string]string }{
		{map[string]string{"A1": "hello"}, map[string]string{"B1": "#VALUE!", "C1": "#VALUE!"}},
		{map[string]string{"A1": "=99"}, map[string]string{"A1": "99", "B1": "100", "C1": "200"}},
		{map[string]string{"B1": "=A1+2"}, map[string]string{"B1": "44", "C1": "88"}},
		{map[string]string{}, map[string]string{}},
		{map[string]string{"A1": "1"}, map[string]string{"B1": "2", "C1": "4"}},
	} {
		r := requestCase(t, p, step.edits, uint64(i+1))
		got := map[string]string{}
		for c, v := range r.Values {
			ref, _ := CellRef(c.Col, c.Row, 0)
			got[ref] = v.Value
		}
		if !maps.Equal(got, step.want) {
			t.Errorf("step %d, %v: got %v, want %v", i, step.edits, got, step.want)
		}
	}
}

// TestPreviewer_FollowsNamesTablesAndSheets covers what a formula reads by
// another way than a cell of its own sheet.
func TestPreviewer_FollowsNamesTablesAndSheets(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		if _, err := xf.NewSheet("other one"); err != nil {
			t.Fatal(err)
		}
		if err := xf.SetDefinedName(&excelize.DefinedName{Name: "Rate", RefersTo: "Sheet1!$A$1"}); err != nil {
			t.Fatal(err)
		}
		for ref, v := range map[string]any{"A1": 2, "H1": "k", "I1": "amount", "H2": "x", "I2": 5, "H3": "y", "I3": 6} {
			set(t, xf, ref, v)
		}
		if err := xf.AddTable("Sheet1", &excelize.Table{Range: "H1:I3", Name: "Sales"}); err != nil {
			t.Fatal(err)
		}
		formula(t, xf, "B1", "Rate*10")
		formula(t, xf, "B2", "SUM(Sales[amount])")
		formula(t, xf, "B3", "'other one'!A1+1")
		if err := xf.SetCellFormula("other one", "A1", "Sheet1!A1*100"); err != nil {
			t.Fatal(err)
		}
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	p := newTestPreviewer(t, wb)
	check := func(gen uint64, edits map[string]string, want map[PreviewCell]string) {
		t.Helper()
		got := map[PreviewCell]string{}
		for c, v := range requestCase(t, p, edits, gen).Values {
			got[c] = v.Value
		}
		if !maps.Equal(got, want) {
			t.Errorf("after %v: got %v, want %v", edits, got, want)
		}
	}
	check(1, map[string]string{"A1": "3"}, map[PreviewCell]string{{0, 0, 1}: "30", {0, 2, 1}: "301", {1, 0, 0}: "300"})
	// excelize can't read a table by name.
	check(2, map[string]string{"I2": "7"}, map[PreviewCell]string{{0, 1, 1}: "=SUM(Sales[amount])"})
}

// TestPreviewer_LongChainsDoNotOverflow covers formulas each reading the
// next: excelize goes into every one a formula reads, and running out of
// stack ends the program, unsaved edits and all. Each here also reads the
// edited cell, so none is further from it than another. It runs in a
// process of its own with a small stack, since the end can't be caught.
func TestPreviewer_LongChainsDoNotOverflow(t *testing.T) {
	const rows = 3000
	if os.Getenv("CSVLESS_CHAIN") == "" {
		cmd := testenv.Command("-test.run=^TestPreviewer_LongChainsDoNotOverflow$", "-test.timeout=60s")
		cmd.Env = append(os.Environ(), "CSVLESS_CHAIN=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%.2000s", err, out)
		}
		return
	}
	cells := []string{"A1: 1", fmt.Sprintf("B%d: =A1 -> 1", rows)}
	for r := 1; r < rows; r++ {
		cells = append(cells, fmt.Sprintf("B%d: =B%d+A1 -> 1", r, r+1))
	}
	wb := openCase(t, recalcCase{cells: cells})
	debug.SetMaxStack(1 << 20)
	r := requestCase(t, newTestPreviewer(t, wb), map[string]string{"A1": "2"}, 1)
	if got, want := r.Values[previewCell(t, "B1")].Value, strconv.Itoa(2*rows); got != want {
		t.Errorf("B1 = %q, want %s", got, want)
	}
}

// TestRangeIndex checks take against looking at every range.
func TestRangeIndex(t *testing.T) {
	var ranges []sheetRange
	for i := range 400 {
		c, r := i*7%13+1, i*31%97+1
		ranges = append(ranges, sheetRange{i % 3, cellRange{c, r, c + i%4, r + i*i%50}})
	}
	index := newRangeIndex(len(ranges), func(i int) []sheetRange { return ranges[i : i+1] })
	left := map[int]bool{}
	for i := range ranges {
		left[i] = true
	}
	for i := range 300 {
		q := sheetRange{i % 4, cellRange{i%17 + 1, i*13%150 + 1, i%17 + 1 + i%3, i*13%150 + 1}}
		var want, got []int
		for j := range ranges {
			if left[j] && ranges[j].sheet == q.sheet && ranges[j].overlaps(q.cellRange) {
				want = append(want, j)
				delete(left, j)
			}
		}
		index.take(q, func(j int) { got = append(got, j) })
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("query %d %v found %v, want %v", i, q, got, want)
		}
	}
}
