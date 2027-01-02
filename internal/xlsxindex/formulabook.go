package xlsxindex

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
)

// formulaBook is a workbook's cells and what its formulas read, taken from
// the XML: excelize shows neither a formula's stored result apart from the
// formula, nor the cells an array formula or a data table fills. It holds
// every sheet's XML, but is read only once a cell has been edited, or for
// formulas without results.
type formulaBook struct {
	names    bookNames
	sheets   []*bookSheet
	formulas []bookFormula
	index    *rangeIndex // of formulas
	errors   []errorCell
	strings  []cellKind // of the strings the sheets share
}

type errorCell struct {
	at    bookPlace
	value string
}

type bookSheet struct {
	unreadable bool   // it holds nothing else then
	part       string // its name in the archive
	data       []byte // its XML, in UTF-8
	root       xml.StartElement
	cells      []bookCell // by row, then column
	// anchors are the merged ranges, to find the one a cell is in.
	anchors []cellRange
	// rowStyles and colStyles are for cells without a style of their own.
	rowStyles map[int]string
	colStyles []colStyle
}

type colStyle struct {
	first, last int
	style       string
}

// bookCell is where a cell is in its sheet's XML.
type bookCell struct {
	at         gridCell
	start, end int // the element
	// f1 and f2 are where its formula starts and ends, 0 without one.
	f1, f2  int
	style   string
	named   bool // the element says which cell it is
	kind    cellKind
	formula int32 // its number in formulaBook.formulas, -1 without one
}

type bookFormula struct {
	sheet int
	at    gridCell
	text  string // without the leading "="
	reads formulaReads
	// fills are the cells that hold results of an array formula or a data
	// table, the first included; nil for any other formula.
	fills []gridCell
	out   cellRange
	// stored says the file holds its result. An empty one doesn't count:
	// excelize can't tell an empty text from an empty cell.
	stored bool
	// missing says it holds none, not even an empty text (see
	// lacksResults).
	missing bool
}

// readFormulaBook reads wb's source as it is now. It gives up with
// errStopped once stop reports true.
func (wb *Workbook) readFormulaBook(stop func() bool) (*formulaBook, error) {
	zr, err := wb.src.archive()
	if err != nil {
		return nil, err
	}
	b := &formulaBook{sheets: make([]*bookSheet, len(wb.names))}
	if err := b.readNames(zr, wb.names); err != nil {
		return nil, err
	}
	if b.strings, err = readStringKinds(zr, stop); err != nil {
		return nil, err
	}
	for i := range wb.names {
		if stop() {
			return nil, errStopped
		}
		formulas, errs := len(b.formulas), len(b.errors)
		err := b.readSheet(wb, zr, i, stop)
		var syntax *xml.SyntaxError
		if errors.As(err, &syntax) || errors.As(err, new(charsetError)) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNoPart) {
			// Neither can excelize read this sheet.
			b.sheets[i], b.formulas, b.errors = &bookSheet{unreadable: true}, b.formulas[:formulas], b.errors[:errs]
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	for i := range b.formulas {
		f := &b.formulas[i]
		if f.fills == nil {
			f.reads = b.names.reads(f.text, f.sheet, f.at)
			f.reads.unsupported = f.reads.unsupported || slices.ContainsFunc(f.reads.ranges, func(r sheetRange) bool { return b.sheets[r.sheet].unreadable })
			continue
		}
		// excelize calculates no array formula right that needs to be one.
		if f.text == dataTableText {
			// The formulas a data table runs are beside it, on its top
			// and left; so are the values it runs them for.
			r := f.out
			r.c1, r.r1 = max(r.c1-1, 1), max(r.r1-1, 1)
			f.reads.ranges = []sheetRange{{f.sheet, r}}
		} else {
			f.reads = b.names.reads(f.text, f.sheet, f.at)
		}
		f.reads.unsupported = true
	}
	b.index = newRangeIndex(len(b.formulas), func(i int) []sheetRange { return b.formulas[i].reads.ranges })
	return b, nil
}

// dataTableText is shown for a data table's formula, as Excel shows it but
// for the cells it names.
const dataTableText = "TABLE()"

func (b *formulaBook) readNames(zr *zip.Reader, sheets []string) error {
	b.names = bookNames{sheets: sheets, defined: map[string][]definedName{}, tables: map[string]sheetRange{}}
	part := bookPart(zr)
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
		Names []struct {
			Name  string `xml:"name,attr"`
			Sheet *int   `xml:"localSheetId,attr"`
			Text  string `xml:",chardata"`
		} `xml:"definedNames>definedName"`
	}
	if err := decodePart(zr, part, &book); err != nil {
		return err
	}
	for _, n := range book.Names {
		d := definedName{-1, n.Text}
		if n.Sheet != nil {
			// It counts chart sheets, too.
			if *n.Sheet < 0 || *n.Sheet >= len(book.Sheets) {
				continue
			}
			if d.sheet = slices.Index(sheets, book.Sheets[*n.Sheet].Name); d.sheet < 0 {
				continue
			}
		}
		key := strings.ToLower(n.Name)
		b.names.defined[key] = append(b.names.defined[key], d)
	}
	return nil
}

// readTables records the tables of sheet index i, whose XML is in part.
func (b *formulaBook) readTables(zr *zip.Reader, i int, part string) {
	dir, file := path.Split(part)
	rels, err := readRels(zr, path.Join(dir, "_rels", file+".rels"))
	if err != nil {
		return // most sheets have none
	}
	for _, r := range rels {
		if !strings.HasSuffix(r.Type, "/table") {
			continue
		}
		var table struct {
			Name string `xml:"displayName,attr"`
			Ref  string `xml:"ref,attr"`
		}
		if decodePart(zr, r.part(dir), &table) != nil {
			continue // a formula that names it reads what can't be told
		}
		if cells, ok := parseRange(table.Ref); ok {
			b.names.tables[strings.ToLower(table.Name)] = sheetRange{i, cells}
		}
	}
}

func (b *formulaBook) readSheet(wb *Workbook, zr *zip.Reader, i int, stop func() bool) error {
	data, part, err := wb.sheetXML(i, "<")
	if err != nil {
		return err
	}
	sf, err := readSharedFormulas(data)
	if err != nil {
		return err
	}
	sf.sheets = wb.names
	b.readTables(zr, i, part)
	sh := &bookSheet{part: part, data: data, anchors: sf.merges, rowStyles: map[int]string{}}
	b.sheets[i] = sh

	var filling []int32 // the formulas that fill cells in this row or below
	s := newSheetScanner(data)
	var c bookCell
	kind := "" // the cell's t
	for n := 0; ; n++ {
		if n%4096 == 0 && stop() {
			return errStopped
		}
		tok, err := s.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if _, ok := tok.(xml.EndElement); ok {
			if s.place != cellPlace {
				continue
			}
			c.end = int(s.d.InputOffset())
			for _, f := range filling {
				if c.formula < 0 && s.at.in(b.formulas[f].out) {
					c.formula = f
					b.formulas[f].fills = append(b.formulas[f].fills, c.at)
				}
			}
			sh.cells = append(sh.cells, c)
			continue
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch s.place {
		case "worksheet":
			sh.root = se.Copy()
		case "worksheet/cols/col":
			first, _ := strconv.Atoi(attr(se, "min"))
			last, _ := strconv.Atoi(attr(se, "max"))
			if style := attr(se, "style"); style != "" {
				sh.colStyles = append(sh.colStyles, colStyle{first, last, style})
			}
		case rowPlace:
			if style := attr(se, "s"); style != "" {
				sh.rowStyles[s.at.row] = style
			}
			filling = slices.DeleteFunc(filling, func(f int32) bool { return b.formulas[f].out.r2 < s.at.row })
		case cellPlace:
			c = bookCell{at: s.at, start: int(s.start), formula: -1, style: attr(se, "s"), named: attr(se, "r") != ""}
			kind = attr(se, "t")
		case formulaPlace:
			text, err := s.text(&se)
			if err != nil {
				return err
			}
			c.f1, c.f2 = int(s.start), int(s.d.InputOffset())
			f := bookFormula{sheet: i, at: s.at, text: strings.TrimPrefix(text, "="), out: cellAt(s.at)}
			kind := attr(se, "t")
			if _, shared := sf.members[s.at]; shared {
				// One that can't be read keeps no text, which reads what
				// can't be told.
				f.text, _, _ = sf.formula(s.at)
			} else if kind == "array" || kind == "dataTable" {
				if kind == "dataTable" {
					f.text = dataTableText
				}
				if r, ok := parseRange(attr(se, "ref")); ok {
					f.out = r
				}
				f.fills = []gridCell{s.at}
				if f.out != cellAt(s.at) {
					filling = append(filling, int32(len(b.formulas)))
				}
			} else if f.text == "" {
				continue // nothing to calculate it from
			}
			c.formula = int32(len(b.formulas))
			f.missing = true
			b.formulas = append(b.formulas, f)
		case cellPlace + "/v":
			text, err := s.text(&se)
			if err != nil {
				return err
			}
			if c.formula >= 0 {
				b.formulas[c.formula].stored = text != ""
				if text != "" || kind == "str" {
					b.formulas[c.formula].missing = false
				}
			}
			c.kind = valueCell
			switch kind {
			case "s":
				c.kind = textCell
				if n, err := strconv.Atoi(text); err == nil && n >= 0 && n < len(b.strings) {
					c.kind = b.strings[n]
				}
			case "b":
				c.kind = booleanCell
			case "str":
				c.kind = kindOfText(text)
			case "e":
				b.errors = append(b.errors, errorCell{bookPlace{i, c.at}, text})
			default:
				c.kind = blankCell
				if text != "" {
					c.kind = kindOfNumber(text)
				}
			}
		case cellPlace + "/is":
			var text sharedString
			if err := s.decode(&text, &se); err != nil {
				return err
			}
			c.kind = kindOfText(text.String())
			if c.formula >= 0 {
				b.formulas[c.formula].missing = false
			}
		}
	}
	slices.SortStableFunc(sh.cells, func(a, z bookCell) int { return compareCells(a.at, z.at) })
	return nil
}

// styleOf is the number of the style the cell at at shows with, 0 for none,
// looked up as excelize does.
func (sh *bookSheet) styleOf(at gridCell) int {
	styles := []string{"", sh.rowStyles[at.row]}
	if c := sh.cell(at); c != nil {
		styles[0] = c.style
	}
	for _, c := range sh.colStyles {
		if c.first <= at.col && at.col <= c.last {
			styles = append(styles, c.style)
		}
	}
	for _, s := range styles {
		if id, _ := strconv.Atoi(s); id != 0 {
			return id
		}
	}
	return 0
}

// target is the cell a save writes an edit of at to: a merged range's
// cells are all its first one.
func (sh *bookSheet) target(at gridCell) gridCell {
	for _, m := range sh.anchors {
		if at.in(m) {
			return gridCell{m.c1, m.r1}
		}
	}
	return at
}
