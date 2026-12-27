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
	si    int
	start int64  // where the <f> element is in the sheet's XML
	open  string // its start tag without t, ref and si
	name  string // its name as written, with any prefix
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
// workbook as opened; nil for a sheet without any.
func (wb *Workbook) sharedFormulas(sheetIdx int) (*sharedFormulas, error) {
	// "&#" starts a character reference, which could spell the word.
	data, _, err := wb.sheetXML(sheetIdx, "shared", "&#")
	if err != nil || data == nil {
		return nil, err
	}
	sf, err := readSharedFormulas(data)
	if err != nil {
		return nil, err
	}
	sf.sheets = wb.names
	return sf, nil
}

var xmlDeclaration = regexp.MustCompile(`^(?:\xef\xbb\xbf)?<\?xml[^>]*?\sencoding\s*=\s*["']([^"']*)["'][^>]*\?>`)

// charsetError reports a document in an encoding that isn't known.
type charsetError struct{ error }

// The marks UTF-16 text starts with, by its byte order.
const utf16LE, utf16BE = "\xff\xfe", "\xfe\xff"

// toUTF8 is data, an XML document, in UTF-8, so that places in it are the
// ones a decoder reports.
func toUTF8(data []byte) ([]byte, error) {
	for mark, label := range map[string]string{utf16LE: "utf-16le", utf16BE: "utf-16be"} {
		rest, ok := bytes.CutPrefix(data, []byte(mark))
		if !ok {
			continue
		}
		r, err := charset.NewReaderLabel(label, bytes.NewReader(rest))
		if err != nil {
			return nil, err
		}
		text, err := io.ReadAll(r)
		if bytes.HasPrefix(text, []byte("<?xml")) { // the header below replaces it
			_, text, _ = bytes.Cut(text, []byte("?>"))
		}
		return append([]byte(xml.Header), text...), err
	}
	m := xmlDeclaration.FindSubmatchIndex(data)
	if m == nil || strings.EqualFold(string(data[m[2]:m[3]]), "utf-8") {
		return data, nil
	}
	r, err := charset.NewReaderLabel(string(data[m[2]:m[3]]), bytes.NewReader(data[m[1]:]))
	if err != nil {
		return nil, charsetError{err}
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
	s := newSheetScanner(data)
	for {
		tok, err := s.next()
		if err == io.EOF {
			return sf, nil
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch s.place {
		case formulaPlace:
			// A number, as "00" is the same index as "0".
			si, err := strconv.Atoi(strings.TrimSpace(attr(se, "si")))
			if attr(se, "t") != "shared" || err != nil {
				continue
			}
			text, err := s.text(&se)
			if err != nil {
				return nil, err
			}
			sf.add(s.at, si, se, text, data[s.start:s.d.InputOffset()], s.start)
		case "worksheet/mergeCells/mergeCell":
			if r, ok := parseRange(attr(se, "ref")); ok {
				first, _, _ := strings.Cut(attr(se, "ref"), ":")
				a := parseRef(first)
				sf.merges = append(sf.merges, mergedRange{r, gridCell{a.col, a.row}})
			}
		}
	}
}

func (sf *sharedFormulas) add(at gridCell, si int, se xml.StartElement, text string, element []byte, start int64) {
	tag := element[1:]
	if i := bytes.IndexAny(tag, " \t\r\n/>"); i >= 0 {
		tag = tag[:i]
	}
	name := string(tag)
	var open strings.Builder
	open.WriteString("<" + name)
	for _, a := range se.Attr {
		if a.Name.Space == "xmlns" { // the prefix may be this element's own
			open.WriteString(" xmlns:" + a.Name.Local + `="` + escapeXML(a.Value) + `"`)
			continue
		}
		if a.Name.Space != "" || a.Name.Local == "t" || a.Name.Local == "ref" || a.Name.Local == "si" {
			continue
		}
		open.WriteString(" " + a.Name.Local + `="` + escapeXML(a.Value) + `"`)
	}
	sf.members[at] = sharedMember{si: si, start: start, open: open.String() + ">", name: name}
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
		if at.in(m.cellRange) {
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

// unshare is the formula of its own for every cell of the shared formulas.
// One that can't be read is left out, and stays shared, unless an edit
// writes to its master and so would lose it.
func (sf *sharedFormulas) unshare(edited []gridCell) (map[gridCell]string, error) {
	mustKeep := map[int]gridCell{}
	for _, at := range edited {
		at = sf.target(at)
		if m, ok := sf.members[at]; ok && slices.Contains(sf.groups[m.si].masters, at) {
			mustKeep[m.si] = at
		}
	}
	formulas := make(map[gridCell]string, len(sf.members))
	for si, g := range sf.groups {
		for i, c := range g.cells {
			f, ok, err := sf.formula(c)
			if err != nil {
				if at, must := mustKeep[si]; must {
					return nil, fmt.Errorf("can't keep the formula of %s, shared with %s: %w", c, at, err)
				}
				for _, c := range g.cells[:i] {
					delete(formulas, c)
				}
				break
			}
			if ok {
				formulas[c] = f
			}
		}
	}
	return formulas, nil
}

func (c gridCell) String() string {
	return ref{kind: cellRef, col: c.col, row: c.row}.String()
}
