package xlsxindex

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// prepareForEdits readies xf, just opened from wb's source, for cells.
//
// A formula's stored result may be from before the edits, so every formula
// of the workbook loses it, as in a file openpyxl writes: finding only the
// formulas an edit reaches would take knowing what each of Excel's
// functions reads, and one missed would show a wrong value. Shared
// formulas become one per cell: overwriting the first cell of one makes
// excelize remove the formula from the others, and it gets the text of the
// others wrong when it calculates them.
//
// It must run before anything reads the sheets from xf, which takes the new
// XML only until then. A sheet no edit is on is not read by excelize at
// all, so the rest of its XML is saved as it is. Those in sheets, by index,
// get that XML there too, and are read by excelize without their merged
// ranges: cells are where they are to be written.
func (wb *Workbook) prepareForEdits(xf *excelize.File, cells []cellEdit, headerRows int, sheets map[int][]byte) error {
	if len(cells) == 0 {
		return nil
	}
	edited := map[int][]gridCell{}
	for _, e := range cells {
		edited[e.cell.Sheet] = append(edited[e.cell.Sheet], gridCell{e.cell.Col + 1, e.cell.Row + headerRows + 1})
	}
	for i, name := range wb.names {
		if err := wb.prepareSheet(xf, i, edited[i], sheets); err != nil {
			var syntax *xml.SyntaxError
			if edited[i] == nil && (errors.As(err, &syntax) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNoPart)) {
				continue // no program can read this sheet; saved as it is
			}
			return fmt.Errorf("sheet %q: %w", name, err)
		}
	}
	return nil
}

func (wb *Workbook) prepareSheet(xf *excelize.File, sheetIdx int, edited []gridCell, sheets map[int][]byte) error {
	data, part, err := wb.sheetXML(sheetIdx, "<f", ":f")
	if err != nil {
		return err
	}
	whole := sheets[sheetIdx]
	if data == nil {
		if whole == nil {
			return nil
		}
		zr, err := wb.src.archive()
		if err != nil {
			return err
		}
		if part, err = sheetPart(zr, wb.names[sheetIdx]); err != nil {
			return err
		}
		xf.Pkg.Store(part, withReferences(withoutMerges(whole)))
		return nil
	}
	sf, err := readSharedFormulas(data)
	if err != nil {
		return err
	}
	sf.sheets = wb.names
	formulas, err := sf.unshare(edited)
	if err != nil {
		return err
	}
	if data, err = dropResults(data, sf, formulas, edited); err != nil {
		return err
	}
	if whole != nil {
		sheets[sheetIdx] = data
		data = withReferences(withoutMerges(data))
	}
	xf.Pkg.Store(part, data)
	if edited == nil {
		return nil
	}
	// Had xf not taken the new XML, the edit would lose formulas without a
	// word.
	for c, want := range formulas {
		if got, err := xf.GetCellFormula(wb.names[sheetIdx], c.String()); err != nil || got != want {
			return fmt.Errorf("can't keep the formula of %s: read back %q, %v", c, got, err)
		}
		break
	}
	return nil
}

// sheetXML is sheet index sheetIdx's XML from the workbook as opened, in
// UTF-8, and its name in the archive. data is nil when it holds none of
// words: looking for them costs far less than reading the XML.
func (wb *Workbook) sheetXML(sheetIdx int, words ...string) (data []byte, part string, err error) {
	zr, err := wb.src.archive()
	if err != nil {
		return nil, "", err
	}
	if part, err = sheetPart(zr, wb.names[sheetIdx]); err != nil {
		return nil, "", err
	}
	f, err := zr.Open(part)
	if err != nil {
		return nil, "", err
	}
	// UTF-16 starts with one of two marks, neither of which can be in UTF-8.
	found, err := containsAny(f, append(words, utf16LE, utf16BE)...)
	_ = f.Close()
	if err != nil || !found {
		return nil, "", err
	}
	if f, err = zr.Open(part); err != nil {
		return nil, "", err
	}
	data, err = io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, "", err
	}
	data, err = toUTF8(data)
	return data, part, err
}

// resultAttrs finds a cell's attributes one by one, to take out those that
// describe its value: its type (t) and value metadata (vm).
var resultAttrs = regexp.MustCompile(`\s+([^\s=]+)\s*=\s*(?:"[^"]*"|'[^']*')`)

// dropResults returns a sheet's XML, data, without the results of its
// formulas, and with formulas in place of the shared ones. The results are
// also in cells that have no formula: those an array formula or a data
// table fills. Of these, one in edited keeps its own, which tells what the
// edit is saved as (see cellStyle and holdsText) and then goes with it.
func dropResults(data []byte, sf *sharedFormulas, formulas map[gridCell]string, edited []gridCell) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(data) + len(data)/8)
	var last int64
	replace := func(start, end int64, text string) {
		out.Write(data[last:start])
		out.WriteString(text)
		last = end
	}

	type span struct {
		start, end int64
		text       string
	}
	var (
		tag        span   // the cell's start tag
		changes    []span // within the cell, in order
		hasFormula bool
		filled     []cellRange // by formulas of cells before this one
	)
	s := newSheetScanner(data)
	for {
		tok, err := s.next()
		if err == io.EOF {
			out.Write(data[last:])
			return out.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
		if _, ok := tok.(xml.EndElement); ok {
			if s.place != cellPlace {
				continue
			}
			if hasFormula || slices.ContainsFunc(filled, s.at.in) && !slices.Contains(edited, s.at) {
				replace(tag.start, tag.end, tag.text)
				for _, c := range changes {
					replace(c.start, c.end, c.text)
				}
			}
			continue
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch s.place {
		case rowPlace:
			filled = slices.DeleteFunc(filled, func(r cellRange) bool { return r.r2 < s.at.row })
		case cellPlace:
			tag = span{start: s.start, end: s.d.InputOffset()}
			tag.text = resultAttrs.ReplaceAllStringFunc(string(data[tag.start:tag.end]), func(a string) string {
				name, _, _ := strings.Cut(strings.TrimSpace(a), "=")
				if name = strings.TrimSpace(name); name == "t" || name == "vm" {
					return ""
				}
				return a
			})
			changes, hasFormula = changes[:0], false
		case formulaPlace:
			text, err := s.text(&se)
			if err != nil {
				return nil, err
			}
			kind := attr(se, "t")
			// Without a text there is nothing to calculate the result from.
			hasFormula = text != "" || kind == "shared" || kind == "array" || kind == "dataTable"
			if r, ok := parseRange(attr(se, "ref")); ok && (kind == "array" || kind == "dataTable") && (r.c1 != r.c2 || r.r1 != r.r2) {
				filled = append(filled, r)
			}
			if f, ok := formulas[s.at]; ok && sf.members[s.at].start == s.start {
				m := sf.members[s.at]
				changes = append(changes, span{s.start, s.d.InputOffset(), m.open + escapeXML(f) + "</" + m.name + ">"})
			}
		case cellPlace + "/v", cellPlace + "/is":
			if err := s.skip(); err != nil {
				return nil, err
			}
			changes = append(changes, span{start: s.start, end: s.d.InputOffset()})
		}
	}
}

// lacksResults reports whether any cell of sheet index i holds a formula but
// no result, which excelize doesn't tell from an empty text. That one is an
// empty <v> in a cell of type str. Without the type, as openpyxl and
// XlsxWriter write it, or without a <v>, as excelize does, there is no
// result.
func (wb *Workbook) lacksResults(i int) (bool, error) {
	data, _, err := wb.sheetXML(i, "<f", ":f")
	if err != nil || data == nil {
		return false, err
	}
	var hasFormula, hasResult, isText bool
	s := newSheetScanner(data)
	for {
		tok, err := s.next()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if _, ok := tok.(xml.EndElement); ok {
			if s.place == cellPlace && hasFormula && !hasResult {
				return true, nil
			}
			continue
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch s.place {
		case cellPlace:
			hasFormula, hasResult, isText = false, false, attr(se, "t") == "str"
		case formulaPlace:
			hasFormula = true
			err = s.skip()
		case cellPlace + "/v":
			var text string
			text, err = s.text(&se)
			hasResult = hasResult || isText || text != ""
		case cellPlace + "/is":
			hasResult = true
			err = s.skip()
		}
		if err != nil {
			return false, err
		}
	}
}

func (c gridCell) in(r cellRange) bool {
	return c.col >= r.c1 && c.col <= r.c2 && c.row >= r.r1 && c.row <= r.r2
}

// parseRange reads a range such as A1:B2, or A1 alone.
func parseRange(s string) (cellRange, bool) {
	first, last, isRange := strings.Cut(s, ":")
	if !isRange {
		last = first
	}
	a, z := parseRef(first), parseRef(last)
	return cellRange{min(a.col, z.col), min(a.row, z.row), max(a.col, z.col), max(a.row, z.row)},
		a.kind == cellRef && z.kind == cellRef
}

const (
	rowPlace     = "worksheet/sheetData/row"
	cellPlace    = rowPlace + "/c"
	formulaPlace = cellPlace + "/f"
)

// sheetScanner reads a sheet's XML token by token, and knows the cell each
// is in.
type sheetScanner struct {
	d     *xml.Decoder
	start int64    // where the last token starts
	place string   // the elements the last token is in, itself included
	at    gridCell // a cell may leave its reference out, meaning "the next"
	path  []string // the open elements; "" for one of another namespace
	space string   // the sheet's own namespace
}

func newSheetScanner(data []byte) *sheetScanner {
	return &sheetScanner{d: xml.NewDecoder(bytes.NewReader(data))}
}

// next returns the next token, and io.EOF after the sheet's last element.
func (s *sheetScanner) next() (xml.Token, error) {
	if s.path != nil && len(s.path) == 0 {
		return nil, io.EOF // excelize does not read what follows either
	}
	s.start = s.d.InputOffset()
	tok, err := s.d.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case xml.EndElement:
		s.place = strings.Join(s.path, "/")
		s.path = s.path[:len(s.path)-1]
	case xml.StartElement:
		if len(s.path) == 0 {
			s.space = t.Name.Space
		}
		name := t.Name.Local
		if t.Name.Space != s.space {
			name = ""
		}
		s.path = append(s.path, name)
		// The whole path, as an extension may hold elements of these names.
		s.place = strings.Join(s.path, "/")
		switch s.place {
		case rowPlace:
			s.at = gridCell{0, s.at.row + 1}
			if n, err := strconv.Atoi(attr(t, "r")); err == nil && n > 0 {
				s.at.row = n
			}
		case cellPlace:
			s.at.col++
			if r := parseRef(attr(t, "r")); r.kind == cellRef {
				s.at = gridCell{r.col, r.row}
			}
		}
	}
	return tok, nil
}

// text reads the element se, which next just returned, to its end.
func (s *sheetScanner) text(se *xml.StartElement) (text string, err error) {
	err = s.decode(&text, se)
	return text, err
}

func (s *sheetScanner) decode(v any, se *xml.StartElement) error {
	s.path = s.path[:len(s.path)-1]
	return s.d.DecodeElement(v, se)
}

// skip reads to the end of the element next just returned.
func (s *sheetScanner) skip() error {
	s.path = s.path[:len(s.path)-1]
	return s.d.Skip()
}
