package xlsxindex

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// cellKind is what a cell holds, as far as it decides whether excelize
// calculates a formula that reads it as Excel does.
type cellKind uint8

const (
	blankCell cellKind = iota
	valueCell          // a whole number
	decimalCell
	booleanCell // TRUE or FALSE, which excelize takes for 1 and 0
	emptyText
	textCell
	// numericText is a text that reads as a number, which excelize takes
	// for one and Excel mostly does not.
	numericText
	// criterionText is one that means a comparison to COUNTIF and the like.
	criterionText
)

func kindOfNumber(s string) cellKind {
	if strings.ContainsAny(s, ".-") && strings.Trim(strings.TrimPrefix(s, "-"), "0123456789") != "" {
		return decimalCell
	}
	return valueCell
}

func kindOfText(s string) cellKind {
	if s == "" {
		return emptyText
	}
	if isCriterion(s) {
		return criterionText
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return numericText
	}
	return textCell
}

// isCriterion reports whether COUNTIF and the like compare cells with s in
// a way excelize gets wrong for some kinds of cell.
func isCriterion(s string) bool {
	return s != "" && strings.IndexByte("<>=", s[0]) >= 0 || s == "*" || s == "?*"
}

// plainNumber is a number as people type one. More than 15 digits are not
// kept by Excel, and a zero in front is part of a code, not of a number.
var plainNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// isNumberEdit reports whether an edit is saved as a number, as Excel takes
// one typed, rather than as a text: value is a plain number, and the cell
// neither holds a text (wasText) nor is formatted as one.
func isNumberEdit(value string, wasText, textFormat bool) bool {
	digits := strings.NewReplacer("-", "", ".", "").Replace(value)
	return !wasText && !textFormat && plainNumber.MatchString(value) && len(strings.TrimLeft(digits, "0")) <= 15
}

// isTextStyle reports whether style index id formats cells as text.
func isTextStyle(xf *excelize.File, id int) bool {
	if id == 0 {
		return false
	}
	style, err := xf.GetStyle(id)
	return err == nil && (style.NumFmt == 49 || style.CustomNumFmt != nil && *style.CustomNumFmt == "@")
}

// readStringKinds finds the kind of every string the sheets share, by its
// number.
func readStringKinds(zr *zip.Reader, stop func() bool) ([]cellKind, error) {
	rels, err := readRels(zr, path.Join(path.Dir(bookPart(zr)), "_rels", path.Base(bookPart(zr))+".rels"))
	if err != nil {
		return nil, err
	}
	part := ""
	for _, r := range rels {
		if strings.HasSuffix(r.Type, "/sharedStrings") {
			part = r.part(path.Dir(bookPart(zr)))
		}
	}
	if part == "" {
		return nil, nil
	}
	f, err := zr.Open(part)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if data, err = toUTF8(data); err != nil {
		return nil, err
	}
	var kinds []cellKind
	d := newDecoder(strings.NewReader(string(data)))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return kinds, nil
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "si" {
			if len(kinds)%4096 == 0 && stop() {
				return nil, errStopped
			}
			var si sharedString
			if err := d.DecodeElement(&si, &se); err != nil {
				return nil, err
			}
			kinds = append(kinds, kindOfText(si.String()))
		}
	}
}

// sharedString is a text with or without formatted parts (si, or is).
type sharedString struct {
	T string   `xml:"t"`
	R []string `xml:"r>t"`
}

// String is the text with its _xHHHH_ escapes decoded, as excelize reads it.
func (s sharedString) String() string {
	return stringEscape.ReplaceAllStringFunc(s.T+strings.Join(s.R, ""), func(esc string) string {
		n, _ := strconv.ParseUint(esc[2:6], 16, 16)
		return string(rune(n))
	})
}

var stringEscape = regexp.MustCompile(`_x[0-9A-Fa-f]{4}_`)
