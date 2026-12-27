package xlsxindex

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html/charset"
)

// sharedFormulas is what a sheet's XML says about its shared formulas: a
// run of alike formulas of which only the first cell, the master, holds
// the text. The others, its followers, point to it by an index.
type sharedFormulas struct {
	members map[gridCell]sharedMember
	groups  map[int]*sharedGroup // by index (si)
	merges  []mergedRange
	sheets  []string // the workbook's, see shiftFormula
}

// gridCell is a worksheet cell's column and row, 1-based.
type gridCell struct{ col, row int }

type sharedMember struct {
	si         int
	start, end int64  // the <f> element's bytes in the sheet's XML
	open       string // its start tag without t, ref and si
	name       string // its name as written, with any prefix
}

type sharedGroup struct {
	cells   []gridCell // in the sheet's order, master included
	masters []gridCell // more than one only in a malformed sheet
	formula string     // the first master's text
}

type mergedRange struct {
	cellRange
	anchor gridCell // where excelize writes any cell of the range
}

// sharedFormulas reads sheet index sheetIdx's shared formulas from the
// workbook as opened. data is the sheet's XML and part its name in the
// archive; a sheet without any gives nil for all three.
func (wb *Workbook) sharedFormulas(sheetIdx int) (sf *sharedFormulas, data []byte, part string, err error) {
	zr, err := wb.src.archive()
	if err != nil {
		return nil, nil, "", err
	}
	if part, err = sheetPart(zr, wb.names[sheetIdx]); err != nil {
		return nil, nil, "", err
	}
	// Most sheets have none, and looking for the word, or for a character
	// reference that could spell it, costs far less than reading the XML.
	f, err := zr.Open(part)
	if err != nil {
		return nil, nil, "", err
	}
	found, err := containsAny(f, "shared", "&#")
	_ = f.Close()
	if err != nil || !found {
		return nil, nil, "", err
	}
	if f, err = zr.Open(part); err != nil {
		return nil, nil, "", err
	}
	data, err = io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, nil, "", err
	}
	if data, err = toUTF8(data); err != nil {
		return nil, nil, "", err
	}
	if sf, err = readSharedFormulas(data); err != nil {
		return nil, nil, "", err
	}
	sf.sheets = wb.names
	return sf, data, part, nil
}

var xmlDeclaration = regexp.MustCompile(`^(?:\xef\xbb\xbf)?<\?xml[^>]*?\sencoding\s*=\s*["']([^"']*)["'][^>]*\?>`)

// toUTF8 is data, an XML document, in UTF-8, so that places in it are the
// ones a decoder reports.
func toUTF8(data []byte) ([]byte, error) {
	m := xmlDeclaration.FindSubmatchIndex(data)
	if m == nil || strings.EqualFold(string(data[m[2]:m[3]]), "utf-8") {
		return data, nil
	}
	r, err := charset.NewReaderLabel(string(data[m[2]:m[3]]), bytes.NewReader(data[m[1]:]))
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(r)
	return append([]byte(xml.Header), body...), err
}

// containsAny reports whether r holds one of words, without keeping what
// it read.
func containsAny(r io.Reader, words ...string) (bool, error) {
	longest := 0
	for _, w := range words {
		longest = max(longest, len(w))
	}
	buf := make([]byte, 64<<10)
	kept := 0 // the end of the last chunk, which a word may straddle
	for {
		n, err := r.Read(buf[kept:])
		n += kept
		for _, w := range words {
			if bytes.Contains(buf[:n], []byte(w)) {
				return true, nil
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = min(n, longest-1)
		copy(buf, buf[n-kept:n])
	}
}

func readSharedFormulas(data []byte) (*sharedFormulas, error) {
	sf := &sharedFormulas{members: map[gridCell]sharedMember{}, groups: map[int]*sharedGroup{}}
	d := xml.NewDecoder(bytes.NewReader(data))
	var path []string // the open elements; "" for one of another namespace
	var space string  // the sheet's own namespace
	var at gridCell   // the cell being read; r may be left out, meaning "the next"
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			return sf, nil
		}
		if err != nil {
			return nil, err
		}
		if _, ok := tok.(xml.EndElement); ok {
			path = path[:len(path)-1]
			continue
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if len(path) == 0 {
			space = se.Name.Space
		}
		name := se.Name.Local
		if se.Name.Space != space {
			name = ""
		}
		path = append(path, name)
		// The whole path, as an extension may hold elements of these names.
		switch strings.Join(path, "/") {
		case "worksheet/sheetData/row":
			at = gridCell{0, at.row + 1}
			if r := parseRef(attr(se, "r")); r.kind == rowRef {
				at.row = r.row
			}
		case "worksheet/sheetData/row/c":
			at.col++
			if r := parseRef(attr(se, "r")); r.kind == cellRef {
				at = gridCell{r.col, r.row}
			}
		case "worksheet/sheetData/row/c/f":
			// A number, as "00" is the same index as "0".
			si, err := strconv.Atoi(strings.TrimSpace(attr(se, "si")))
			if attr(se, "t") != "shared" || err != nil {
				continue
			}
			var text string
			if err := d.DecodeElement(&text, &se); err != nil {
				return nil, err
			}
			path = path[:len(path)-1] // DecodeElement read the end
			sf.add(at, si, se, text, data, start, d.InputOffset())
		case "worksheet/mergeCells/mergeCell":
			first, last, isRange := strings.Cut(attr(se, "ref"), ":")
			if !isRange {
				last = first
			}
			a, z := parseRef(first), parseRef(last)
			if a.kind == cellRef && z.kind == cellRef {
				sf.merges = append(sf.merges, mergedRange{
					cellRange{min(a.col, z.col), min(a.row, z.row), max(a.col, z.col), max(a.row, z.row)},
					gridCell{a.col, a.row},
				})
			}
		}
	}
}

func (sf *sharedFormulas) add(at gridCell, si int, se xml.StartElement, text string, data []byte, start, end int64) {
	// Only the tag is copied: a string of the rest of data, once per cell,
	// would use memory by the square of the sheet's size.
	tag := data[start+1 : end]
	if i := bytes.IndexAny(tag, " \t\r\n/>"); i >= 0 {
		tag = tag[:i]
	}
	name := string(tag)
	var open strings.Builder
	open.WriteString("<" + name)
	for _, a := range se.Attr {
		if a.Name.Space != "" || a.Name.Local == "t" || a.Name.Local == "ref" || a.Name.Local == "si" || a.Name.Local == "xmlns" {
			continue
		}
		open.WriteString(" " + a.Name.Local + `="` + escapeXML(a.Value) + `"`)
	}
	sf.members[at] = sharedMember{si: si, start: start, end: end, open: open.String() + ">", name: name}
	g := sf.groups[si]
	if g == nil {
		g = &sharedGroup{}
		sf.groups[si] = g
	}
	g.cells = append(g.cells, at)
	if attr(se, "ref") != "" {
		if len(g.masters) == 0 {
			g.formula = text
		}
		g.masters = append(g.masters, at)
	}
}

func escapeXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // a Builder's Write never fails
	return b.String()
}

// target is the cell a write to at reaches: a merged range's cells are
// all its first one.
func (sf *sharedFormulas) target(at gridCell) gridCell {
	for _, m := range sf.merges {
		if at.col >= m.c1 && at.col <= m.c2 && at.row >= m.r1 && at.row <= m.r2 {
			return m.anchor
		}
	}
	return at
}

var errTwoMasters = errors.New("two shared formulas have the same index")

// formula is the formula of a shared formula's cell as text of its own.
// ok is false when at is not such a cell, or its master is missing.
func (sf *sharedFormulas) formula(at gridCell) (formula string, ok bool, err error) {
	m, ok := sf.members[at]
	if !ok {
		return "", false, nil
	}
	g := sf.groups[m.si]
	switch {
	case len(g.masters) == 0 || g.formula == "":
		return "", false, nil
	case len(g.masters) > 1:
		return "", false, errTwoMasters
	}
	master := g.masters[0]
	formula, err = shiftFormula(g.formula, at.col-master.col, at.row-master.row, sf.sheets)
	return formula, err == nil, err
}

// unshare gives every cell of the shared formulas whose master is written
// to by an edit a formula of its own, as openpyxl and LibreOffice do for
// all of them. It returns the sheet's new XML and each changed cell's
// formula; both are nil when there is nothing to change.
func (sf *sharedFormulas) unshare(data []byte, edited []gridCell) ([]byte, map[gridCell]string, error) {
	formulas := map[gridCell]string{}
	for _, at := range edited {
		at = sf.target(at)
		m, ok := sf.members[at]
		if !ok {
			continue
		}
		if _, done := formulas[at]; done {
			continue
		}
		g := sf.groups[m.si]
		if !slices.Contains(g.masters, at) {
			continue
		}
		for _, c := range g.cells {
			f, ok, err := sf.formula(c)
			if err != nil {
				return nil, nil, fmt.Errorf("can't keep the formula of %s, shared with %s: %w", c, at, err)
			}
			if ok {
				formulas[c] = f
			}
		}
	}
	if len(formulas) == 0 {
		return nil, nil, nil
	}
	cells := make([]gridCell, 0, len(formulas))
	for c := range formulas {
		cells = append(cells, c)
	}
	slices.SortFunc(cells, func(a, b gridCell) int { return int(sf.members[a].start - sf.members[b].start) })
	var out bytes.Buffer
	out.Grow(len(data) + len(data)/8)
	var last int64
	for _, c := range cells {
		m := sf.members[c]
		out.Write(data[last:m.start])
		out.WriteString(m.open + escapeXML(formulas[c]) + "</" + m.name + ">")
		last = m.end
	}
	out.Write(data[last:])
	return out.Bytes(), formulas, nil
}

func (c gridCell) String() string {
	s, _ := ref{kind: cellRef, col: c.col, row: c.row}.shift(0, 0)
	return s
}

// keepSharedFormulas readies xf, just opened from wb's source, for cells:
// overwriting a shared formula's master makes excelize remove the formula
// from all its followers, so those get formulas of their own first. It
// must run before anything reads the sheets from xf, which takes the new
// XML only until then. Changing the XML rather than the cells keeps the
// followers' stored results and types.
func (wb *Workbook) keepSharedFormulas(xf *excelize.File, cells []cellEdit, headerRows int) error {
	edited := map[int][]gridCell{}
	for _, e := range cells {
		edited[e.cell.Sheet] = append(edited[e.cell.Sheet], gridCell{e.cell.Col + 1, e.cell.Row + headerRows + 1})
	}
	for sheetIdx, at := range edited {
		sf, data, part, err := wb.sharedFormulas(sheetIdx)
		if err != nil {
			return fmt.Errorf("sheet %q: %w", wb.names[sheetIdx], err)
		}
		if sf == nil {
			continue
		}
		data, formulas, err := sf.unshare(data, at)
		if err != nil {
			return fmt.Errorf("sheet %q: %w", wb.names[sheetIdx], err)
		}
		if formulas == nil {
			continue
		}
		xf.Pkg.Store(part, data)
		// Had xf not taken the new XML, the edit would lose the formulas
		// without a word.
		for c, want := range formulas {
			if got, err := xf.GetCellFormula(wb.names[sheetIdx], c.String()); err != nil || got != want {
				return fmt.Errorf("sheet %q: can't keep the formula of %s: read back %q, %v", wb.names[sheetIdx], c, got, err)
			}
			break
		}
	}
	return nil
}
