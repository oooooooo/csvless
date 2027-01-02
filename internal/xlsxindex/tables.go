package xlsxindex

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// worksheets are the names of the sheets with cells, in workbook order. Of
// the other kinds, a chart sheet above all, there is nothing to show, and
// excelize reads none.
func worksheets(xf *excelize.File, src source) ([]string, error) {
	zr, err := src.archive()
	if err != nil {
		return nil, err
	}
	dir, file := path.Split(bookPart(zr))
	rels, err := readRels(zr, path.Join(dir, "_rels", file+".rels"))
	if err != nil {
		return xf.GetSheetList(), nil // excelize reads some such all the same
	}
	return slices.DeleteFunc(xf.GetSheetList(), func(name string) bool {
		part, err := sheetPart(zr, name)
		return err == nil && slices.ContainsFunc(rels, func(r relationship) bool {
			kind := strings.ToLower(path.Base(r.Type))
			return r.part(dir) == part && strings.HasSuffix(kind, "sheet") && kind != "worksheet"
		})
	}), nil
}

// headerEdit is an edited cell that heads a column of a table.
type headerEdit struct {
	sheet int
	at    gridCell
}

// renameColumns is the XML of each table, by part, one of whose columns is
// headed by a cell of cells, with the cell's new text as the column's name.
// Excel takes a file where they differ for a broken one. heads are those
// cells, which must be written as texts, a number too. An edit that no name
// can be made of fails with an *UnsavableTextError, and so does one of a
// name that a formula uses: that would need to change as well.
func (wb *Workbook) renameColumns(cells []cellEdit, headerRows int) (tables map[string][]byte, heads map[headerEdit]bool, err error) {
	if len(cells) == 0 {
		return nil, nil, nil
	}
	values := map[int]map[gridCell]string{}
	for _, c := range cells { // in order: the last one of a cell counts
		if values[c.cell.Sheet] == nil {
			values[c.cell.Sheet] = map[gridCell]string{}
		}
		values[c.cell.Sheet][gridCell{c.cell.Col + 1, c.cell.Row + headerRows + 1}] = c.value
	}
	zr, err := wb.src.archive()
	if err != nil {
		return nil, nil, err
	}
	tables, heads = map[string][]byte{}, map[headerEdit]bool{}
	for sheet, edited := range values {
		part, err := sheetPart(zr, wb.names[sheet])
		if err != nil {
			return nil, nil, err
		}
		dir, file := path.Split(part)
		rels, err := readRels(zr, path.Join(dir, "_rels", file+".rels"))
		if err != nil {
			continue // most sheets have none
		}
		for _, r := range rels {
			if !strings.HasSuffix(r.Type, "/table") {
				continue
			}
			data, err := readPart(zr, r.part(dir))
			if err != nil {
				continue // nor can Excel read it
			}
			data, at, err := renameColumnsIn(data, edited)
			for _, c := range at {
				heads[headerEdit{sheet, c.at}] = true
				if err == nil && c.was != "" && wb.namedInFormula(zr, c.was, values) {
					err = &badHeader{c.at, ` heads a table column a formula names`}
				}
			}
			var bad *badHeader
			if errors.As(err, &bad) {
				return nil, nil, &UnsavableTextError{Sheet: sheet, Ref: bad.at.String(), Why: bad.why}
			}
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", r.part(dir), err)
			}
			if len(at) > 0 {
				tables[r.part(dir)] = data
			}
		}
	}
	return tables, heads, nil
}

// badHeader is a header cell edited to what no column can be named.
type badHeader struct {
	at  gridCell
	why string
}

func (b *badHeader) Error() string { return b.at.String() + b.why }

// renamed is a column's header cell edited, and the name the column had, or
// "" if it keeps it.
type renamed struct {
	at  gridCell
	was string
}

var columnName = regexp.MustCompile(`(\sname\s*=\s*)("[^"]*"|'[^']*')`)

// longestColumnName is how long a table column's name can be in Excel.
const longestColumnName = 255

// renameColumnsIn is a table's XML, data, with the names that edited gives the
// columns headed by its cells.
func renameColumnsIn(data []byte, edited map[gridCell]string) ([]byte, []renamed, error) {
	data, err := toUTF8(data)
	if err != nil {
		return nil, nil, err
	}
	var header cellRange
	var at []renamed
	var changes []change
	names := map[string]int{}
	col := 0
	d := newDecoder(bytes.NewReader(data))
	for {
		start := int(d.InputOffset())
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		se, ok := tok.(xml.StartElement)
		switch {
		case !ok:
			continue
		case se.Name.Local == "table":
			if header, ok = parseRange(attr(se, "ref")); !ok || attr(se, "headerRowCount") == "0" {
				return data, nil, nil
			}
			continue
		case se.Name.Local != "tableColumn":
			continue
		}
		cell := gridCell{header.c1 + col, header.r1}
		col++
		name := attr(se, "name")
		switch value, ok := edited[cell]; {
		case ok && value == unescapeName(name):
			at = append(at, renamed{at: cell})
		case ok:
			at = append(at, renamed{cell, unescapeName(name)})
			if value == "" || strings.HasPrefix(value, "=") || utf8.RuneCountInString(value) > longestColumnName {
				return nil, at, &badHeader{cell, fmt.Sprintf(" heads a table column: it needs a text of 1 to %d characters", longestColumnName)}
			}
			tag := data[start:d.InputOffset()]
			m := columnName.FindSubmatchIndex(tag)
			if m == nil {
				return nil, at, errors.New("a column without a name")
			}
			name = escapeName(value)
			changes = append(changes, change{start + m[4], start + m[5], `"` + escapeXML(name) + `"`})
		}
		names[strings.ToLower(name)]++
	}
	for _, c := range at {
		if names[strings.ToLower(escapeName(edited[c.at]))] > 1 {
			return nil, at, &badHeader{c.at, " heads a table column: another one has that name"}
		}
	}
	var out bytes.Buffer
	if err := writeChanged(&out, data, changes); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), at, nil
}

var lineBreakNames = strings.NewReplacer("\n", "_x000a_", "\r", "_x000d_", "\t", "_x0009_")
var lineBreaksNamed = strings.NewReplacer("_x000a_", "\n", "_x000A_", "\n", "_x000d_", "\r", "_x000D_", "\r", "_x0009_", "\t")

// escapeName is s as the name of a column: as the text of a cell, with its
// line breaks escaped too, as Excel does it.
func escapeName(s string) string   { return lineBreakNames.Replace(escapeText(s)) }
func unescapeName(s string) string { return lineBreaksNamed.Replace(s) }

// namedInFormula reports whether a formula may name the table column name,
// as in Table1[name] or [@name], with the edits in values, by sheet, made:
// whether that is in one of them or anywhere else in the workbook.
func (wb *Workbook) namedInFormula(zr *zip.Reader, name string, values map[int]map[gridCell]string) bool {
	// Escaped as any of the programs that write one may: for the formula
	// with a quote before it, and for XML.
	const quote = "(?:'|&apos;|&#39;)"
	forms := map[rune]string{'&': "(?:&amp;|&#38;)", '<': "(?:&lt;|&#60;)", '>': "(?:>|&gt;|&#62;)", '"': `(?:"|&quot;|&#34;)`, '\'': quote + quote}
	var pattern strings.Builder
	for _, r := range name {
		if strings.ContainsRune("[]#@", r) {
			pattern.WriteString(quote + "?")
		}
		if form := forms[r]; form != "" {
			pattern.WriteString(form)
		} else {
			pattern.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	used, err := regexp.Compile(`(?i)\[@?` + pattern.String() + `\]`)
	if err != nil {
		return true
	}
	sheets := map[string]map[gridCell]string{}
	for sheet, edited := range values {
		for _, value := range edited {
			if strings.HasPrefix(value, "=") && used.MatchString(value) {
				return true
			}
		}
		if part, err := sheetPart(zr, wb.names[sheet]); err == nil {
			sheets[partKey(part)] = edited
		}
	}
	for _, f := range zr.File {
		key := partKey(f.Name)
		if !strings.HasSuffix(key, ".xml") || strings.HasSuffix(key, "sharedstrings.xml") {
			continue
		}
		data, err := readPart(zr, f.Name)
		if err == nil {
			data, err = toUTF8(data)
		}
		if err == nil && used.Match(data) && used.Match(withoutCells(data, sheets[key])) {
			return true
		}
	}
	return false
}

// withoutCells is a sheet's XML without the cells in edited, whose formulas
// a save takes away. Those with a shared formula stay: it goes on in the
// other cells.
func withoutCells(data []byte, edited map[gridCell]string) []byte {
	if len(edited) == 0 {
		return data
	}
	data = tidied(data)
	var changes []change
	s := tagScanner{data: data}
	for c, ok := s.next(); ok; c, ok = s.next() {
		if !c.opens || localName(c.name) != "c" {
			continue
		}
		at, _ := quickAttr(data[c.start:c.end], "r")
		ref := parseRef(at)
		end, ok := s.end(c)
		if _, is := edited[gridCell{ref.col, ref.row}]; is && ok && !bytes.Contains(data[c.start:end.end], []byte("shared")) {
			changes = append(changes, change{c.start, end.end, ""})
		}
	}
	return changed(data, changes)
}
