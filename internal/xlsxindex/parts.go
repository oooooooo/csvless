package xlsxindex

import (
	"archive/zip"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"

	"golang.org/x/net/html/charset"
)

type cellRange struct{ c1, r1, c2, r2 int }

var errNoPart = errors.New("the workbook has no part for this sheet")

// sheetPart finds the zip entry holding the sheet named name, through the
// workbook's relationships: sheet parts need not be numbered in sheet
// order.
func sheetPart(zr *zip.Reader, name string) (string, error) {
	bookPart := bookPart(zr)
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

// bookPart is the zip entry holding the workbook itself.
func bookPart(zr *zip.Reader) string {
	if rels, err := readRels(zr, "_rels/.rels"); err == nil {
		for _, r := range rels {
			if r.Type == transitionalRels+"/officeDocument" || r.Type == strictRels+"/officeDocument" {
				return r.part("")
			}
		}
	}
	return "xl/workbook.xml"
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

// errStopped reports a read abandoned because its stop said so.
var errStopped = errors.New("stopped")

func attr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}
	return ""
}
