package xlsxindex

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html/charset"

	"github.com/oooooooo/csvless/internal/edits"
)

// What excelize leaves out of a sheet or the workbook as it writes them, or
// writes with another meaning: each was lost by editing any cell.
const (
	protectedSheet = `<sheetProtection password="CE28" sheet="1" objects="1" scenarios="1"/>`
	sortedFilter   = `<autoFilter ref="A1:A4"><sortState ref="A2:A4"><sortCondition descending="1" ref="A2:A4"/></sortState></autoFilter>`
	kanaCells      = `<dataValidations count="1"><dataValidation type="list" imeMode="hiragana" sqref="D1"><formula1>"a,b"</formula1></dataValidation></dataValidations>`
	sheetRest      = protectedSheet + sortedFilter + `<!-- é -->` + kanaCells + `<pageMargins left="0.7" right="0.7" top="0.75" bottom="0.75" header="0.3" footer="0.3"/>`
	readOnlyBook   = `<fileSharing readOnlyRecommended="1" userName="me"/>`
	lockedBook     = `<workbookProtection workbookPassword="ABCD" lockStructure="1"/>`
)

var sheetDataXML = regexp.MustCompile(`(?s)<(\w+:)?sheetData\s*/>|<(\w+:)?sheetData\b.*?</(\w+:)?sheetData>`)

// keepBook is sharedBook with sheetRest on its first sheet, readOnlyBook and
// lockedBook in the workbook, and change applied to every part. It returns
// its path.
func keepBook(t *testing.T, change func(string) string) string {
	t.Helper()
	src := sharedBook(t, sharedColumn, sheetRest)
	path := t.TempDir() + "/keep.xlsx"
	book := strings.NewReplacer(`<workbookPr`, readOnlyBook+`<workbookPr`, `<bookViews>`, lockedBook+`<bookViews>`)
	rewriteArchive(t, src.xf.Path, path, func(s string) string {
		if strings.Contains(s, "<workbook ") {
			s = book.Replace(regexp.MustCompile(`<workbookProtection[^>]*>(</workbookProtection>)?`).ReplaceAllString(s, ""))
			if !strings.Contains(s, readOnlyBook) || !strings.Contains(s, lockedBook) {
				t.Fatalf("workbook.xml = %s", s)
			}
		}
		return change(s)
	})
	return path
}

// TestSave_KeepsAllButTheCells: a save wrote the edited sheet and the
// workbook anew from what excelize knows of them. A protected sheet came
// out with what the protection forbids allowed, as excelize writes a
// missing attribute that stands for true as false.
func TestSave_KeepsAllButTheCells(t *testing.T) {
	same := func(s string) string { return s }
	const main = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	tags := regexp.MustCompile(`<(/?)(\w)`)
	for _, tc := range []struct {
		name   string
		change func(string) string
	}{
		{"as Excel writes it", same},
		{"a prefix on every element", func(s string) string {
			if !strings.Contains(s, "<worksheet ") && !strings.Contains(s, "<workbook ") {
				return s
			}
			return strings.Replace(tags.ReplaceAllString(s, "<${1}x:$2"), `xmlns="`+main+`"`, `xmlns:x="`+main+`"`, 1)
		}},
		{"a sheet in another encoding", func(s string) string {
			if !strings.Contains(s, "<worksheet ") {
				return s
			}
			return strings.NewReplacer(`encoding="UTF-8"`, `encoding="windows-1252"`, "é", "\xe9").Replace(s)
		}},
		{"Strict", strings.NewReplacer(main, "http://purl.oclc.org/ooxml/spreadsheetml/main",
			transitionalRels, strictRels).Replace},
		{"calcPr with a prefix of its own", func(s string) string {
			if !strings.Contains(s, "<workbook ") {
				return s
			}
			s = regexp.MustCompile(`<calcPr[^>]*>(</calcPr>)?`).ReplaceAllString(s, "")
			return strings.NewReplacer("<workbook ", `<workbook xmlns:x="`+main+`" `, `</sheets>`, `</sheets><x:calcPr calcId="1"/>`).Replace(s)
		}},
		{"the end tag in an extension", strings.NewReplacer("</worksheet>", `<extLst><ext uri="u"><!-- </sheetData> --></ext></extLst></worksheet>`).Replace},
		{"the end tag in a comment before it", strings.NewReplacer("</sheetData>", "<!-- </sheetData> in --></sheetData>").Replace},
		{"names and no settings of the calculation", func(s string) string {
			s = regexp.MustCompile(`<calcPr[^>]*>(</calcPr>)?`).ReplaceAllString(s, "")
			return strings.Replace(s, `</sheets>`, `</sheets><definedNames><definedName name="n">Sheet1!$A$1</definedName></definedNames>`, 1)
		}},
		{"the end tag in a comment", strings.NewReplacer("<!-- é -->", "<!-- </sheetData > -->").Replace},
		{"settings of the calculation", strings.NewReplacer(`</sheets>`, `</sheets><definedNames><definedName name="n" xlm="1">Sheet1!$A$1</definedName></definedNames><calcPr calcId="1" fullCalcOnLoad = '0' iterate="1"/><oleSize ref="A1"/>`).Replace},
		{"no settings of the calculation", func(s string) string {
			return regexp.MustCompile(`<calcPr[^>]*>(</calcPr>)?`).ReplaceAllString(s, "")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := keepBook(t, tc.change)
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(5, 3, "edited")
			saved := saveTo(t, wb, ov)
			decode := func(path, part string) string {
				b, err := toUTF8([]byte(partOf(t, path, part)))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}

			rest := func(s string) string {
				return sheetDataXML.ReplaceAllString(strings.Replace(s, "<!-- </sheetData> in -->", "", 1), "|")
			}
			was, is := decode(path, "xl/worksheets/sheet1.xml"), decode(saved, "xl/worksheets/sheet1.xml")
			if rest(was) != rest(is) || !strings.Contains(rest(is), "|") {
				t.Errorf("beside its cells, Sheet1 was\n%s\nis\n%s", rest(was), rest(is))
			}
			calc := regexp.MustCompile(`<(x:)?calcPr[^>]*>(</(x:)?calcPr>)?`)
			was, is = decode(path, "xl/workbook.xml"), decode(saved, "xl/workbook.xml")
			if calc.ReplaceAllString(was, "") != calc.ReplaceAllString(is, "") {
				t.Errorf("beside the calculation, the workbook was\n%s\nis\n%s", was, is)
			}
			if n := strings.Count(calc.FindString(is), "fullCalcOnLoad"); n != 1 || !strings.Contains(is, `fullCalcOnLoad="true"`) {
				t.Errorf("calcPr = %s", calc.FindString(is))
			}
			if strings.Index(is, "calcPr") < strings.LastIndex(is, "definedNames>") {
				t.Errorf("calcPr is not after the names: %s", is)
			}
			// Every part is well formed, and the cells are in the namespace
			// of their sheet, which excelize doesn't look at.
			checkXML(t, saved)
			for _, part := range []string{"xl/styles.xml", "xl/theme/theme1.xml"} {
				if partOf(t, path, part) != partOf(t, saved, part) {
					t.Errorf("%s changed", part)
				}
			}
			before, after := shown(t, path), shown(t, saved)
			if before[0][0] != after[0][0] || after[5][3] != "edited" {
				t.Errorf("reopened as %q, was %q", after, before)
			}
		})
	}
}

// checkXML fails unless each part of the workbook at path is well formed and
// in one of the two forms of the format, Transitional or Strict, as a whole.
func checkXML(t *testing.T, path string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	strict := strings.Contains(partOf(t, path, "xl/workbook.xml"), "http://purl.oclc.org/")
	for _, e := range zr.File {
		if !strings.HasSuffix(e.Name, ".xml") && !strings.HasSuffix(e.Name, ".rels") {
			continue
		}
		text := partOf(t, path, e.Name)
		if strings.HasPrefix(e.Name, "xl/") || strings.HasSuffix(e.Name, ".rels") {
			if strict && (strings.Contains(text, transitionalMain) || strings.Contains(text, transitionalRels)) ||
				!strict && strings.Contains(text, "http://purl.oclc.org/") {
				t.Errorf("%s is not in the form of the workbook: %s", e.Name, text)
			}
		}
		d := xml.NewDecoder(strings.NewReader(text))
		d.CharsetReader = charset.NewReaderLabel
		root := ""
		for {
			tok, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("%s: %v\n%s", e.Name, err, text)
				break
			}
			if se, ok := tok.(xml.StartElement); ok {
				if root == "" {
					root = se.Name.Space
				}
				if l := se.Name.Local; (l == "sheetData" || l == "row" || l == "c" || l == "calcPr") && se.Name.Space != root {
					t.Errorf("%s: <%s> is in the namespace %q, not %q", e.Name, l, se.Name.Space, root)
				}
			}
		}
	}
}

// TestSave_StrictOnlyInNames covers a Strict workbook whose calculation
// chain excelize writes anew, a cell holding the name of the other form, and
// a Transitional workbook that only mentions Strict.
func TestSave_StrictOnlyInNames(t *testing.T) {
	strict := strings.NewReplacer(transitionalMain, strictMain, transitionalRels, strictRels)
	for name, change := range map[string]func(string) string{
		"Strict": func(s string) string {
			return strings.ReplaceAll(strict.Replace(s), "TEXT", ` xmlns="`+transitionalMain+`"`)
		},
		"Strict in a comment": func(s string) string {
			return strings.ReplaceAll(strings.Replace(s, "</workbook>", "<!-- "+strictMain+" --></workbook>", 1), "TEXT", transitionalMain)
		},
	} {
		t.Run(name, func(t *testing.T) {
			src := buildWorkbook(t, func(xf *excelize.File) {
				set(t, xf, "A1", "TEXT")
				set(t, xf, "A2", "other")
				for _, c := range []string{"B1", "B2"} {
					if err := xf.SetCellFormula("Sheet1", c, "=1+1"); err != nil {
						t.Fatal(err)
					}
				}
			})
			path := t.TempDir() + "/strict.xlsx"
			rewriteArchive(t, src, path, change)
			addCalcChain(t, path, strings.Contains(partOf(t, path, "xl/_rels/workbook.xml.rels"), strictRels))
			wb, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			ov := edits.New()
			ov.Set(0, 1, "edited")
			saved := saveTo(t, wb, ov)
			main := partRoot(t, saved, "xl/workbook.xml")
			for _, part := range []string{"xl/calcChain.xml", "xl/sharedStrings.xml", "xl/worksheets/sheet1.xml"} {
				if got := partRoot(t, saved, part); got != main {
					t.Errorf("%s is in %q, the workbook in %q", part, got, main)
				}
			}
			if was, is := shown(t, path), shown(t, saved); was[0][0] != is[0][0] || !strings.Contains(is[0][0], transitionalMain) {
				t.Errorf("A1 was %q, is %q", was[0][0], is[0][0])
			}
			// Opening it again hides a changed text: excelize reads either
			// name as the Transitional one.
			if sst := partOf(t, saved, "xl/sharedStrings.xml"); !strings.Contains(strings.SplitN(sst, "<si>", 2)[1], transitionalMain) {
				t.Errorf("shared strings = %s", sst)
			}
			if rels := partOf(t, saved, "xl/_rels/workbook.xml.rels"); strings.Contains(rels, strictRels) != (main == strictMain) || strings.Contains(rels, transitionalRels) == (main == strictMain) {
				t.Errorf("relationships = %s", rels)
			}
		})
	}
}

// partRoot is the namespace of a part's first element.
func partRoot(t *testing.T, path, name string) string {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(partOf(t, path, name)))
	for {
		tok, err := d.Token()
		if err != nil {
			t.Fatal(err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name.Space
		}
	}
}

// addCalcChain adds the list of formula cells Excel writes, for B1 and B2,
// to the workbook at path.
func addCalcChain(t *testing.T, path string, strict bool) {
	t.Helper()
	main, rels := transitionalMain, transitionalRels
	if strict {
		main, rels = strictMain, strictRels
	}
	chain := `<calcChain xmlns="` + main + `"><c r="B1" i="1"/><c r="B2" i="1"/></calcChain>`
	out := path + ".new"
	rewriteArchive(t, path, out, strings.NewReplacer(
		"docProps/app.xml", "xl/calcChain.xml", // in place of a part no save needs
	).Replace)
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range zr.File {
		text := partOf(t, out, e.Name)
		switch e.Name {
		case "xl/calcChain.xml":
			text = chain
		case "xl/_rels/workbook.xml.rels":
			text = strings.Replace(text, "</Relationships>", `<Relationship Id="rId99" Type="`+rels+`/calcChain" Target="calcChain.xml"/></Relationships>`, 1)
		}
		w, err := zw.Create(e.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(zw.Close(), os.WriteFile(path, buf.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// TestSave_ASheetWithoutSheetData covers a sheet with no place for cells,
// which the format requires but excelize adds.
func TestSave_ASheetWithoutSheetData(t *testing.T) {
	path := keepBook(t, func(s string) string {
		if strings.Contains(s, protectedSheet) {
			return sheetDataXML.ReplaceAllString(s, "")
		}
		return s
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(0, 0, "edited")
	if got := shown(t, saveTo(t, wb, ov)); got[0][0] != "edited" {
		t.Errorf("reopened as %q", got)
	}
}

// TestWriteKeeping_FailsWithAPart covers a part that can't be written:
// excelize loses the error, and the file would be without the part.
func TestWriteKeeping_FailsWithAPart(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	broken := errors.New("broken")
	var out bytes.Buffer
	err := writeKeeping(&out, xf, &keepingWriter{parts: map[string]keptPart{
		"xl/styles.xml": func(io.Writer, []byte) error { return broken },
	}})
	if !errors.Is(err, broken) || out.Len() != 0 {
		t.Errorf("err = %v, %d bytes written", err, out.Len())
	}
}

// TestSave_AnEmptySheetData covers a sheet with no cell, which has no end
// tag to look for.
func TestSave_AnEmptySheetData(t *testing.T) {
	path := keepBook(t, func(s string) string {
		if strings.Contains(s, protectedSheet) {
			return sheetDataXML.ReplaceAllString(s, `<sheetData />`)
		}
		return s
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	ov := edits.New()
	ov.Set(1, 1, "edited")
	saved := saveTo(t, wb, ov)
	if got := partOf(t, saved, "xl/worksheets/sheet1.xml"); !strings.Contains(got, `</sheetData>`+sheetRest) {
		t.Errorf("Sheet1 = %s", got)
	}
	if got := shown(t, saved); got[1][1] != "edited" {
		t.Errorf("reopened as %q", got)
	}
}
