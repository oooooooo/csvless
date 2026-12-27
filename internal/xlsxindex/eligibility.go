package xlsxindex

import (
	"archive/zip"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"

	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html/charset"
)

// sheetEligibility says which cells of one sheet a preview may write to
// directly, on a workbook that already holds earlier edits, and still
// calculate exactly what a fresh copy with every edit would (see
// Previewer). It is read from the sheet's original XML because excelize's
// own getters hide what decides it: whether a cell belongs to a shared
// formula, an array formula or a merged range, and metadata such as
// error types and cm/vm. Writing over such a cell changes state other
// cells share, or leaves behind state a fresh copy would not have.
//
// It is conservative: anything it does not recognise makes a cell, or
// with unknown set the whole sheet, not ordinary, which only costs a
// rebuild.
type sheetEligibility struct {
	unknown bool
	cells   map[[2]int]bool // not ordinary: col, row (1-based)
	ranges  []cellRange     // every cell inside is not ordinary
}

type cellRange struct{ c1, r1, c2, r2 int }

// ordinary reports whether a direct write to column col, row row
// (1-based) is known to match a fresh rebuild.
func (e *sheetEligibility) ordinary(col, row int) bool {
	if e.unknown || e.cells[[2]int{col, row}] {
		return false
	}
	for _, r := range e.ranges {
		if col >= r.c1 && col <= r.c2 && row >= r.r1 && row <= r.r2 {
			return false
		}
	}
	return true
}

// sheetEligibility reads sheet index sheetIdx's original XML (see
// sheetEligibility), giving up with errStopped once stop, when not nil,
// reports true. Any other error means the workbook's parts could not be
// found or read; a sheet that reads but is not understood comes back
// with unknown set instead.
func (wb *Workbook) sheetEligibility(sheetIdx int, stop func() bool) (*sheetEligibility, error) {
	zr, err := wb.src.archive()
	if err != nil {
		return nil, err
	}
	part, err := sheetPart(zr, wb.names[sheetIdx])
	if err != nil {
		return nil, err
	}
	f, err := zr.Open(part)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	e := &sheetEligibility{cells: map[[2]int]bool{}}
	if err := e.read(f, stop); err != nil {
		var syntax *xml.SyntaxError
		if errors.As(err, &syntax) || errors.Is(err, errUnknownSheet) {
			return &sheetEligibility{unknown: true}, nil
		}
		return nil, err
	}
	return e, nil
}

var errNoPart = errors.New("the workbook has no part for this sheet")

// sheetPart finds the zip entry holding the sheet named name, through the
// workbook's relationships: sheet parts need not be numbered in sheet
// order.
func sheetPart(zr *zip.Reader, name string) (string, error) {
	bookPart := "xl/workbook.xml"
	if rels, err := readRels(zr, "_rels/.rels"); err == nil {
		for _, r := range rels {
			if r.Type == transitionalRels+"/officeDocument" || r.Type == strictRels+"/officeDocument" {
				bookPart = r.part("")
				break
			}
		}
	}
	var book struct {
		Sheets []struct {
			Name     string `xml:"name,attr"`
			ID       string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
			StrictID string `xml:"http://purl.oclc.org/ooxml/officeDocument/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := decodePart(zr, bookPart, &book); err != nil {
		return "", err
	}
	dir, file := path.Split(bookPart)
	rels, err := readRels(zr, path.Join(dir, "_rels", file+".rels"))
	if err != nil {
		return "", err
	}
	for _, s := range book.Sheets {
		if s.Name != name {
			continue
		}
		for _, r := range rels {
			if r.ID == cmp.Or(s.ID, s.StrictID) {
				return r.part(dir), nil
			}
		}
	}
	return "", errNoPart
}

const (
	transitionalRels = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	strictRels       = "http://purl.oclc.org/ooxml/officeDocument/relationships"
)

type relationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
}

func readRels(zr *zip.Reader, name string) ([]relationship, error) {
	var rels struct {
		Rels []relationship `xml:"Relationship"`
	}
	err := decodePart(zr, name, &rels)
	return rels.Rels, err
}

// part is the archive's name for r's target, which is relative to dir
// unless it starts with "/".
func (r relationship) part(dir string) string {
	target := strings.ReplaceAll(r.Target, "\\", "/")
	if !strings.HasPrefix(target, "/") {
		target = path.Join("/", dir, target)
	}
	return strings.TrimPrefix(path.Clean(target), "/")
}

func decodePart(zr *zip.Reader, name string, v any) error {
	f, err := zr.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return newDecoder(f).Decode(v)
}

// newDecoder reads XML in every encoding excelize does.
func newDecoder(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.CharsetReader = charset.NewReaderLabel
	return d
}

var errUnknownSheet = errors.New("sheet structure not understood")

const markupCompatibility = "http://schemas.openxmlformats.org/markup-compatibility/2006"

// errStopped reports a read abandoned because its stop said so.
var errStopped = errors.New("stopped")

// read streams a worksheet's XML, recording what is not ordinary. It
// checks stop, when not nil, every few thousand elements.
func (e *sheetEligibility) read(r io.Reader, stop func() bool) error {
	d := newDecoder(r)
	for n := 0; ; n++ {
		if stop != nil && n%4096 == 0 && stop() {
			return errStopped
		}
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case se.Name.Space == markupCompatibility:
			// Alternate content may hold cells or ranges this reader
			// would not see.
			return errUnknownSheet
		case se.Name.Local == "c":
			if err := e.readCell(d, se); err != nil {
				return err
			}
		case se.Name.Local == "mergeCell":
			if err := e.addRange(attr(se, "ref")); err != nil {
				return err
			}
		}
	}
}

// readCell reads one <c> element, up to and including its end.
func (e *sheetEligibility) readCell(d *xml.Decoder, se xml.StartElement) error {
	ref := attr(se, "r")
	if ref == "" {
		// Positions implied by order are not tracked here.
		return errUnknownSheet
	}
	col, row, err := excelize.CellNameToCoordinates(ref)
	if err != nil {
		return errUnknownSheet
	}
	plain := true
	for _, a := range se.Attr {
		switch {
		case a.Name.Local == "r", a.Name.Local == "s":
		case a.Name.Local == "t" && a.Value != "e":
		case a.Name.Space == "http://www.w3.org/XML/1998/namespace":
		default: // t="e", cm, vm, ph, or unknown
			plain = false
		}
	}
	depth := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > 1 {
				continue // inside <is> rich text
			}
			switch t.Name.Local {
			case "v", "is":
			case "f":
				ok, err := e.readFormulaAttrs(t)
				if err != nil {
					return err
				}
				plain = plain && ok
			default:
				plain = false
			}
		case xml.EndElement:
			if depth == 0 {
				if !plain {
					e.cells[[2]int{col, row}] = true
				}
				return nil
			}
			depth--
		}
	}
}

// readFormulaAttrs reports whether <f>'s attributes make an ordinary
// formula, recording the range a shared, array or data table formula
// covers.
func (e *sheetEligibility) readFormulaAttrs(f xml.StartElement) (bool, error) {
	ok := true
	for _, a := range f.Attr {
		switch a.Name.Local {
		case "t":
			ok = ok && a.Value == "normal"
		case "ref":
			if err := e.addRange(a.Value); err != nil {
				return false, err
			}
			ok = false
		default: // si, aca, ca, bx, dt2D, dtr, del1, del2, r1, r2, unknown
			ok = false
		}
	}
	return ok, nil
}

func (e *sheetEligibility) addRange(ref string) error {
	first, last, isRange := strings.Cut(ref, ":")
	if !isRange {
		last = first
	}
	c1, r1, err1 := excelize.CellNameToCoordinates(first)
	c2, r2, err2 := excelize.CellNameToCoordinates(last)
	if err1 != nil || err2 != nil {
		return errUnknownSheet
	}
	e.ranges = append(e.ranges, cellRange{min(c1, c2), min(r1, r2), max(c1, c2), max(r1, r2)})
	return nil
}

func attr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}
	return ""
}
