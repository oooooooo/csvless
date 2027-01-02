package xlsxindex

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"path"
	"strings"

	"github.com/xuri/excelize/v2"
)

const stringsPart = "xl/sharedStrings.xml"

// findStrings gives the part with the shared strings the one name excelize
// reads and writes them by, where a workbook has another. Without that, its
// texts are missing, and an edit's are written to a new part, in which the
// numbers of the other texts mean other ones.
func findStrings(xf *excelize.File, zr *zip.Reader) error {
	book := bookPart(zr)
	dir, file := path.Split(book)
	relsPart := path.Join(dir, "_rels", file+".rels")
	rels, err := readRels(zr, relsPart)
	if err != nil {
		return nil //nolint:nilerr // excelize has opened it all the same
	}
	part := stringsIn(rels, dir)
	if part == "" || partKey(part) == partKey(stringsPart) {
		return nil
	}
	data, err := readPart(zr, part)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := renameIn(xf, zr, relsPart, "Target", func(tag []byte) bool {
		kind, _ := attrOf(tag, "Type")
		return strings.HasSuffix(kind, "/sharedStrings")
	}); err != nil {
		return err
	}
	if err := renameIn(xf, zr, "[Content_Types].xml", "PartName", func(tag []byte) bool {
		name, _ := attrOf(tag, "PartName")
		return partKey(name) == partKey(part)
	}); err != nil {
		return err
	}
	xf.Relationships.Delete(relsPart) // as read when it was opened
	xf.ContentTypes = nil
	xf.SharedStrings = nil
	xf.Pkg.Delete(part)
	xf.Pkg.Store(stringsPart, data)
	return nil
}

// stringsIn is the archive's name for the shared strings of a workbook in
// dir with rels, or "".
func stringsIn(rels []relationship, dir string) string {
	for _, r := range rels {
		if strings.HasSuffix(r.Type, "/sharedStrings") {
			return r.part(dir)
		}
	}
	return ""
}

// renameIn makes the attribute name of those tags of a part that are to be
// changed the name of stringsPart.
func renameIn(xf *excelize.File, zr *zip.Reader, part, name string, is func(tag []byte) bool) error {
	data, err := readPart(zr, part)
	if err == nil {
		data, err = toUTF8(data)
	}
	if err != nil {
		return err
	}
	var changes []change
	s := &tagScanner{data: data}
	for {
		t, ok := s.next()
		if !ok {
			break
		}
		if tag := data[t.start:t.end]; t.opens && is(tag) {
			changes = append(changes, change{t.start, t.end, resultAttrs.ReplaceAllStringFunc(string(tag), func(a string) string {
				if k, _, _ := strings.Cut(strings.TrimSpace(a), "="); strings.TrimSpace(k) != name {
					return a
				}
				return " " + name + `="/` + stringsPart + `"`
			})})
		}
	}
	var out bytes.Buffer
	if err := writeChanged(&out, data, changes); err != nil {
		return err
	}
	xf.Pkg.Store(part, out.Bytes())
	return nil
}
