package xlsxindex

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// xmlTag is a tag of an XML document that a decoder has read before.
type xmlTag struct {
	start, end  int
	name        string // as written, with any prefix
	opens, ends bool   // both for an element that is empty
}

// tagScanner finds the tags of a document, many times faster than an
// xml.Decoder reads it.
type tagScanner struct {
	data []byte
	at   int
}

// next returns the next tag, or false after the last one.
func (s *tagScanner) next() (xmlTag, bool) {
	for {
		i := bytes.IndexByte(s.data[s.at:], '<')
		if i < 0 {
			return xmlTag{}, false
		}
		start := s.at + i
		rest := s.data[start:]
		skipped := false
		for _, other := range [][2]string{{"<!--", "-->"}, {"<![CDATA[", "]]>"}, {"<?", "?>"}} {
			if bytes.HasPrefix(rest, []byte(other[0])) {
				n := bytes.Index(rest[len(other[0]):], []byte(other[1]))
				if n < 0 {
					return xmlTag{}, false
				}
				s.at = start + len(other[0]) + n + len(other[1])
				skipped = true
				break
			}
		}
		if skipped {
			continue
		}
		var quote byte
		for n, c := range rest {
			switch {
			case quote != 0:
				if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'':
				quote = c
			case c == '>':
				s.at = start + n + 1
				t := xmlTag{start: start, end: s.at, opens: rest[1] != '/'}
				t.ends = !t.opens || rest[n-1] == '/'
				name := rest[1:n]
				if !t.opens {
					name = name[1:]
				}
				if i := bytes.IndexAny(name, " \t\r\n/"); i >= 0 {
					name = name[:i]
				}
				t.name = string(name)
				return t, true
			}
		}
		return xmlTag{}, false
	}
}

// end is the tag that ends the element t, just returned, opens: t itself
// if that is empty.
func (s *tagScanner) end(t xmlTag) (xmlTag, bool) {
	ok := true
	for depth := 0; ok; t, ok = s.next() {
		if t.opens {
			depth++
		}
		if t.ends {
			depth--
		}
		if depth == 0 {
			return t, true
		}
	}
	return t, false
}

// attrOf is an attribute of a tag as written, and whether it has it.
func attrOf(tag []byte, name string) (string, bool) {
	for _, m := range resultAttrs.FindAllSubmatch(tag, -1) {
		if string(m[1]) == name {
			_, value, _ := bytes.Cut(m[0], []byte("="))
			value = bytes.TrimSpace(value)
			return string(value[1 : len(value)-1]), true
		}
	}
	return "", false
}

// change replaces what is from start to end in a document.
type change struct {
	start, end int
	text       string
}

func writeChanged(out io.Writer, data []byte, changes []change) error {
	at := 0
	for _, c := range changes {
		if _, err := out.Write(data[at:c.start]); err != nil {
			return err
		}
		if _, err := io.WriteString(out, c.text); err != nil {
			return err
		}
		at = c.end
	}
	_, err := out.Write(data[at:])
	return err
}

// editedCell is a cell as excelize has written it.
type editedCell struct {
	at      gridCell
	attrs   string // those of its tag, with their spaces
	kind    string // the attribute t, or "" without one
	content string // what is between its tags
}

// errUnclear reports a sheet where it isn't certain which element is a cell,
// as its rows or cells are not in order, or not where their references say.
// Programs disagree on what such a sheet holds, so its cells are written as
// excelize, which has edited them, reads them.
var errUnclear = errors.New("the place of a cell is unclear")

// inPrefix is XML excelize has written, which has neither comments nor a
// "<" in a text, with prefix on its elements.
func inPrefix(written, prefix string) string {
	if prefix == "" {
		return written
	}
	return strings.NewReplacer("</", "</"+prefix, "<", "<"+prefix).Replace(written)
}

// splicer puts cells, in order by row and column, into a sheet's XML.
type splicer struct {
	tagScanner
	prefix  string // of the sheet's elements
	cells   []editedCell
	changes []change
}

// spliceCells is the changes that put cells into a sheet's XML, data.
func spliceCells(data []byte, cells []editedCell) ([]change, error) {
	s := &splicer{tagScanner: tagScanner{data: data}, cells: cells}
	var sheetData xmlTag
	for depth := 0; ; {
		t, ok := s.next()
		if !ok {
			return nil, errUnclear
		}
		if depth == 1 && t.opens && localName(t.name) == "sheetData" {
			sheetData = t
			break
		}
		if t.opens {
			depth++
		}
		if t.ends {
			depth--
		}
	}
	s.prefix = strings.TrimSuffix(sheetData.name, "sheetData")
	if sheetData.ends {
		s.openUp(sheetData, s.rowsBefore(maxRow+1))
		return s.changes, nil
	}
	for row := 0; ; {
		t, ok := s.next()
		if !ok {
			return nil, errUnclear
		}
		if !t.opens { // the end of sheetData
			s.insert(t.start, s.rowsBefore(maxRow+1))
			return s.changes, nil
		}
		if t.name != s.prefix+"row" {
			return nil, errUnclear
		}
		n := row + 1
		r, numbered := attrOf(data[t.start:t.end], "r")
		if numbered {
			var err error
			if n, err = strconv.Atoi(r); err != nil || n <= row {
				return nil, errUnclear
			}
		}
		row = n
		s.insert(t.start, s.rowsBefore(row))
		if len(s.cells) > 0 && s.cells[0].at.row == row || !numbered {
			// A row without a number is read for the references in it,
			// which may say that it is another row.
			if err := s.row(t, row); err != nil {
				return nil, err
			}
			continue
		}
		if _, ok := s.end(t); !ok {
			return nil, errUnclear
		}
	}
}

func (s *splicer) insert(at int, text string) {
	if text != "" {
		s.changes = append(s.changes, change{at, at, text})
	}
}

// openUp puts text into the element t, which is empty.
func (s *splicer) openUp(t xmlTag, text string) {
	if text == "" {
		return
	}
	tag := bytes.TrimRight(bytes.TrimSuffix(s.data[t.start:t.end], []byte("/>")), " \t\r\n")
	s.changes = append(s.changes, change{t.start, t.end, string(tag) + ">" + text + "</" + t.name + ">"})
}

// rowsBefore takes the cells of the rows before row, as new rows.
func (s *splicer) rowsBefore(row int) string {
	var out strings.Builder
	for len(s.cells) > 0 && s.cells[0].at.row < row {
		n := s.cells[0].at.row
		fmt.Fprintf(&out, `<%srow r="%d">%s</%[1]srow>`, s.prefix, n, s.cellsBefore(n, maxCol+1))
	}
	return out.String()
}

// cellsBefore takes the cells of row before column col, as new cells.
func (s *splicer) cellsBefore(row, col int) string {
	var out strings.Builder
	for len(s.cells) > 0 && s.cells[0].at.row == row && s.cells[0].at.col < col {
		c := s.cells[0]
		s.cells = s.cells[1:]
		out.WriteString(inPrefix("<c"+c.attrs+">"+c.content+"</c>", s.prefix))
	}
	return out.String()
}

// row puts the cells of one row, whose tag t was just returned, into it.
func (s *splicer) row(t xmlTag, row int) error {
	if t.ends {
		s.openUp(t, s.cellsBefore(row, maxCol+1))
		return nil
	}
	col := 0
	for {
		c, ok := s.next()
		if !ok || c.opens && c.name != s.prefix+"c" && localName(c.name) == "c" {
			return errUnclear
		}
		if c.name != s.prefix+"c" { // the end of the row, or an extension
			s.insert(c.start, s.cellsBefore(row, maxCol+1))
			for ok && c.opens {
				if _, ok = s.end(c); ok {
					c, ok = s.next()
				}
			}
			if !ok {
				return errUnclear
			}
			return nil
		}
		at := col + 1
		if r, ok := attrOf(s.data[c.start:c.end], "r"); ok {
			ref := parseRef(r)
			if ref.kind != cellRef || ref.row != row || ref.col <= col {
				return errUnclear
			}
			at = ref.col
		}
		col = at
		s.insert(c.start, s.cellsBefore(row, col))
		if len(s.cells) == 0 || s.cells[0].at != (gridCell{col, row}) {
			if _, ok := s.end(c); !ok {
				return errUnclear
			}
			continue
		}
		if err := s.replace(c, s.cells[0]); err != nil {
			return err
		}
		s.cells = s.cells[1:]
	}
}

// replace gives the cell whose tag t was just returned the content of c. Its
// metadata (cm and vm) goes with its old value: a picture, say, would stay
// one.
func (s *splicer) replace(t xmlTag, c editedCell) error {
	tag := string(s.data[t.start:t.end])
	tag = strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(tag, ">"), "/"), " \t\r\n")
	tag = withoutAttrs(tag, "t", "cm", "vm")
	if c.kind != "" {
		tag += ` t="` + c.kind + `"`
	}
	end, extension := t, ""
	for !t.ends {
		child, ok := s.next()
		if !ok {
			return errUnclear
		}
		if !child.opens {
			end = child
			break
		}
		last, ok := s.end(child)
		if !ok {
			return errUnclear
		}
		if child.name == s.prefix+"extLst" {
			extension = string(s.data[child.start:last.end])
		}
	}
	// Only a cell that held nothing has another style now, that of its row
	// or column (see cellStyle).
	styled, _ := attrOf(s.data[t.start:t.end], "s")
	style, _ := strconv.Atoi(styled)
	if given, ok := attrOf([]byte("<c"+c.attrs+">"), "s"); ok && style == 0 {
		tag = withoutAttrs(tag, "s") + ` s="` + given + `"`
	}
	s.changes = append(s.changes, change{t.start, end.end, tag + ">" + inPrefix(c.content, s.prefix) + extension + "</" + t.name + ">"})
	return nil
}

func localName(name string) string { return name[strings.IndexByte(name, ':')+1:] }

// writtenCells is the cells at places, in order by row and column, in a
// sheet as excelize writes it: every row with its number and every cell with
// its reference, though maybe not in the usual form.
func writtenCells(written []byte, places []gridCell) ([]editedCell, error) {
	cells := make([]editedCell, 0, len(places))
	for len(places) > 0 {
		row := places[0].row
		start := bytes.Index(written, fmt.Appendf(nil, `<row r="%d"`, row))
		if start < 0 {
			return nil, errUnclear
		}
		written = written[start:]
		s := tagScanner{data: written}
		s.next()
		for len(places) > 0 && places[0].row == row {
			t, ok := s.next()
			if !ok || t.name != "c" { // the end of the row
				return nil, errUnclear
			}
			end, ok := s.end(t)
			if !ok {
				return nil, errUnclear
			}
			tag := written[t.start:t.end]
			r, _ := attrOf(tag, "r")
			if ref := parseRef(r); ref.kind != cellRef || ref.col != places[0].col {
				continue
			}
			c := editedCell{at: places[0], content: string(written[t.end:end.start])}
			c.kind, _ = attrOf(tag, "t")
			c.attrs = withoutAttrs(strings.TrimSuffix(string(tag[len("<c"):]), ">"), "cm", "vm")
			cells = append(cells, c)
			places = places[1:]
		}
		written = written[s.at:]
	}
	return cells, nil
}

// withoutAttrs is a tag without the attributes names.
func withoutAttrs(tag string, names ...string) string {
	return resultAttrs.ReplaceAllStringFunc(tag, func(a string) string {
		name, _, _ := strings.Cut(strings.TrimSpace(a), "=")
		if slices.Contains(names, strings.TrimSpace(name)) {
			return ""
		}
		return a
	})
}

// withoutMerges is a sheet's XML without its merged ranges, for excelize to
// write an edit to the cell it is for. One without cells stays as it is, as
// excelize writes all of it.
func withoutMerges(data []byte) []byte {
	if !bytes.Contains(data, []byte("mergeCells")) {
		return data
	}
	s := &tagScanner{data: data}
	cells := false
	for depth := 0; ; {
		t, ok := s.next()
		if !ok {
			return data
		}
		if depth == 1 && t.opens {
			end, ok := s.end(t)
			switch {
			case !ok:
				return data
			case localName(t.name) == "sheetData":
				cells = true
			case localName(t.name) == "mergeCells" && cells:
				return slices.Concat(data[:t.start], data[end.end:])
			}
			continue
		}
		if t.opens {
			depth++
		}
		if t.ends {
			depth--
		}
	}
}

// keepStrings is the keptPart of the shared strings, whose XML in the file
// is data: that, with those excelize has added at the end. It reports false
// when data is not what it looks for.
func keepStrings(data []byte) (keptPart, bool) {
	had, ok := stringItems(data)
	if !ok {
		return nil, false
	}
	return func(out io.Writer, written []byte) error {
		has, ok := stringItems(written)
		if !ok || len(has.items) < len(had.items) {
			return errors.New("the shared strings are not as they were")
		}
		added := has.items[len(had.items):]
		if len(added) == 0 {
			_, err := out.Write(data)
			return err
		}
		root := string(data[had.root.start:had.root.end])
		for _, name := range []string{"count", "uniqueCount"} {
			if v, ok := attrOf([]byte(root), name); ok {
				if n, err := strconv.Atoi(v); err == nil {
					root = resultAttrs.ReplaceAllStringFunc(root, func(a string) string {
						if k, _, _ := strings.Cut(strings.TrimSpace(a), "="); strings.TrimSpace(k) != name {
							return a
						}
						return strings.Replace(a, v, strconv.Itoa(n+len(added)), 1)
					})
				}
			}
		}
		var text strings.Builder
		for _, item := range added {
			text.WriteString(inPrefix(string(written[item[0]:item[1]]), strings.TrimSuffix(had.root.name, "sst")))
		}
		if had.root.ends {
			opened := had.root
			tag := strings.TrimRight(strings.TrimSuffix(root, "/>"), " \t\r\n")
			return writeChanged(out, data, []change{{opened.start, opened.end, tag + ">" + text.String() + "</" + opened.name + ">"}})
		}
		return writeChanged(out, data, []change{
			{had.root.start, had.root.end, root},
			{had.end, had.end, text.String()},
		})
	}, true
}

type stringList struct {
	root  xmlTag
	items [][2]int // where each <si> element is
	end   int      // where the root's end tag starts
}

func stringItems(data []byte) (l stringList, ok bool) {
	s := &tagScanner{data: data}
	if l.root, ok = s.next(); !ok || !l.root.opens {
		return l, false
	}
	prefix := prefixOf(data[l.root.start:])
	if l.root.name != prefix+"sst" {
		return l, false
	}
	if l.root.ends {
		return l, true
	}
	for {
		t, ok := s.next()
		if !ok {
			return l, false
		}
		if !t.opens {
			l.end = t.start
			return l, true
		}
		end, ok := s.end(t)
		if !ok {
			return l, false
		}
		if t.name == prefix+"si" {
			l.items = append(l.items, [2]int{t.start, end.end})
		} else { // extLst, which comes last
			l.end = t.start
			return l, t.name == prefix+"extLst"
		}
	}
}
