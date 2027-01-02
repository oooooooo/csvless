package xlsxindex

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// rowsBook is a workbook whose first sheet holds exactly rows, and whose
// shared strings are sst. It returns its path.
func rowsBook(t *testing.T, rows, sst string, change func(string) string) string {
	t.Helper()
	src := buildWorkbook(t, func(xf *excelize.File) { set(t, xf, "A1", "PLACEHOLDER") })
	path := t.TempDir() + "/rows.xlsx"
	rewriteArchive(t, src, path, func(s string) string {
		if strings.Contains(s, "<sheetData>") {
			s = sheetDataXML.ReplaceAllLiteralString(s, rows)
		}
		if i := strings.Index(s, "<sst"); i >= 0 {
			s = s[:i] + sst
		}
		if change != nil {
			s = change(s)
		}
		return s
	})
	return path
}

const keptSST = `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="9" uniqueCount="2">` +
	`<si><t>one</t><phoneticPr fontId="1" type="noConversion"/><extLst><ext uri="x"/></extLst></si><!-- kept --><si><r><t>two</t></r></si></sst>`

// TestSave_ChangesOnlyTheEditedCell: a save wrote every row and cell of an
// edited sheet anew. A row without a number lost all else it said, so a
// hidden one showed, and the rest lost what excelize doesn't know.
func TestSave_ChangesOnlyTheEditedCell(t *testing.T) {
	const (
		first  = `<row hidden="1" ht="33" customHeight="1" s="1" customFormat="1"><c t="s"><v>0</v></c><c ><v>2</v></c></row>`
		second = `<row r="2" spans="1:4" ht="17.123456789012345" x14ac:dyDescent="0.25" xmlns:x14ac="urn:x14ac"><c r="A2" s="0"/><!-- </row> --><c r="C2" t='n'><v>3.0</v></c></row>`
		fifth  = `<row r="5" x14ac:dyDescent="0.25" xmlns:x14ac="urn:x14ac"/>`
		sixth  = `<row r="6"><c r="A6" t="e" vm="1" cm="1"><v>#VALUE!</v></c><c r="B6" t="e" vm="1"><v>#VALUE!</v></c></row>`
		eighth = `<row r="8" foo="a>b"><!-- <row r="1"> --><c r="a8" foo="1" vm="1"><v>8</v><extLst><ext uri="k"/></extLst></c><extLst><ext uri="r"/></extLst></row>`
	)
	tags := regexp.MustCompile(`<(/?)(\w)`)
	text := func(ref string) string { return `<c r="` + ref + `" t="s"><v>2</v></c>` }
	for _, tc := range []struct {
		name     string
		cells    map[string]string // by reference
		old, new string            // what changes of all rows
	}{
		{"a cell in a row without a number", map[string]string{"B1": "x"}, `<c ><v>2</v></c>`, `<c t="s"><v>2</v></c>`},
		{"the first cell, without a reference", map[string]string{"A1": "x"}, `<c t="s"><v>0</v></c>`, `<c t="s"><v>2</v></c>`},
		{"an empty cell", map[string]string{"A2": "x"}, `<c r="A2" s="0"/>`, `<c r="A2" s="0" t="s"><v>2</v></c>`},
		{"a cell between two", map[string]string{"B2": "x"}, `<c r="C2"`, text("B2") + `<c r="C2"`},
		{"a cell at the end of a row", map[string]string{"D2": "x"}, `<v>3.0</v></c>`, `<v>3.0</v></c>` + text("D2")},
		{"a row with no cell", map[string]string{"B5": "x"}, `x14ac:dyDescent="0.25" xmlns:x14ac="urn:x14ac"/>`, `x14ac:dyDescent="0.25" xmlns:x14ac="urn:x14ac">` + text("B5") + `</row>`},
		{"a row between two", map[string]string{"B3": "x", "C3": "4"}, fifth, `<row r="3">` + text("B3") + `<c r="C3"><v>4</v></c></row>` + fifth},
		{"a row after the last", map[string]string{"A9": "x"}, `</sheetData>`, `<row r="9">` + text("A9") + `</row></sheetData>`},
		{"a picture", map[string]string{"A6": "x"}, `<c r="A6" t="e" vm="1" cm="1"><v>#VALUE!</v></c>`, text("A6")},
		{"a number", map[string]string{"C2": "4"}, `<c r="C2" t='n'><v>3.0</v></c>`, `<c r="C2"><v>4</v></c>`},
		{"a formula", map[string]string{"C2": "=1+1"}, `<c r="C2" t='n'><v>3.0</v></c>`, `<c r="C2" t="str"><f>1+1</f></c>`},
		{"a cell with more in it", map[string]string{"A8": "x"}, `<c r="a8" foo="1" vm="1"><v>8</v><extLst><ext uri="k"/></extLst></c>`, `<c r="a8" foo="1" t="s"><v>2</v><extLst><ext uri="k"/></extLst></c>`},
		{"a cell before a row's extension", map[string]string{"B8": "x"}, `<extLst><ext uri="r"/></extLst></row>`, text("B8") + `<extLst><ext uri="r"/></extLst></row>`},
		{"a text that is there", map[string]string{"C2": "one"}, `<c r="C2" t='n'><v>3.0</v></c>`, `<c r="C2" t="s"><v>0</v></c>`},
	} {
		for _, prefix := range []string{"", "x:"} {
			t.Run(fmt.Sprint(tc.name, "/", prefix), func(t *testing.T) {
				change := func(s string) string { return s }
				old := tc.old
				if prefix != "" {
					change = func(s string) string {
						if !strings.Contains(s, "<sheetData>") && !strings.Contains(s, "<sst") {
							return s
						}
						return strings.Replace(tags.ReplaceAllString(s, "<${1}x:$2"), `xmlns="`, `xmlns:x="`, 1)
					}
					old = tags.ReplaceAllString(old, "<${1}x:$2")
				}
				path := rowsBook(t, `<sheetData>`+first+second+fifth+sixth+eighth+`</sheetData>`, keptSST, change)
				wb, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = wb.Close() })
				ov := edits.New()
				added := false
				for at, v := range tc.cells {
					col, row, err := excelize.CellNameToCoordinates(at)
					if err != nil {
						t.Fatal(err)
					}
					ov.Set(row-1, col-1, v)
					added = added || v == "x"
				}
				saved := saveTo(t, wb, ov)
				was, is := partOf(t, path, "xl/worksheets/sheet1.xml"), partOf(t, saved, "xl/worksheets/sheet1.xml")
				if n := strings.Count(was, old); n != 1 {
					t.Fatalf("%d of %s in %s", n, old, was)
				}
				want := tc.new
				if prefix != "" {
					want = tags.ReplaceAllString(want, "<${1}x:$2")
				}
				if want = strings.Replace(was, old, want, 1); is != want {
					t.Errorf("saved as\n%s\nwant\n%s", is, want)
				}
				checkXML(t, saved)
				for at, v := range tc.cells {
					col, row, _ := excelize.CellNameToCoordinates(at)
					if got := shown(t, saved)[row-1][col-1]; got != strings.Replace(v, "=1+1", "2", 1) {
						t.Errorf("%s reopened as %q, want %q", at, got, v)
					}
				}

				was, is = partOf(t, path, "xl/sharedStrings.xml"), partOf(t, saved, "xl/sharedStrings.xml")
				if added {
					head, rest, _ := strings.Cut(was, `count="9" uniqueCount="2"`)
					end := strings.LastIndex(rest, "</")
					item := `<si><t>x</t></si>`
					if prefix != "" {
						item = `<x:si><x:t>x</x:t></x:si>`
					}
					was = head + `count="10" uniqueCount="3"` + rest[:end] + item + rest[end:]
				}
				if is != was {
					t.Errorf("shared strings saved as\n%s\nwant\n%s", is, was)
				}
			})
		}
	}
}

// TestSave_TwiceWithAPrefix covers what a save has written being read by the
// next one.
func TestSave_TwiceWithAPrefix(t *testing.T) {
	tags := regexp.MustCompile(`<(/?)(\w)`)
	const first = `<x:row hidden="1" ht="33" foo="1"><x:c><x:v>1</x:v></x:c></x:row>`
	path := rowsBook(t, `<sheetData>`+tags.ReplaceAllString(first, "<$1$2")+`</sheetData>`, keptSST, func(s string) string {
		if !strings.Contains(s, "<sheetData>") && !strings.Contains(s, "<sst") {
			return s
		}
		s = strings.NewReplacer("<x:", "<", "</x:", "</").Replace(s)
		return strings.Replace(tags.ReplaceAllString(s, "<${1}x:$2"), `xmlns="`, `xmlns:x="`, 1)
	})
	for _, at := range []gridCell{{1, 2}, {2, 2}, {2, 1}} {
		wb, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wb.Close() })
		ov := edits.New()
		ov.Set(at.row-1, at.col-1, "text of "+at.String())
		path = saveTo(t, wb, ov)
	}
	if got := partOf(t, path, "xl/worksheets/sheet1.xml"); !strings.Contains(got, strings.TrimSuffix(first, "</x:row>")) {
		t.Errorf("saved as %s", got)
	}
	if got := partOf(t, path, "xl/sharedStrings.xml"); !strings.Contains(got, `<x:ext uri="x"/>`) {
		t.Errorf("shared strings = %s", got)
	}
	if got := shown(t, path); got[1][0] != "text of A2" || got[1][1] != "text of B2" || got[0][1] != "text of B1" {
		t.Errorf("reopened as %q", got)
	}
}

// TestSave_MergedRanges: an edit goes to the top left cell, which the grid
// shows, also where the reference names another first, or ranges overlap.
func TestSave_MergedRanges(t *testing.T) {
	for _, tc := range []struct {
		refs   []string
		header int
		edit   gridCell
		want   gridCell
	}{
		{[]string{"A1:B2"}, 0, gridCell{2, 2}, gridCell{1, 1}},
		{[]string{"B2:A1"}, 0, gridCell{1, 1}, gridCell{1, 1}},
		{[]string{"D5:C4"}, 0, gridCell{4, 4}, gridCell{3, 4}},
		{[]string{"B1:C2", "A2:B3"}, 1, gridCell{1, 2}, gridCell{1, 1}},
		{[]string{"A1:A3"}, 1, gridCell{1, 2}, gridCell{1, 1}},
	} {
		for _, value := range []string{"edited", "7"} {
			t.Run(fmt.Sprint(tc.refs, value), func(t *testing.T) {
				merges := `<mergeCell ref="` + strings.Join(tc.refs, `"/><mergeCell ref="`) + `"/>`
				path := rowsBook(t, `<sheetData><row r="1"><c r="A1"><v>1</v></c><c r="C1"><v>3</v></c></row><row r="2"><c r="A2"><v>2</v></c></row></sheetData><mergeCells>`+merges+`</mergeCells>`, keptSST, nil)
				wb, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = wb.Close() })
				ov := edits.New()
				ov.Set(tc.edit.row-1-tc.header, tc.edit.col-1, value)
				saved := t.TempDir() + "/saved.xlsx"
				f, err := os.Create(saved)
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(wb.Save(f, map[int]*edits.Overlay{0: ov}, tc.header), f.Close()); err != nil {
					t.Fatal(err)
				}
				sheet := partOf(t, saved, "xl/worksheets/sheet1.xml")
				cell := regexp.MustCompile(`<c r="` + tc.want.String() + `"[^>]*><v>([^<]*)</v></c>`).FindStringSubmatch(sheet)
				if want := map[string]string{"edited": "2", "7": "7"}[value]; cell == nil || cell[1] != want {
					t.Errorf("%s = %q, want %s, in %s", tc.want, cell, want, sheet)
				}
				if !strings.Contains(sheet, merges) {
					t.Errorf("the merged ranges changed: %s", sheet)
				}
			})
		}
	}
}

// TestSave_MergedRangeWithFormulas covers two edits that go to one cell, the
// later of which stays, of a sheet whose shared formulas are written out.
func TestSave_MergedRangeWithFormulas(t *testing.T) {
	path := rowsBook(t, `<sheetData><row r="1" foo="1"><c r="A1"><v>1</v></c><c r="D1"><f t="shared" ref="D1:D2" si="0">C1</f><v>0</v></c></row><row r="2"><c r="B2"><v>9</v></c><c r="D2"><f t="shared" si="0"/><v>0</v></c></row></sheetData><mergeCells><mergeCell ref="B2:A1"/></mergeCells>`, keptSST, nil)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "7")
	ov.Set(1, 1, "8")
	ov.Set(0, 3, "6")
	sheet := partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet1.xml")
	if want := `<sheetData><row r="1" foo="1"><c r="A1"><v>8</v></c><c r="D1"><v>6</v></c></row><row r="2"><c r="B2"><v>9</v></c>`; !strings.Contains(sheet, want) {
		t.Errorf("saved as %s, want %s in it", sheet, want)
	}
}

// TestSave_OtherPlacesForTheSame covers a row that comes again or too early:
// readers take the later one, so the edit must not have the old cell after
// it.
func TestSave_OtherPlacesForTheSame(t *testing.T) {
	for _, tc := range []struct {
		rows string
		edit gridCell
		gone string
	}{
		{`<row r="1"><c r="A1"><v>1</v></c></row><row r="3"><c r="A3"><v>3</v></c></row><row r="2"><c r="A2"><v>22</v></c></row>`, gridCell{1, 2}, "<v>22</v>"},
		{`<row r="1"><c r="A1"><v>1</v></c></row><row r="1"><c r="A1"><v>33</v></c></row>`, gridCell{1, 1}, "<v>33</v>"},
		{`<row r="1"><c r="A1"><v>1</v></c><c r="B1"><v>2</v></c><c r="A1"><v>33</v></c></row>`, gridCell{3, 1}, "<v>33</v>"},
		{`<row r="1"><c r="C1"><v>1</v></c><c r="B1"><v>33</v></c></row>`, gridCell{2, 1}, "<v>33</v>"},
		{`<row r="1"><c r="A1"><v>11</v></c></row><row r="2"/><row><c r="A1"><v>33</v></c></row>`, gridCell{1, 1}, "<v>33</v>"},
	} {
		path := rowsBook(t, `<sheetData>`+tc.rows+`</sheetData>`, keptSST, nil)
		wb, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wb.Close() })
		ov := edits.New()
		ov.Set(tc.edit.row-1, tc.edit.col-1, "edited")
		sheet := partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet1.xml")
		if n := strings.Count(sheet, fmt.Sprintf(`<row r="%d"`, tc.edit.row)); n != 1 || tc.gone != "" && strings.Contains(sheet, tc.gone) {
			t.Errorf("%s\nsaved as %s", tc.rows, sheet)
		}
	}
}

// TestSave_KeepsAnEditedCellsStyle covers a cell with no style of its own in
// a column of percentages: it became one. What is typed into it is not a
// percentage either.
func TestSave_KeepsAnEditedCellsStyle(t *testing.T) {
	src := buildWorkbook(t, func(xf *excelize.File) {
		style, err := xf.NewStyle(&excelize.Style{NumFmt: 9})
		if err != nil {
			t.Fatal(err)
		}
		if err := xf.SetColStyle("Sheet1", "A", style); err != nil {
			t.Fatal(err)
		}
		set(t, xf, "A2", "PLACEHOLDER")
	})
	path := t.TempDir() + "/style.xlsx"
	rewriteArchive(t, src, path, func(s string) string {
		if strings.Contains(s, "<sheetData>") {
			s = sheetDataXML.ReplaceAllLiteralString(s, `<sheetData><row r="1"><c r="A1"><v>1</v></c></row><row r="2"><c r="A2" s="1"><v>1</v></c></row><row r="3"><c r="B3"><v>1</v></c></row></sheetData>`)
		}
		return s
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	for row, want := range []string{"5", "0.05", "0.05"} {
		got := wb.EnteredValue(0, row, 0, 0, "5")
		if got != want {
			t.Errorf("5 typed into A%d is %s, want %s", row+1, got, want)
		}
		ov.Set(row, 0, got)
	}
	checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{
		"A1": `<c r="A1"><v>5</v></c>`, "A2": `<c r="A2" s="1"><v>0.05</v></c>`, "A3": `<c r="A3" s="1"><v>0.05</v></c>`,
	})
}

// TestSave_WhatHasNoStyleOfItsOwn covers what a cell in a row or column with
// a style may hold: one that holds anything is as it says, a number in no
// format, and what is typed is read, saved and shown as such.
func TestSave_WhatHasNoStyleOfItsOwn(t *testing.T) {
	const own = "0.05"
	for cell, want := range map[string]string{
		`<c r="A1"><v>0.30000000000000004</v></c>`:       "5",
		`<c r="A1"><v>1.5E-5</v></c>`:                    "5",
		`<c r="A1" s="0"><f>1+1</f></c>`:                 "5",
		`<c r="A1"><f>1+1</f><v/></c>`:                   "5",
		`<c r="A1" t="str"><f>"a"</f><v>a</v></c>`:       "5",
		`<c r="A1" t="b"><v>1</v></c>`:                   "5",
		`<c r="A1" t="e"><v>#N/A</v></c>`:                "5",
		`<c r="A1" t="s"><v>2</v></c>`:                   "5", // ""
		`<c r="A1" s="1"><v>0.30000000000000004</v></c>`: own,
		`<c r="A1"/>`:            own,
		`<c r="A1" s="0"/>`:      own,
		`<c r="A1" s="00"/>`:     own,
		`<c r="A1"><v/></c>`:     own,
		`<c r="B1"><v>1</v></c>`: own,
	} {
		for _, in := range []string{"column", "row"} {
			src := buildWorkbook(t, func(xf *excelize.File) {
				style, err := xf.NewStyle(&excelize.Style{NumFmt: 9})
				if err != nil {
					t.Fatal(err)
				}
				if err := xf.SetColStyle("Sheet1", "A", style); err != nil {
					t.Fatal(err)
				}
				set(t, xf, "A2", "PLACEHOLDER")
			})
			path := t.TempDir() + "/style.xlsx"
			rewriteArchive(t, src, path, func(s string) string {
				row := `<row r="1">`
				if in == "row" {
					row = `<row r="1" s="1" customFormat="1">`
					s = regexp.MustCompile(`<cols>.*</cols>`).ReplaceAllString(s, "")
				}
				s = sheetDataXML.ReplaceAllLiteralString(s, `<sheetData>`+row+cell+`</row></sheetData>`)
				return strings.Replace(s, "</sst>", "<si><t>b</t></si><si><t></t></si></sst>", 1)
			})
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			got := wb.EnteredValue(0, 0, 0, 0, "5")
			if got != want {
				t.Errorf("%s in a %s: 5 typed is %s, want %s", cell, in, got, want)
			}
			ov := edits.New()
			ov.Set(0, 0, got)
			if now, later := wb.ShownEdit(0, 0, 0, 0, got), shown(t, saveTo(t, wb, ov))[0][0]; now != later {
				t.Errorf("%s in a %s: shown as %s, and reopened as %s", cell, in, now, later)
			}
		}
	}
}

// TestSave_ArrayResultHasNoStyleOfItsOwn covers the same for a cell that an
// array formula of another fills.
func TestSave_ArrayResultHasNoStyleOfItsOwn(t *testing.T) {
	for cell, want := range map[string]string{
		`<c r="B2"><v>3</v></c>`:         `<c r="B2"><v>5</v></c>`,
		`<c r="B2" t="str"><v>a</v></c>`: "5", // a text, which stays one
	} {
		src := buildWorkbook(t, func(xf *excelize.File) {
			style, err := xf.NewStyle(&excelize.Style{NumFmt: 9})
			if err != nil {
				t.Fatal(err)
			}
			if err := xf.SetColStyle("Sheet1", "B", style); err != nil {
				t.Fatal(err)
			}
			set(t, xf, "A2", "PLACEHOLDER")
		})
		path := t.TempDir() + "/array.xlsx"
		rewriteArchive(t, src, path, func(s string) string {
			return sheetDataXML.ReplaceAllLiteralString(s, `<sheetData><row r="1"><c r="B1"><f t="array" ref="B1:B2">{2;3}</f><v>2</v></c></row><row r="2">`+cell+`</row></sheetData>`)
		})
		wb, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wb.Close() })
		ov := edits.New()
		ov.Set(1, 1, wb.EnteredValue(0, 1, 1, 0, "5"))
		saved := saveTo(t, wb, ov)
		if got := shown(t, saved)[1][1]; got != "5" {
			t.Errorf("%s: 5 typed is %s once reopened", cell, got)
		}
		got := cellsXML(t, saved)["B2"]
		if want == "5" && !strings.Contains(got, `t="`) || want != "5" && got != want {
			t.Errorf("%s: saved as %s, want %s", cell, got, want)
		}
	}
}

// TestSave_TextColumn covers a number typed over one that is not a text, in
// a column of texts.
func TestSave_TextColumn(t *testing.T) {
	src := buildWorkbook(t, func(xf *excelize.File) {
		style, err := xf.NewStyle(&excelize.Style{NumFmt: 49})
		if err != nil {
			t.Fatal(err)
		}
		if err := xf.SetColStyle("Sheet1", "A", style); err != nil {
			t.Fatal(err)
		}
		set(t, xf, "A2", "PLACEHOLDER")
	})
	path := t.TempDir() + "/text.xlsx"
	rewriteArchive(t, src, path, func(s string) string {
		return sheetDataXML.ReplaceAllLiteralString(s, `<sheetData><row r="1"><c r="A1"><v>5</v></c></row></sheetData>`)
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "7")
	checkCells(t, cellsXML(t, saveTo(t, wb, ov)), map[string]string{"A1": `<c r="A1"><v>7</v></c>`})
}

// TestSave_StringsPartOfAnotherName covers a workbook whose shared strings
// are in a part that its relationships name otherwise than excelize does:
// its texts were not shown, and a save gave them that of the edit.
func TestSave_StringsPartOfAnotherName(t *testing.T) {
	for _, target := range []string{"strings.xml", "/xl/strings.xml", "other/sharedStrings.xml"} {
		name := "xl/" + strings.TrimPrefix(target, "/xl/")
		src := rowsBook(t, `<sheetData><row r="1"><c r="A1"><v>1</v></c><c r="B1" t="s"><v>0</v></c></row></sheetData>`, keptSST, nil)
		path := t.TempDir() + "/strings.xlsx"
		moveEntry(t, src, path, "xl/sharedStrings.xml", name, func(s string) string {
			s = regexp.MustCompile(`Target="[^"]*sharedStrings.xml"`).ReplaceAllString(s, `Target="`+target+`"`)
			return strings.ReplaceAll(s, `PartName="/xl/sharedStrings.xml"`, `PartName="/`+name+`"`)
		})
		if got := shown(t, path); got[0][1] != "one" {
			t.Errorf("%s: opened as %q", target, got)
		}
		wb, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wb.Close() })
		ov := edits.New()
		ov.Set(0, 0, "new")
		saved := saveTo(t, wb, ov)
		if got := shown(t, saved); got[0][0] != "new" || got[0][1] != "one" {
			t.Errorf("%s: reopened as %q", target, got)
		}
		if got := partOf(t, saved, "xl/sharedStrings.xml"); !strings.Contains(got, `<ext uri="x"/>`) {
			t.Errorf("%s: saved as %s", target, got)
		}
		for _, part := range []string{"[Content_Types].xml", "xl/_rels/workbook.xml.rels"} {
			if got := partOf(t, saved, part); strings.Count(got, "trings.xml") != 1 || !strings.Contains(got, `="/xl/sharedStrings.xml"`) {
				t.Errorf("%s: %s = %s", target, part, got)
			}
		}
	}
}

func moveEntry(t *testing.T, src, dst, from, to string, change func(string) string) {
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
	for _, f := range zr.File {
		data, err := readPart(&zr.Reader, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		name := f.Name
		if name == from {
			name = to
		}
		w, err := zw.Create(name)
		if err == nil {
			_, err = w.Write([]byte(change(string(data))))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(zw.Close(), out.Close()); err != nil {
		t.Fatal(err)
	}
}

// TestSave_SharedStringsElsewhere covers strings in another encoding, under
// a name in other letters, with an extension after them, and none.
func TestSave_SharedStringsElsewhere(t *testing.T) {
	head, items, _ := strings.Cut(strings.TrimSuffix(keptSST, "</sst>"), "<si>")
	items = "<si>" + items
	for name, tc := range map[string]struct {
		sst    string
		change func(string) string
		want   string
	}{
		"encoding":  {strings.Replace(keptSST, "one", "\xe9", 1), strings.NewReplacer(`<?xml version="1.0" encoding="UTF-8"?>`+"\n<sst", `<?xml version="1.0" encoding="windows-1252"?>`+"\n<sst").Replace, strings.Replace(items, "one", "é", 1) + `<si><t>x</t></si></sst>`},
		"name":      {keptSST, strings.NewReplacer("sharedStrings.xml", "SharedStrings.xml").Replace, items + `<si><t>x</t></si></sst>`},
		"extension": {head + items + `<extLst><ext uri="z"/></extLst></sst>`, nil, items + `<si><t>x</t></si><extLst><ext uri="z"/></extLst></sst>`},
		"none":      {`<sst xmlns="` + transitionalMain + `" />`, nil, `"><si><t>x</t></si></sst>`},
		"CDATA":     {head + `<si><t><![CDATA[</si><si>]]></t></si></sst>`, nil, `<si><t><![CDATA[</si><si>]]></t></si><si><t>x</t></si></sst>`},
	} {
		t.Run(name, func(t *testing.T) {
			path := rowsBook(t, `<sheetData><row r="1"><c r="A1" t="str"><v>1</v></c></row></sheetData>`, tc.sst, tc.change)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(0, 0, "x")
			saved := saveTo(t, wb, ov)
			if got := partOf(t, saved, "xl/sharedStrings.xml"); !strings.HasSuffix(got, tc.want) {
				t.Errorf("saved as %s\nwant it to end in %s", got, tc.want)
			}
			if got := shown(t, saved); got[0][0] != "x" {
				t.Errorf("reopened as %q", got)
			}
		})
	}
}

// TestSave_RowsOutOfOrder covers sheets where a place in the XML is not the
// one of a cell for sure: excelize writes their cells, as it reads them.
// Rows or cells in the wrong order are in TestSave_OtherPlacesForTheSame, as
// excelize shows those in other places than it edits.
func TestSave_RowsOutOfOrder(t *testing.T) {
	for name, rows := range map[string]string{
		"no reference": `<row r="1"><c r="A1"><v>1</v></c><c r="D1"><v>4</v></c><c><v>5</v></c></row><row r="3"><c r="A3"><v>3</v></c></row>`,
	} {
		t.Run(name, func(t *testing.T) {
			path := rowsBook(t, `<sheetData>`+rows+`</sheetData>`, keptSST, nil)
			for _, at := range []gridCell{{1, 1}, {2, 1}, {1, 2}, {1, 3}, {2, 3}, {1, 5}} {
				wb, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = wb.Close() })
				ov := edits.New()
				ov.Set(at.row-1, at.col-1, "edited")
				want := shown(t, path)
				got := shown(t, saveTo(t, wb, ov))
				for r := range max(len(want), len(got)) {
					for c := range 5 {
						cell := func(rows [][]string) string {
							if r < len(rows) && c < len(rows[r]) {
								return rows[r][c]
							}
							return ""
						}
						w := cell(want)
						if (gridCell{c + 1, r + 1}) == at {
							w = "edited"
						}
						if cell(got) != w {
							t.Errorf("edit of %s: %s reads %q, want %q", at, gridCell{c + 1, r + 1}, cell(got), w)
						}
					}
				}
			}
		})
	}
}

// TestSave_TwoSheetsOfOnePart covers a workbook two of whose sheets are the
// same part: it gets the edits of both.
func TestSave_TwoSheetsOfOnePart(t *testing.T) {
	src := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", "PLACEHOLDER")
		if _, err := xf.NewSheet("Sheet2"); err != nil {
			t.Fatal(err)
		}
	})
	path := t.TempDir() + "/same.xlsx"
	second := regexp.MustCompile(`(name="Sheet2"[^>]* r:id=)"[^"]*"`)
	first := regexp.MustCompile(`name="Sheet1"[^>]* r:id="([^"]*)"`)
	rewriteArchive(t, src, path, func(s string) string {
		if id := first.FindStringSubmatch(s); id != nil {
			s = second.ReplaceAllString(s, `${1}"`+id[1]+`"`)
		}
		return s
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	one, two := edits.New(), edits.New()
	one.Set(1, 1, "4")
	two.Set(0, 1, "5")
	saved := t.TempDir() + "/saved.xlsx"
	saveSheets(t, wb, saved, map[int]*edits.Overlay{0: one, 1: two})
	checkCells(t, cellsXML(t, saved), map[string]string{"B2": `<c r="B2"><v>4</v></c>`, "B1": `<c r="B1"><v>5</v></c>`})
}

// TestSave_IntoNoRows covers a sheet whose element for the rows is empty.
func TestSave_IntoNoRows(t *testing.T) {
	path := rowsBook(t, `<sheetData foo="1" />`, keptSST, nil)
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(1, 1, "7")
	sheet := partOf(t, saveTo(t, wb, ov), "xl/worksheets/sheet1.xml")
	if want := `<sheetData foo="1"><row r="2"><c r="B2"><v>7</v></c></row></sheetData>`; !strings.Contains(sheet, want) {
		t.Errorf("saved as %s, want %s in it", sheet, want)
	}
}

// TestTagScanner covers what only looks like a tag, or the end of one.
func TestTagScanner(t *testing.T) {
	s := tagScanner{data: []byte(`<?xml a="<b>"?><!-- <b> --><a x="1>2" y='"/>'><![CDATA[<b>]]><c/></a >`)}
	var got []string
	for {
		tag, ok := s.next()
		if !ok {
			break
		}
		got = append(got, fmt.Sprint(tag.name, tag.opens, tag.ends, tag.end-tag.start))
	}
	if want := "atrue false 19 ctrue true 4 afalse true 5"; strings.Join(got, " ") != want {
		t.Errorf("tags %q, want %q", got, want)
	}
}
