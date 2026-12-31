package xlsxindex

import (
	"encoding/xml"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// UnsavableTextError is a save failing on a text an xlsx file can't hold:
// one longer than a cell takes, which excelize cuts there without a word
// (openpyxl does, too; Apache POI and rust_xlsxwriter refuse it), or one
// with bytes or characters that would be written as "�".
type UnsavableTextError struct {
	Sheet int
	Ref   string // the cell, as in "B2"
	Why   string // what follows "cell B2"
}

func (e *UnsavableTextError) Error() string { return "cell " + e.Ref + e.Why }

// checkTexts returns an *UnsavableTextError for the first edit, by sheet,
// row and column, that an xlsx file can't hold, or nil.
func checkTexts(overlays map[int]*edits.Overlay, headerRows int) error {
	var first *PreviewCell
	var firstWhy string
	for sheet, ov := range overlays {
		if ov == nil {
			continue
		}
		ov.Each(func(row, col int, value string) {
			c := PreviewCell{sheet, row, col}
			if first != nil && c.compare(*first) >= 0 {
				return
			}
			if why := whyUnsavable(value); why != "" {
				first, firstWhy = &c, why
			}
		})
	}
	if first == nil {
		return nil
	}
	ref, err := CellRef(first.Col, first.Row, headerRows)
	if err != nil {
		return err
	}
	return &UnsavableTextError{Sheet: first.Sheet, Ref: ref, Why: firstWhy}
}

// whyUnsavable is why value can't be saved in a cell, "" if it can.
// Characters are counted as Excel and excelize do, in UTF-16: an emoji is
// two. A formula has no escape for what XML can't hold (see escapeText).
func whyUnsavable(value string) string {
	if !utf8.ValidString(value) {
		return " isn't UTF-8"
	}
	if strings.HasPrefix(value, "=") {
		if i := strings.IndexFunc(value, notInXML); i >= 0 {
			r, _ := utf8.DecodeRuneInString(value[i:])
			return fmt.Sprintf(": U+%04X in a formula", r)
		}
		return ""
	}
	if len(value) <= excelize.TotalCellChars { // no text is more UTF-16 units than bytes
		return ""
	}
	n := 0
	for _, r := range value {
		n += utf16.RuneLen(r)
	}
	if n > excelize.TotalCellChars {
		return fmt.Sprintf(" over %d characters", excelize.TotalCellChars)
	}
	return ""
}

// notInXML reports whether r is a character XML 1.0 has no place for.
func notInXML(r rune) bool {
	return r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff
}

// escapeText is s, UTF-8, as the text of a cell is written: a character
// XML can't hold as _xHHHH_, and the "_" of what would read as such an
// escape as _x005F_ (ST_Xstring; Apache POI's utfEncode, XlsxWriter and
// rust_xlsxwriter do the same). As in POI, an escaped character's own "_"
// can close an escape: in "_x0041" before a U+0001 the "_" is escaped too.
func escapeText(s string) string {
	if !strings.Contains(s, "_x") && strings.IndexFunc(s, notInXML) < 0 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if notInXML(r) || r == '_' && startsEscape(s[i:]) {
			fmt.Fprintf(&b, "_x%04X_", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// startsEscape reports whether s, once escaped, starts with an _xHHHH_.
func startsEscape(s string) bool {
	const open = len("_xHHHH")
	if len(s) <= open || !stringEscape.MatchString(s[:open]+"_") {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[open:])
	return r == '_' || notInXML(r)
}

// setText writes text into a cell of xf. excelize's SetCellStr escapes
// nothing: it works the escape out, but only files the text under it, so
// that a text which is another's escape becomes that other one. It also
// cuts a text at 32,767 characters of the escape. So for a text that needs
// one, SetCellStr adds a stand-in to the shared strings, and the escaped
// text takes its place there.
func setText(xf *excelize.File, sheet, ref, text string) error {
	escaped := escapeText(text)
	if escaped == text || !utf8.ValidString(text) { // a preview's; Save refuses it
		return xf.SetCellStr(sheet, ref, text)
	}
	n := 0
	if xf.SharedStrings != nil {
		n = len(xf.SharedStrings.SI) // past every stand-in before it
	}
	for ; ; n++ {
		standIn := fmt.Sprintf("csvless %d", n)
		if err := xf.SetCellStr(sheet, ref, standIn); err != nil {
			return err
		}
		added := xf.SharedStrings.SI[len(xf.SharedStrings.SI)-1].T
		if added == nil || added.Val != standIn {
			continue // the workbook has that text already
		}
		added.Val = escaped
		added.Space = xml.Attr{Name: xml.Name{Space: excelize.NameSpaceXML, Local: "space"}, Value: "preserve"}
		return nil
	}
}
