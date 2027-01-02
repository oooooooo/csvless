package xlsxindex

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// sharedBook is a workbook whose Sheet1 has rows as its rows, beside a
// Sheet2 holding 10, 20, 30, 40 in A1:A4.
func sharedBook(t *testing.T, rows, after string) *Workbook {
	t.Helper()
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", "PLACEHOLDER")
		if _, err := xf.NewSheet("Sheet2"); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 4; i++ {
			if err := xf.SetCellValue("Sheet2", fmt.Sprintf("A%d", i), i*10); err != nil {
				t.Fatal(err)
			}
		}
	}, [2]string{`<row r="1"><c r="A1" t="s"><v>0</v></c></row></sheetData>`, rows + `</sheetData>` + after})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

// cellsXML is each cell of a saved workbook's Sheet1, as XML.
func cellsXML(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	f, err := zr.Open("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	sheetData, _, _ := strings.Cut(string(b), "</sheetData>")
	cells := map[string]string{}
	for _, m := range regexp.MustCompile(`(?s)<c r="([A-Z]+\d+)".*?(?:</c>|/>)`).FindAllStringSubmatch(sheetData, -1) {
		cells[m[1]] = m[0]
	}
	return cells
}

func checkCells(t *testing.T, got map[string]string, want map[string]string) {
	t.Helper()
	for c, w := range want {
		if got[c] != w {
			t.Errorf("%s = %s\n want %s", c, got[c], w)
		}
	}
}

const (
	// B1:B4 shares Sheet2!A1*2+$A$1, each cell with the result a program
	// that can calculate stored.
	sharedColumn = `<row r="1"><c r="A1"><v>1</v></c><c r="B1"><f t="shared" ref="B1:B4" si="0">Sheet2!A1*2+$A$1</f><v>21</v></c></row>` +
		`<row r="2"><c r="B2"><f t="shared" si="0"/><v>41</v></c></row>` +
		`<row r="3"><c r="B3" t="str"><f t="shared" ca="1" si="0"/><v>text</v></c></row>` +
		`<row r="4"><c r="B4" t="e"><f t="shared" si="0"></f><v>#N/A</v></c></row>`

	b2Kept = `<c r="B2"><f>Sheet2!A2*2+$A$1</f></c>`
	b3Kept = `<c r="B3"><f ca="1">Sheet2!A3*2+$A$1</f></c>`
	b4Kept = `<c r="B4"><f>Sheet2!A4*2+$A$1</f></c>`
)

// TestSave_EditingASharedFormulasFirstCell covers the cells that share the
// formula of an edited one: they lost theirs, so the saved file held
// numbers in their place.
func TestSave_EditingASharedFormulasFirstCell(t *testing.T) {
	for _, value := range []string{"=1+1", "text", "5", ""} {
		t.Run(value, func(t *testing.T) {
			wb := sharedBook(t, sharedColumn, "")
			ov := edits.New()
			ov.Set(0, 1, value)
			saved := saveTo(t, wb, ov)
			got := cellsXML(t, saved)
			checkCells(t, got, map[string]string{"B2": b2Kept, "B3": b3Kept, "B4": b4Kept})
			if strings.Contains(got["B1"], "Sheet2") {
				t.Errorf("B1 = %s, want the edit", got["B1"])
			}
			xf, err := excelize.OpenFile(saved)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = xf.Close() })
			for c, want := range map[string]string{"B2": "41", "B3": "61", "B4": "81"} {
				if got, err := xf.CalcCellValue("Sheet1", c); err != nil || got != want {
					t.Errorf("saved %s calculates to %q, %v, want %s", c, got, err, want)
				}
			}
		})
	}
}

// TestSave_SharedFormulaEdits covers edits at several places of a shared
// formula, and outside it: every other cell keeps its formula.
func TestSave_SharedFormulaEdits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits map[[2]int]string // row, column: value
		want  map[string]string
	}{
		{"a follower", map[[2]int]string{{1, 1}: "=7"}, map[string]string{
			"B1": `<c r="B1"><f>Sheet2!A1*2+$A$1</f></c>`,
			"B2": `<c r="B2" t="str"><f>=7</f></c>`,
		}},
		{"another cell", map[[2]int]string{{0, 0}: "=7"}, map[string]string{"B2": b2Kept}},
		{"the first cell and a follower", map[[2]int]string{{0, 1}: "=8", {1, 1}: "=7"}, map[string]string{
			"B1": `<c r="B1" t="str"><f>=8</f></c>`, "B2": `<c r="B2" t="str"><f>=7</f></c>`, "B3": b3Kept, "B4": b4Kept,
		}},
		{"every cell", map[[2]int]string{{0, 1}: "=1", {1, 1}: "=2", {2, 1}: "=3", {3, 1}: "=4"}, map[string]string{
			"B1": `<c r="B1" t="str"><f>=1</f></c>`, "B4": `<c r="B4" t="str"><f>=4</f></c>`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wb := sharedBook(t, sharedColumn, "")
			ov := edits.New()
			for c, v := range tc.edits {
				ov.Set(c[0], c[1], v)
			}
			checkCells(t, cellsXML(t, saveTo(t, wb, ov)), tc.want)
		})
	}
}

// TestSave_SharedFormulaOverABlock covers a shared formula over rows and
// columns, with a cell in its range that has a formula of its own, one
// without any, and a second shared formula.
func TestSave_SharedFormulaOverABlock(t *testing.T) {
	wb := sharedBook(t, `<row r="1"><c r="C1"><f t="shared" ref="C1:D3" si="0">A1&amp;"&lt;"</f><v>x</v></c><c r="D1"><f t="shared" si="0"/></c></row>`+
		`<row r="2"><c r="C2"><f>1+1</f><v>2</v></c><c r="D2"><v>9</v></c><c r="E2"><f t="shared" ref="E2:E3" si="1">A2</f></c></row>`+
		`<row r="3"><c r="C3"><f t="shared" si="0"/></c><c r="E3"><f t="shared" si="1"/></c></row>`, "")
	ov := edits.New()
	ov.Set(0, 2, "x")
	checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{
		"D1": `<c r="D1"><f>B1&amp;&#34;&lt;&#34;</f></c>`,
		"C2": `<c r="C2"><f>1+1</f></c>`,
		"D2": `<c r="D2"><v>9</v></c>`,
		"C3": `<c r="C3"><f>A3&amp;&#34;&lt;&#34;</f></c>`,
		"E2": `<c r="E2"><f>A2</f></c>`,
		"E3": `<c r="E3"><f>A3</f></c>`,
	})
}

// TestSave_EditThroughAMergedRangeReachesASharedFormula covers an edit to
// a merged range's second cell, which excelize writes to its first.
func TestSave_EditThroughAMergedRangeReachesASharedFormula(t *testing.T) {
	wb := sharedBook(t, sharedColumn, `<mergeCells count="1"><mergeCell ref="B1:C1"/></mergeCells>`)
	ov := edits.New()
	ov.Set(0, 2, "x")
	checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{"B2": b2Kept})
}

// TestSave_CellsWithoutReferences covers a sheet that leaves out r, which
// then means the next row or cell.
func TestSave_CellsWithoutReferences(t *testing.T) {
	wb := sharedBook(t, `<row><c><v>1</v></c><c><f t="shared" ref="B1:B2" si="0">A1*2</f></c></row><row><c><v>3</v></c><c><f t="shared" si="0"/></c></row>`, "")
	ov := edits.New()
	ov.Set(0, 1, "x")
	const want = `<sheetData><row><c><v>1</v></c><c t="s"><v>1</v></c></row><row><c><v>3</v></c><c><f>A2*2</f></c></row></sheetData>`
	if got := sheetDataXML.FindString(partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet1.xml")); got != want {
		t.Errorf("saved as %s\nwant %s", got, want)
	}
}

// TestSave_RefusesWhatItCannotUnshare covers formulas that would be lost
// or wrong in the saved file: the save says so instead.
func TestSave_RefusesWhatItCannotUnshare(t *testing.T) {
	for name, rows := range map[string]string{
		"a formula that does not end": `<row r="1"><c r="B1"><f t="shared" ref="B1:B2" si="0">A1&amp;"x</f></c></row><row r="2"><c r="B2"><f t="shared" si="0"/></c></row>`,
		"two first cells": `<row r="1"><c r="B1"><f t="shared" ref="B1:B2" si="0">A1</f></c><c r="C1"><f t="shared" ref="C1:C2" si="0">A1+1</f></c></row>` +
			`<row r="2"><c r="B2"><f t="shared" si="0"/></c></row>`,
	} {
		t.Run(name, func(t *testing.T) {
			wb := sharedBook(t, rows, "")
			ov := edits.New()
			ov.Set(0, 1, "x")
			err := wb.Save(io.Discard, map[int]*edits.Overlay{0: ov}, 0)
			if err == nil || !strings.Contains(err.Error(), "can't keep the formula of") {
				t.Errorf("Save = %v, want a refusal", err)
			}
			other := edits.New()
			other.Set(3, 0, "x")
			if err := wb.Save(io.Discard, map[int]*edits.Overlay{0: other}, 0); err != nil {
				t.Errorf("Save of an edit elsewhere = %v", err)
			}
		})
	}
}

// TestFormulaAt_SharedFormula covers what V shows and v offers to edit for
// a shared formula's cells: excelize left references to other sheets
// unmoved, and dropped quotes.
func TestFormulaAt_SharedFormula(t *testing.T) {
	wb := sharedBook(t, `<row r="1"><c r="B1"><f t="shared" ref="B1:B2" si="0">Sheet2!A1&amp;"a ""b"""</f><v>x</v></c><c r="C1"><f>A1*2</f><v>1</v></c></row>`+
		`<row r="2"><c r="B2"><f t="shared" si="0"/><v>x</v></c></row>`, "")
	for c, want := range map[[2]int]string{
		{0, 1}: `=Sheet2!A1&"a ""b"""`,
		{1, 1}: `=Sheet2!A2&"a ""b"""`,
		{0, 2}: "=A1*2",
	} {
		if got, ok := wb.FormulaAt(0, c[0], c[1], 0); !ok || got != want {
			t.Errorf("FormulaAt(row %d, column %d) = %q, %v, want %q", c[0], c[1], got, ok, want)
		}
	}
	if got, ok := wb.FormulaAt(0, 0, 0, 0); ok {
		t.Errorf("FormulaAt(an empty cell) = %q, want none", got)
	}
}

// TestPreviewer_FormulaReadingASharedFormulasCells checks that the preview
// of an edit which reads the kept formulas matches the saved file, through
// further edits and their removal.
func TestPreviewer_FormulaReadingASharedFormulasCells(t *testing.T) {
	column := strings.NewReplacer(`<v>text</v>`, `<v>61</v>`, ` t="str"`, ``, ` t="e"`, ``, `<v>#N/A</v>`, `<v>81</v>`).Replace(sharedColumn)
	wb := sharedBook(t, column, "")
	p := newTestPreviewer(t, wb)
	b1, b2, d1 := PreviewCell{0, 0, 1}, PreviewCell{0, 1, 1}, PreviewCell{0, 0, 3}
	for i, snap := range []map[PreviewCell]string{
		{d1: "=SUM(B1:B4)"},
		{d1: "=SUM(B1:B4)", b1: "=100"},
		{d1: "=SUM(B1:B4)", b1: "=100", b2: "7"},
		{d1: "=SUM(B1:B4)", b2: "7"},
	} {
		checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: snap}, uint64(i+1))
	}
	p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{d1: "=SUM(B2:B4)", b1: "x"}}, 9)
	if got := nextResult(t, p).Values[d1]; got.Value != "183" || got.Err != nil {
		t.Errorf("=SUM(B2:B4) = %+v, want 183", got)
	}
}

// TestReadSharedFormulas_MemoryGrowsWithTheSheet guards a mistake that
// used up all memory: copying the rest of the sheet for each cell.
func TestReadSharedFormulas_MemoryGrowsWithTheSheet(t *testing.T) {
	const rows = 2000
	var b strings.Builder
	b.WriteString(`<worksheet><sheetData><row r="1"><c r="B1"><f t="shared" ref="B1:B2000" si="0">A1</f></c></row>`)
	for i := 2; i <= rows; i++ {
		fmt.Fprintf(&b, `<row r="%d"><c r="B%d"><f t="shared" si="0"/></c></row>`, i, i)
	}
	b.WriteString(`</sheetData></worksheet>`)
	data := []byte(b.String())
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	sf, err := readSharedFormulas(data)
	runtime.ReadMemStats(&after)
	if err != nil || len(sf.members) != rows {
		t.Fatalf("read %d cells, %v, want %d", len(sf.members), err, rows)
	}
	if got, limit := after.TotalAlloc-before.TotalAlloc, uint64(100*len(data)); got > limit {
		t.Errorf("allocated %d bytes for a sheet of %d, want at most %d", got, len(data), limit)
	}
}

// TestSave_TextOverAFormulaKeepsTheCalcChainsSheets covers the workbook's
// list of formula cells when one of them stops being one. An entry without
// a sheet (i) takes the one before it, so dropping B1's left B2's without
// any; and Sheet2's B1, which leaves its sheet out, went with it.
func TestSave_TextOverAFormulaKeepsTheCalcChainsSheets(t *testing.T) {
	const part = "xl/calcChain.xml"
	path := buildWorkbook(t, func(xf *excelize.File) {
		if _, err := xf.NewSheet("Sheet2"); err != nil {
			t.Fatal(err)
		}
		for _, sheet := range []string{"Sheet1", "Sheet2"} {
			for _, c := range []string{"B1", "B2"} {
				if err := xf.SetCellFormula(sheet, c, "1+1"); err != nil {
					t.Fatal(err)
				}
			}
		}
		xf.Pkg.Store(part, []byte(`<calcChain xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+
			`<c r="B1" i="1"/><c r="B2" l="1"/><c r="B2" i="2"/><c r="B1"/></calcChain>`))
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 1, "text")
	xf, err := excelize.OpenFile(saveTo(t, wb, ov))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = xf.Close() })
	got, _ := xf.Pkg.Load(part)
	const want = `<c r="B2" i="1" l="true"></c><c r="B2" i="2"></c><c r="B1" i="2"></c></calcChain>`
	if b, _ := got.([]byte); !strings.HasSuffix(string(b), `main">`+want) {
		t.Errorf("saved calc chain = %q, want it to hold %q", b, want)
	}
}

// TestSave_SharedFormulaSpellings covers ways to write a shared formula
// that excelize reads and a plain look at the XML can miss. Each lost B2's
// formula.
func TestSave_SharedFormulaSpellings(t *testing.T) {
	const b2 = `<row r="2"><c r="B2"><f t="shared" si="0"/></c></row>`
	const b1 = `<row r="1"><c r="B1"><f t="shared" ref="B1:B2" si="0">A1+1</f></c></row>`
	for name, tc := range map[string][2]string{
		"an index with zeros in front": {b1 + strings.Replace(b2, `si="0"`, `si="00"`, 1), ""},
		"a type with a character reference": {
			strings.Replace(b1, "shared", "sh&#97;red", 1) + strings.Replace(b2, "shared", "sh&#97;red", 1), "",
		},
		"another program's cells": {b1 + b2, `<extLst><ext xmlns:v="urn:vendor"><v:c r="B1"><v:f t="shared" si="1"/></v:c>` +
			`<c r="B2"><f t="shared" si="2"/></c></ext></extLst>`},
	} {
		t.Run(name, func(t *testing.T) {
			wb := sharedBook(t, tc[0], tc[1])
			ov := edits.New()
			ov.Set(0, 1, "x")
			checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{"B2": `<c r="B2"><f>A2+1</f></c>`})
		})
	}
}

// TestSave_WorkbooksOfOtherShapes covers workbooks excelize opens that are
// not laid out the usual way: the Strict format's namespaces, and a
// workbook part under another name.
func TestSave_WorkbooksOfOtherShapes(t *testing.T) {
	for name, repl := range map[string][]string{
		"strict": {
			"http://schemas.openxmlformats.org/spreadsheetml/2006/main", "http://purl.oclc.org/ooxml/spreadsheetml/main",
			"http://schemas.openxmlformats.org/officeDocument/2006/relationships", "http://purl.oclc.org/ooxml/officeDocument/relationships",
		},
		"another relationship first": {
			`<Relationship Id="rId1" Target="xl/workbook.xml"`,
			`<Relationship Id="x" Type="urn:x/officeDocument" Target="docProps/core.xml"/><Relationship Id="rId1" Target="xl/workbook.xml"`,
		},

		"encoding utf8":    {`encoding="UTF-8"`, `encoding="utf8"`},
		"encoding latin 1": {`encoding="UTF-8"`, `encoding="ISO-8859-1"`, "&lt;", "\xe9"},
		"workbook2.xml":    {"xl/workbook.xml", "xl/workbook2.xml", "xl/_rels/workbook.xml.rels", "xl/_rels/workbook2.xml.rels"},
	} {
		t.Run(name, func(t *testing.T) {
			// D1's text is a longer é in UTF-8 than in the encoding of
			// one case, so every place after it moves.
			src := sharedBook(t, strings.Replace(sharedColumn, `</row>`,
				`<c r="D1" t="inlineStr"><is><t>&lt;&lt;</t></is></c></row>`, 1), "")
			path := filepath.Join(t.TempDir(), "other.xlsx")
			rewriteArchive(t, src.xf.Path, path, strings.NewReplacer(repl...).Replace)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(0, 1, "x")
			checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{"B2": b2Kept})
			if got, _ := wb.FormulaAt(0, 1, 1, 0); got != "=Sheet2!A2*2+$A$1" {
				t.Errorf("FormulaAt(B2) = %q", got)
			}
			checkAgainstSave(t, wb, newTestPreviewer(t, wb), PreviewSnapshot{Edits: map[PreviewCell]string{{0, 0, 4}: "=SUM(B1:B2)"}}, 1)
		})
	}
}

// rewriteArchive copies the zip file src to dst with change applied to the
// names and contents of its entries.
func rewriteArchive(t *testing.T, src, dst string, change func(string) string) {
	t.Helper()
	zr, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, e := range zr.File {
		f, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		w, err := zw.Create(change(e.Name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, change(string(b))); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestSave_SharedFormulaKeepsItsNamespaces covers a prefix declared on the
// formula itself: without it, the saved XML is not valid.
func TestSave_SharedFormulaKeepsItsNamespaces(t *testing.T) {
	const ns = ` xmlns:x="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	wb := sharedBook(t, `<row r="1"><c r="B1"><x:f`+ns+` t="shared" ref="B1:B2" si="0">A1+1</x:f></c></row>`+
		`<row r="2"><c r="B2"><x:f`+ns+` t="shared" si="0"/></c></row>`, "")
	ov := edits.New()
	ov.Set(0, 0, "x")
	path := t.TempDir() + "/saved.xlsx"
	saveSheets(t, wb, path, map[int]*edits.Overlay{1: ov})
	checkCells(t, cellsXML(t, path), map[string]string{
		"B1": `<c r="B1"><x:f` + ns + `>A1+1</x:f></c>`,
		"B2": `<c r="B2"><x:f` + ns + `>A2+1</x:f></c>`,
	})
}
