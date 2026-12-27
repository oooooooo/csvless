package xlsxindex

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"

	"github.com/oooooooo/csvless/internal/edits"
)

// partOf is one part of a saved workbook, as text.
func partOf(t *testing.T, path, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	f, err := zr.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shown is what csvless shows of path's first sheet, by row.
func shown(t *testing.T, path string) [][]string {
	t.Helper()
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	f, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for i := range f.RowCount() {
		row, err := f.Row(i)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

// TestSave_DropsResultsFromBeforeTheEdit covers issue 28: a formula that
// reads an edited cell, itself or through others, kept the result it had.
func TestSave_DropsResultsFromBeforeTheEdit(t *testing.T) {
	wb := sharedBook(t, `<row r="1"><c r="A1"><v>7</v></c><c r="B1" s="0"><f>A1*10</f><v>70</v></c><c r="C1"><f>B1+1</f><v>71</v></c>`+
		`<c r="D1" t="str"><f>A1&amp;"x"</f><v>7x</v></c><c r="E1" t="b"><f ca="1">A1=7</f><v>1</v></c>`+
		`<c r="F1" t="e"><f>1/0</f><v>#DIV/0!</v></c><c r="G1"><v>5</v></c></row>`, "")
	ov := edits.New()
	ov.Set(0, 0, "=9")
	saved := saveTo(t, wb, ov)
	checkCells(t, cellsXML(t, saved), map[string]string{
		"B1": `<c r="B1"><f>A1*10</f></c>`,
		"C1": `<c r="C1"><f>B1+1</f></c>`,
		"D1": `<c r="D1"><f>A1&amp;&#34;x&#34;</f></c>`,
		"E1": `<c r="E1"><f ca="true">A1=7</f></c>`,
		"F1": `<c r="F1"><f>1/0</f></c>`,
		"G1": `<c r="G1"><v>5</v></c>`,
	})
	if got, want := strings.Join(shown(t, saved)[0][:4], " "), "9 90 91 9x"; got != want {
		t.Errorf("csvless shows %q, want %q", got, want)
	}
	if book := partOf(t, saved, "xl/workbook.xml"); !strings.Contains(book, `fullCalcOnLoad="true"`) {
		t.Errorf("workbook.xml does not ask for a calculation: %s", book)
	}
}

// TestSave_DropsResultsWithoutAFormulaOfTheirOwn covers array formulas and
// data tables: one cell has the formula, the others only their results.
func TestSave_DropsResultsWithoutAFormulaOfTheirOwn(t *testing.T) {
	wb := sharedBook(t, `<row r="1"><c r="A1"><v>1</v></c><c r="B1"><f t="array" ref="B1:C2">A1:A2*2</f><v>2</v></c><c r="C1" t="str"><v>x</v></c><c r="D1"><v>5</v></c></row>`+
		`<row r="2"><c r="A2"><v>2</v></c><c r="B2"><v>4</v></c><c r="C2" t="inlineStr"><is><t>y</t></is></c><c r="D2"><v>6</v></c></row>`+
		`<row r="3"><c r="B3"><v>7</v></c><c r="C3"><f t="dataTable" ref="C3:C4" dt2D="0" dtr="0" r1="A1"/><v>8</v></c></row>`+
		`<row r="4"><c r="B4"><v>9</v></c><c r="C4"><v>10</v></c></row>`, "")
	ov := edits.New()
	ov.Set(0, 0, "3")
	got := cellsXML(t, saveTo(t, wb, ov))
	for _, c := range []string{"B1", "C1", "B2", "C2", "C3", "C4"} {
		if strings.Contains(got[c], "<v>") || strings.Contains(got[c], "<is>") || strings.Contains(got[c], ` t="`) && !strings.Contains(got[c], "<f") {
			t.Errorf("%s = %s, want no result", c, got[c])
		}
	}
	checkCells(t, got, map[string]string{
		"D1": `<c r="D1"><v>5</v></c>`, "D2": `<c r="D2"><v>6</v></c>`,
		"B3": `<c r="B3"><v>7</v></c>`, "B4": `<c r="B4"><v>9</v></c>`,
	})
}

// TestSave_DropsResultsOnEverySheet covers a sheet no edit is on. Its XML
// is otherwise kept as it is, byte for byte.
func TestSave_DropsResultsOnEverySheet(t *testing.T) {
	const rest = `<unknown xmlns="urn:x">&#233;<!-- kept --></unknown>`
	wb := sharedBook(t, `<row r="1"><c r="A1"><v>1</v></c><c r="B1"  t='n' s="0" cm="1" vm="2" ><f>Sheet2!A1</f><v>10</v></c>`+
		`<c r="C1"><f t="shared" ref="C1:C2" si="0">Sheet2!A1&amp;"é"</f><v>1</v></c></row><row r="2"><c r="C2" t="str"><f t="shared" si="0"/><v>old</v></c></row>`, rest)
	ov := edits.New()
	ov.Set(0, 0, "99")
	path := t.TempDir() + "/saved.xlsx"
	saveSheets(t, wb, path, map[int]*edits.Overlay{1: ov})
	want := `<row r="1"><c r="A1"><v>1</v></c><c r="B1" s="0" cm="1" ><f>Sheet2!A1</f></c>` +
		`<c r="C1"><f>Sheet2!A1&amp;&#34;é&#34;</f></c></row><row r="2"><c r="C2"><f>Sheet2!A2&amp;&#34;é&#34;</f></c></row></sheetData>` + rest
	if got := partOf(t, path, "xl/worksheets/sheet1.xml"); !strings.Contains(got, want) {
		t.Errorf("Sheet1 =\n%s\nwant it to hold\n%s", got, want)
	}
}

// TestSave_WithoutEditsKeepsResults covers a save that changes nothing.
func TestSave_WithoutEditsKeepsResults(t *testing.T) {
	wb := sharedBook(t, sharedColumn, "")
	path := saveTo(t, wb, edits.New())
	if got := partOf(t, path, "xl/worksheets/sheet1.xml"); !strings.Contains(got, sharedColumn) {
		t.Errorf("Sheet1 = %s, want it unchanged", got)
	}
	if book := partOf(t, path, "xl/workbook.xml"); strings.Contains(book, "fullCalcOnLoad") {
		t.Errorf("workbook.xml = %s", book)
	}
}

// TestSave_KeepsCalculationSettings covers what a workbook says about how
// to calculate it, beside the request to do so.
func TestSave_KeepsCalculationSettings(t *testing.T) {
	src := sharedBook(t, sharedColumn, "")
	path := t.TempDir() + "/manual.xlsx"
	book := partOf(t, src.xf.Path, "xl/workbook.xml")
	old := regexp.MustCompile(`<calcPr[^>]*>(</calcPr>)?|</workbook>`).FindString(book)
	calc := `<calcPr calcId="191029" calcMode="manual" iterate="1" iterateCount="7" iterateDelta="0.5"/>`
	if old == "</workbook>" {
		calc += old
	}
	rewriteArchive(t, src.xf.Path, path, strings.NewReplacer(old, calc).Replace)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "x")
	got := regexp.MustCompile(`<calcPr[^>]*>`).FindString(partOf(t, saveTo(t, wb, ov), "xl/workbook.xml"))
	for _, want := range []string{`calcId="191029"`, `calcMode="manual"`, `iterate="true"`, `iterateCount="7"`, `iterateDelta="0.5"`, `fullCalcOnLoad="true"`} {
		if !strings.Contains(got, want) {
			t.Errorf("calcPr = %s, want %s", got, want)
		}
	}
}

// TestSave_LeavesASheetNoProgramCanRead covers a broken sheet beside the
// edited one: it is saved as it was, and is no reason to refuse the save.
func TestSave_LeavesASheetNoProgramCanRead(t *testing.T) {
	src := sharedBook(t, sharedColumn, "")
	path := t.TempDir() + "/broken.xlsx"
	rewriteArchive(t, src.xf.Path, path, strings.NewReplacer(`<v>40</v>`, `<v>40<f></v>`).Replace)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "x")
	if got := partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet2.xml"); !strings.Contains(got, `<v>40<f></v>`) {
		t.Errorf("Sheet2 = %s", got)
	}
}

// TestPreviewer_ReadsNoResultFromBeforeTheEdit checks what reads an array
// formula's other cells, whose results the file holds and excelize does not
// calculate, and INDIRECT, for which excelize takes a stored result.
func TestPreviewer_ReadsNoResultFromBeforeTheEdit(t *testing.T) {
	wb := sharedBook(t, `<row r="1"><c r="A1"><v>1</v></c><c r="B1"><f t="array" ref="B1:B2">A1:A2*2</f><v>2</v></c></row>`+
		`<row r="2"><c r="A2"><v>2</v></c><c r="B2"><v>4</v></c></row>`, "")
	p := newTestPreviewer(t, wb)
	d1, e1 := PreviewCell{0, 0, 3}, PreviewCell{0, 0, 4}
	p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{{0, 1, 0}: "9", d1: "=B2+1", e1: `=INDIRECT("B1")`}}, 1)
	r := nextResult(t, p)
	for _, c := range []PreviewCell{d1, e1} {
		if r.Values[c].Err == nil {
			t.Errorf("%v = %+v, want no result", c, r.Values[c])
		}
	}
}

// TestSave_ASheetWithoutAPart covers a sheet the workbook lists but has no
// file for: an edit on another sheet can still be saved.
func TestSave_ASheetWithoutAPart(t *testing.T) {
	src := sharedBook(t, sharedColumn, "")
	path := t.TempDir() + "/nopart.xlsx"
	rel := regexp.MustCompile(`<Relationship [^>]*worksheets/sheet2\.xml[^>]*>(</Relationship>)?`)
	rewriteArchive(t, src.xf.Path, path, func(s string) string { return rel.ReplaceAllString(s, "") })
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "x")
	checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{"B2": b2Kept})
}

// TestSave_DropsResultsOfASheetInUTF16 covers the other encoding a sheet
// may have. csvless can't show such a sheet, but Excel can.
func TestSave_DropsResultsOfASheetInUTF16(t *testing.T) {
	for name, tc := range map[string]struct {
		order       unicode.Endianness
		declaration string
	}{
		"little endian":  {unicode.LittleEndian, `<?xml version="1.0" encoding="UTF-16"?>`},
		"big endian":     {unicode.BigEndian, `<?xml version="1.0" encoding="UTF-16"?>`},
		"no encoding":    {unicode.LittleEndian, `<?xml version="1.0" standalone='yes' ?>`},
		"no declaration": {unicode.BigEndian, ""},
	} {
		t.Run(name, func(t *testing.T) {
			src := sharedBook(t, `<row r="1"><c r="A1"><v>1</v></c></row>`, "")
			path := t.TempDir() + "/utf16.xlsx"
			rewriteArchive(t, src.xf.Path, path, func(s string) string {
				if !strings.Contains(s, "<v>40</v>") {
					return s
				}
				s = strings.Replace(s, "<v>40</v>", `<f>Sheet1!A1&amp;"é"</f><v>old</v>`, 1)
				_, sheet, _ := strings.Cut(s, "?>")
				s, err := unicode.UTF16(tc.order, unicode.UseBOM).NewEncoder().String(tc.declaration + sheet)
				if err != nil {
					t.Fatal(err)
				}
				return s
			})
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(0, 0, "2")
			got := partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet2.xml")
			if !strings.Contains(got, `<f>Sheet1!A1&amp;"é"</f></c>`) || !strings.HasPrefix(got, xml.Header) || strings.Count(got, "<?xml") != 1 {
				t.Errorf("Sheet2 = %q", got)
			}
		})
	}
}
