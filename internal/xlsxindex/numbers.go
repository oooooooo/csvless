package xlsxindex

import (
	"bytes"
	"math"
	"strconv"
	"strings"
)

// Numbers are the numbers in a sheet's cells that have a number format. Such
// a cell shows "$1,234", "60%" or a date, which sorts as a text, and may show
// its number rounded.
type Numbers struct {
	entries *entryFormats
	columns map[int]*numberColumn // by column, 0-based
}

// numberColumn holds the cells of a column by row, 0-based.
type numberColumn struct {
	numbers []float64 // NaN for none
	styles  []int32   // 0 for none of these formats
}

// Numbers reads those of sheet. They are read once, when first asked for,
// and only the cells with a number format are kept.
func (wb *Workbook) Numbers(sheet int) *Numbers {
	wb.numbersMu.Lock()
	defer wb.numbersMu.Unlock()
	if n := wb.numbers[sheet]; n != nil {
		return n
	}
	n := &Numbers{entries: &wb.entries, columns: map[int]*numberColumn{}}
	// What can't be read has no numbers: its cells sort by what they show.
	if data, _, err := wb.sheetXML(sheet, "<"); err == nil {
		n.read(wb, tidied(data))
	}
	for from, r := range wb.filledMerges(sheet, nil) {
		number, style := n.cell(from.row-1, from.col-1)
		if style == 0 {
			continue
		}
		for row := r.r1; row <= r.r2; row++ {
			for col := r.c1; col <= r.c2; col++ {
				n.set(row-1, col-1, number, style)
			}
		}
	}
	if wb.numbers == nil {
		wb.numbers = map[int]*Numbers{}
	}
	wb.numbers[sheet] = n
	return n
}

func (n *Numbers) read(wb *Workbook, data []byte) {
	kinds := map[int]entryKind{}
	s := tagScanner{data: data}
	for c, ok := s.next(); ok; c, ok = s.next() {
		if !c.opens || localName(c.name) != "c" {
			continue
		}
		tag := data[c.start:c.end]
		styled, _ := quickAttr(tag, "s")
		style, err := strconv.Atoi(styled)
		if err != nil || style == 0 {
			continue
		}
		kind, known := kinds[style]
		if !known {
			kind = wb.entries.of(wb.xf, style).kind
			kinds[style] = kind
		}
		at, _ := quickAttr(tag, "r")
		place := parseRef(at)
		if kind == generalEntry || place.row < 1 || place.col < 1 {
			continue
		}
		number := math.NaN()
		if t, typed := quickAttr(tag, "t"); (!typed || t == "n") && !c.ends {
			for v, ok := s.next(); ok && (v.opens || localName(v.name) != "c"); v, ok = s.next() {
				if !v.opens || v.ends || localName(v.name) != "v" {
					continue
				}
				text, _, _ := bytes.Cut(data[v.end:], []byte("<"))
				if f, err := strconv.ParseFloat(strings.TrimSpace(string(text)), 64); err == nil {
					number = f
				}
			}
		}
		n.set(place.row-1, place.col-1, number, int32(style))
	}
}

// quickAttr is attrOf for the many tags that are written the usual way.
func quickAttr(tag []byte, name string) (string, bool) {
	if i := bytes.Index(tag, []byte(" "+name+`="`)); i >= 0 {
		value, _, _ := bytes.Cut(tag[i+len(name)+3:], []byte(`"`))
		return string(value), true
	}
	if bytes.ContainsAny(tag, "'\t\r\n") || bytes.Contains(tag, []byte(" =")) || bytes.Contains(tag, []byte("= ")) {
		return attrOf(tag, name)
	}
	return "", false
}

func (n *Numbers) set(row, col int, number float64, style int32) {
	c := n.columns[col]
	if c == nil {
		c = &numberColumn{}
		n.columns[col] = c
	}
	for len(c.numbers) <= row {
		c.numbers, c.styles = append(c.numbers, math.NaN()), append(c.styles, 0)
	}
	c.numbers[row], c.styles[row] = number, style
}

func (n *Numbers) cell(row, col int) (number float64, style int32) {
	c := n.columns[col]
	if c == nil || row < 0 || row >= len(c.numbers) {
		return math.NaN(), 0
	}
	return c.numbers[row], c.styles[row]
}

// At is the number in the cell at row and column, and whether its format
// makes a date or a time of it. ok is false for any other cell, which is as
// it shows.
func (n *Numbers) At(row, col int) (number float64, date, ok bool) {
	number, style := n.cell(row, col)
	if style == 0 || math.IsNaN(number) {
		return 0, false, false
	}
	return number, n.format(style).kind == dateEntry, true
}

// Edited is At for a cell that an edit, its own or one a formula reads,
// made show shown. value is the cell's own edit, or "".
func (n *Numbers) Edited(row, col int, value, shown string) (number float64, date, ok bool) {
	_, style := n.cell(row, col)
	if style == 0 {
		return 0, false, false
	}
	format := n.format(style)
	if value == "" || strings.HasPrefix(value, "=") {
		// Only what a formula shows is known.
		if value, ok = n.entries.parse(format, shown); !ok {
			return 0, false, false
		}
	}
	if !isNumberEdit(value, false, false) {
		return 0, false, false
	}
	number, err := strconv.ParseFloat(value, 64)
	return number, format.kind == dateEntry, err == nil
}

func (n *Numbers) format(style int32) entryFormat {
	n.entries.mu.Lock()
	defer n.entries.mu.Unlock()
	return n.entries.byStyle[int(style)]
}
