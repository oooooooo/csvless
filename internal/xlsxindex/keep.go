package xlsxindex

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html/charset"
)

// excelize writes a part it has read anew from what it knows of it, which
// is not all there is: it drops a sort in an autofilter or the password of a
// protected workbook, and writes a sheet protection that leaves out what it
// forbids as one that allows it. So a save takes from excelize only what an
// edit changes, the edited cells and the texts new to the shared strings, and
// keeps the rest of the sheets, the workbook and its styles as the file has
// them. EPPlus and Apache POI keep a sheet's XML around its cells in the same
// way.

// writeKeeping writes xf to w through kw (see keptParts).
func writeKeeping(w io.Writer, xf *excelize.File, kw *keepingWriter) error {
	xf.SetZipWriter(func(w io.Writer) excelize.ZipWriter {
		kw.Writer = zip.NewWriter(w)
		return kw
	})
	// Into memory first, as excelize does anyway: nothing is written to w
	// if a part can't be kept.
	buf, err := xf.WriteToBuffer()
	if err = errors.Join(err, kw.err); err != nil {
		return err
	}
	_, err = buf.WriteTo(w)
	return err
}

// keptPart writes a part to out, given what excelize would write as it.
type keptPart func(out io.Writer, written []byte) error

// asItWas is the keptPart that writes data whatever excelize would.
func asItWas(data []byte) keptPart {
	return func(out io.Writer, _ []byte) error {
		_, err := out.Write(data)
		return err
	}
}

// keepingWriter is the zip file of a save, which replaces what excelize
// writes for the parts in parts, by their names in lower case.
type keepingWriter struct {
	*zip.Writer
	parts  map[string]keptPart
	strict bool  // the workbook is in the Strict form of the format
	err    error // excelize loses that of a part
}

// rewritten are the parts, beside relationships and those of keptParts, that
// excelize may write anew for an edit.
var rewritten = []string{"xl/sharedstrings.xml", "xl/calcchain.xml"}

func (w *keepingWriter) Create(name string) (io.Writer, error) {
	out, err := w.Writer.Create(name)
	keep := w.parts[partKey(name)]
	if keep == nil && w.strict && (strings.HasSuffix(partKey(name), ".rels") || slices.Contains(rewritten, partKey(name))) {
		keep = func(out io.Writer, written []byte) error {
			_, err := toStrict.WriteString(out, string(written))
			return err
		}
	}
	if keep != nil && err == nil {
		return writerFunc(func(written []byte) (int, error) {
			if err := keep(out, written); err != nil {
				w.err = errors.Join(w.err, fmt.Errorf("%s: %w", name, err))
				return 0, err
			}
			return len(written), nil
		}), nil
	}
	return out, err
}

// toStrict undoes what excelize does to the names in the parts it writes
// anew: it knows only those of the Transitional form, and a workbook with
// both is in neither. With the quote, which excelize escapes in a text, they
// are found only where they are names.
var toStrict = strings.NewReplacer(
	` Type="`+transitionalRels+`/extended-properties"`, ` Type="`+strictRels+`/extendedProperties"`,
	` Type="`+transitionalRels+`/`, ` Type="`+strictRels+`/`,
	` xmlns:r="`+transitionalRels+`"`, ` xmlns:r="`+strictRels+`"`,
	` xmlns="`+transitionalMain+`"`, ` xmlns="`+strictMain+`"`,
)

const (
	transitionalMain = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	strictMain       = "http://purl.oclc.org/ooxml/spreadsheetml/main"
)

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func partKey(name string) string { return strings.ToLower(strings.TrimPrefix(name, "/")) }

// keptParts is what a save keeps, with edits at the cells edited of each
// sheet, by index, in order by row and column. sheets is the XML of those
// sheets, as prepareForEdits leaves it.
func (wb *Workbook) keptParts(edited map[int][]gridCell, sheets map[int][]byte) (*keepingWriter, error) {
	zr, err := wb.src.archive()
	if err != nil {
		return nil, err
	}
	parts := map[string]keptPart{}
	kw := &keepingWriter{parts: parts}
	book := bookPart(zr)
	data, err := readPart(zr, book)
	if err != nil {
		return nil, err
	}
	if len(edited) > 0 {
		if data, err = askToCalculate(data); err != nil {
			return nil, fmt.Errorf("%s: %w", book, err)
		}
	}
	parts[partKey(book)] = asItWas(data)
	kw.strict = rootSpace(data) == strictMain

	// No edit adds a style, so a cell's stays the one of its number.
	dir, file := path.Split(book)
	rels, err := readRels(zr, path.Join(dir, "_rels", file+".rels"))
	if err != nil {
		return nil, err
	}
	for _, r := range rels {
		if kind := path.Base(r.Type); kind != "styles" && kind != "theme" {
			continue
		}
		part, err := readPart(zr, r.part(dir))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		parts[partKey(r.part(dir))] = asItWas(part)
	}

	texts := stringsIn(rels, dir)
	for _, f := range zr.File {
		if partKey(f.Name) != partKey(texts) || len(edited) == 0 {
			continue
		}
		data, err := readPart(zr, f.Name)
		if err == nil {
			data, err = toUTF8(data)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if keep, ok := keepStrings(data); ok {
			parts[partKey(stringsPart)] = keep // see findStrings
		}
	}

	places := map[string][]gridCell{} // two sheets may be the same part
	for _, i := range slices.Sorted(maps.Keys(edited)) {
		part, err := sheetPart(zr, wb.names[i])
		if err != nil {
			return nil, err
		}
		places[part] = inOrder(append(places[part], edited[i]...))
		keep, err := keepUnedited(sheets[i], places[part])
		if errors.Is(err, errNoCells) {
			continue // not a valid sheet; excelize writes one
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", part, err)
		}
		parts[partKey(part)] = keep
	}
	return kw, nil
}

// rootSpace is the namespace of the first element of data, or "".
func rootSpace(data []byte) string {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = charset.NewReaderLabel
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name.Space
		}
	}
}

func readPart(zr *zip.Reader, name string) ([]byte, error) {
	f, err := zr.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// keepUnedited is the keptPart of a sheet, whose XML without formula
// results is data: that, with excelize's cells at places.
func keepUnedited(data []byte, places []gridCell) (keptPart, error) {
	around, err := keepAroundCells(data)
	if err != nil {
		return nil, err
	}
	return func(out io.Writer, written []byte) error {
		var changes []change
		cells, err := writtenCells(written, places)
		if err == nil {
			changes, err = spliceCells(data, cells)
		}
		if errors.Is(err, errUnclear) {
			return around(out, written)
		}
		if err != nil {
			return err
		}
		return writeChanged(out, data, changes)
	}, nil
}

const sheetDataPlace = "worksheet/sheetData"

var errNoCells = errors.New("no sheetData element")

// keepAroundCells is the keptPart of a sheet, whose XML in the file is data:
// that, with excelize's cells for its own.
func keepAroundCells(data []byte) (keptPart, error) {
	s := newSheetScanner(data)
	prefix := ""
	for {
		tok, err := s.next()
		if err == io.EOF {
			return nil, errNoCells
		}
		if err != nil {
			return nil, err
		}
		if _, ok := tok.(xml.StartElement); ok && len(s.path) == 1 {
			prefix = prefixOf(data[s.start:])
		}
		if s.place == sheetDataPlace {
			break
		}
	}
	// Copies, for data to be let go of.
	before := bytes.Clone(data[:s.start])
	rest := data[s.d.InputOffset():]
	if !bytes.HasSuffix(data[:s.d.InputOffset()], []byte("/>")) {
		end := []byte("</" + prefixOf(data[s.start:]) + "sheetData")
		if bytes.Count(rest, end) == 1 { // the end tag, much sooner than read
			_, rest, _ = bytes.Cut(rest, end)
			_, rest, _ = bytes.Cut(rest, []byte(">"))
		} else if err := s.skip(); err != nil {
			return nil, err
		} else {
			rest = data[s.d.InputOffset():]
		}
	}
	after := bytes.Clone(rest)
	start := "<sheetData"
	if prefix != "" { // excelize writes its elements without one
		start += fmt.Sprintf(` xmlns="%s"`, escapeXML(s.space))
	}
	return func(out io.Writer, written []byte) error {
		const open, end = "<sheetData", "</sheetData>"
		// The first of each: excelize escapes what the cells hold, but
		// keeps an extension after them as it was, comments and all.
		from := bytes.Index(written, []byte(open))
		to := bytes.Index(written, []byte(end))
		if from < 0 || to < from {
			return errNoCells
		}
		// Piece by piece: a copy of the cells can take hundreds of MiB.
		for _, piece := range [][]byte{before, []byte(start), written[from+len(open) : to+len(end)], after} {
			if _, err := out.Write(piece); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// prefixOf is the prefix, with its colon, of the tag that data starts with.
func prefixOf(data []byte) string {
	name := data[1:]
	if i := bytes.IndexAny(name, " \t\r\n/>"); i >= 0 {
		name = name[:i]
	}
	return string(name[:bytes.IndexByte(name, ':')+1])
}

var fullCalcAttr = regexp.MustCompile(`\s+fullCalcOnLoad\s*=\s*(?:"[^"]*"|'[^']*')`)

// askToCalculate is a workbook's XML, data, with the request to calculate
// every formula when it is opened, as openpyxl writes it: the results are
// gone (see prepareForEdits).
func askToCalculate(data []byte) ([]byte, error) {
	const request = ` fullCalcOnLoad="true"`
	data, err := toUTF8(data)
	if err != nil {
		return nil, err
	}
	s := newSheetScanner(data)
	prefix := ""
	at := int64(-1) // after the last element that comes before calcPr
	for {
		tok, err := s.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if _, ok := tok.(xml.StartElement); !ok {
			continue
		}
		switch s.place {
		case "workbook":
			prefix = prefixOf(data[s.start:])
		case "workbook/calcPr":
			tag := fullCalcAttr.ReplaceAll(data[s.start:s.d.InputOffset()], nil)
			name := len("<" + prefixOf(tag) + "calcPr")
			return bytes.Join([][]byte{data[:s.start], tag[:name], []byte(request), tag[name:], data[s.d.InputOffset():]}, nil), nil
		case "workbook/sheets", "workbook/functionGroups", "workbook/externalReferences", "workbook/definedNames":
			if err := s.skip(); err != nil {
				return nil, err
			}
			at = s.d.InputOffset()
		}
	}
	if at < 0 {
		return nil, errors.New("no sheets element")
	}
	return bytes.Join([][]byte{data[:at], []byte("<" + prefix + "calcPr" + request + "/>"), data[at:]}, nil), nil
}
