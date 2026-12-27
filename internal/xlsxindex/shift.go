package xlsxindex

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

const (
	maxCol = 16384 // XFD
	maxRow = 1048576
)

var errUnclosed = errors.New("a quote or bracket is not closed")

// shiftFormula returns formula as it reads dCol columns right of and dRow
// rows below the cell it was written for: relative references move, the
// parts held by "$" stay. A reference that leaves the sheet becomes #REF!,
// as LibreOffice writes it. Everything else is copied byte for byte. sheets
// are the workbook's: with one named A1, A1:Total!B1 is B1 on the sheets
// from A1 to Total, and otherwise the range from A1 to Total's B1.
//
// excelize shifts shared formulas too, but leaves references to other
// sheets where they are, and writes sheet names, strings and array
// constants back without the quotes or braces they need.
func shiftFormula(formula string, dCol, dRow int, sheets []string) (string, error) {
	var b strings.Builder
	afterSheet := false // the previous token was a sheet prefix's "!"
	for i := 0; i < len(formula); {
		sheetBefore := afterSheet
		afterSheet = false
		switch c := formula[i]; {
		case c == '"' || c == '\'':
			n := quotedLen(formula[i:])
			if n < 0 {
				return "", errUnclosed
			}
			b.WriteString(formula[i : i+n])
			i += n
		case c == '[':
			n := bracketLen(formula[i:])
			if n < 0 {
				return "", errUnclosed
			}
			// What comes right after another workbook's [1] is a sheet.
			rest := formula[i+n:]
			sheet := wordLen(rest)
			if sheet > 0 && strings.HasPrefix(rest[sheet:], ":") {
				sheet += 1 + wordLen(rest[sheet+1:])
			}
			if strings.HasPrefix(rest[sheet:], "!") {
				n += sheet
			}
			b.WriteString(formula[i : i+n])
			i += n
		case c == '#':
			n := errorLen(formula[i:])
			b.WriteString(formula[i : i+n])
			i += n
		case isWordByte(c):
			n, out, err := shiftWord(formula[i:], sheetBefore, dCol, dRow, sheets)
			if err != nil {
				return "", err
			}
			b.WriteString(out)
			i += n
		default:
			afterSheet = c == '!'
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), nil
}

// shiftWord shifts the reference s starts with, if it does, and returns
// how much of s it read and what to write for it. sheetBefore says that a
// sheet prefix comes right before s.
func shiftWord(s string, sheetBefore bool, dCol, dRow int, sheets []string) (int, string, error) {
	n := wordLen(s)
	word, rest := s[:n], s[n:]
	if rest != "" && strings.IndexByte("(![", rest[0]) >= 0 {
		return n, word, nil // a function, a sheet or a table
	}
	first := parseRef(word)
	if strings.HasPrefix(rest, ":") {
		word2 := rest[1 : 1+wordLen(rest[1:])]
		rest2 := rest[1+len(word2):]
		second := parseRef(word2)
		both := n + 1 + len(word2)
		switch {
		case word2 != "" && strings.HasPrefix(rest2, "!") && !sheetBefore &&
			(first.kind != cellRef || isSheet(sheets, word)):
			return both, s[:both], nil // sheets, as in Sheet1:Sheet3!A1
		case first.kind == second.kind && first.kind != notRef &&
			(rest2 == "" || strings.IndexByte("(![", rest2[0]) < 0):
			a, ok1 := first.shift(dCol, dRow)
			z, ok2 := second.shift(dCol, dRow)
			if !ok1 || !ok2 {
				return both, "#REF!", nil
			}
			return both, a + ":" + z, nil
		case sheetBefore && first.kind == colRef && strings.HasPrefix(rest2, "!"):
			return 0, "", errors.New("can't read the reference " + s[:both+1])
		}
	}
	if first.kind != cellRef {
		return n, word, nil // a name, a number, or a lone column or row
	}
	out, ok := first.shift(dCol, dRow)
	if !ok {
		out = "#REF!"
	}
	return n, out, nil
}

func isSheet(sheets []string, name string) bool {
	return slices.ContainsFunc(sheets, func(s string) bool { return strings.EqualFold(s, name) })
}

// quotedLen is the length of the quoted text s starts with, whose quote
// is doubled to stand for itself, or -1 when it does not end.
func quotedLen(s string) int {
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			continue
		}
		if i+1 < len(s) && s[i+1] == s[0] {
			i++
			continue
		}
		return i + 1
	}
	return -1
}

// bracketLen is the length of the [...] s starts with: a table's columns,
// which nest and use "'" to escape, or another workbook. -1 when it does
// not end.
func bracketLen(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			i++
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// errorLen is the length of the error value (#REF!, #N/A, #DIV/0!) s
// starts with, or 1 for the "#" of a spilled range (A1#).
func errorLen(s string) int {
	i := 1
	for i < len(s) && (isLetter(s[i]) || i > 1 && (s[i] >= '0' && s[i] <= '9' || s[i] == '/' || s[i] == '_')) {
		i++
	}
	if i > 1 && i < len(s) && (s[i] == '!' || s[i] == '?') {
		i++
	}
	return i
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// isWordByte reports whether c can be part of a reference, a name, a
// function's name, an unquoted sheet name or a number.
func isWordByte(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c >= 0x80 || strings.IndexByte("$_.\\?", c) >= 0
}

func wordLen(s string) int {
	n := 0
	for n < len(s) && isWordByte(s[n]) {
		n++
	}
	return n
}

type refKind int

const (
	notRef  refKind = iota
	cellRef         // A1
	colRef          // one side of A:A
	rowRef          // one side of 1:1
)

// ref is a cell, column or row as a formula writes it.
type ref struct {
	kind           refKind
	absCol, absRow bool
	col, row       int
}

// parseRef reads word as a whole; anything that is not a reference on a
// sheet's grid (LOG10, R1C1, TAX2024X, XFE1) is notRef.
func parseRef(word string) ref {
	var r ref
	s := word
	if s != "" && s[0] == '$' {
		r.absCol = true
		s = s[1:]
	}
	for s != "" && isLetter(s[0]) && r.col <= maxCol {
		r.col = r.col*26 + int(s[0]|0x20-'a') + 1
		s = s[1:]
	}
	if r.col > maxCol {
		return ref{}
	}
	if r.col > 0 {
		r.kind = colRef
		if s == "" {
			return r
		}
		r.kind = cellRef
		if s[0] == '$' {
			r.absRow = true
			s = s[1:]
		}
	} else {
		r.kind, r.absCol, r.absRow = rowRef, false, r.absCol
	}
	if s == "" || s[0] < '1' || s[0] > '9' {
		return ref{}
	}
	for ; s != "" && s[0] >= '0' && s[0] <= '9' && r.row <= maxRow; s = s[1:] {
		r.row = r.row*10 + int(s[0]-'0')
	}
	if s != "" || r.row > maxRow {
		return ref{}
	}
	return r
}

// shift moves r's relative parts and writes it out. ok is false when that
// leaves the sheet.
func (r ref) shift(dCol, dRow int) (s string, ok bool) {
	var b strings.Builder
	if r.kind != rowRef {
		if !r.absCol {
			r.col += dCol
		} else {
			b.WriteByte('$')
		}
		if r.col < 1 || r.col > maxCol {
			return "", false
		}
		b.WriteString(colName(r.col))
	}
	if r.kind != colRef {
		if !r.absRow {
			r.row += dRow
		} else {
			b.WriteByte('$')
		}
		if r.row < 1 || r.row > maxRow {
			return "", false
		}
		b.WriteString(strconv.Itoa(r.row))
	}
	return b.String(), true
}

func (r ref) String() string {
	s, _ := r.shift(0, 0)
	return s
}

func colName(col int) string {
	var s []byte
	for ; col > 0; col = (col - 1) / 26 {
		s = append([]byte{byte('A' + (col-1)%26)}, s...)
	}
	return string(s)
}
