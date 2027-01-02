package xlsxindex

import (
	"bytes"
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Numbers are the numbers in a sheet's cells that have a number format. Such
// a cell shows "$1,234", "60%" or a date, which sorts as a text, and may show
// its number rounded.
type Numbers struct {
	columns map[int][]numberCell // by column, 0-based, then row
}

type numberCell struct {
	number float64
	row    int32 // 0-based
	date   bool
}

// Numbers reads those of sheet as it was opened. They are read once, when
// first asked for, and only the cells with a number format are kept. It
// gives up with ErrStopped once stop reports true, and fails with
// csvindex.ErrMoved if what is needed was not kept in memory and another
// program has written over the file.
func (wb *Workbook) Numbers(sheet int, stop func() bool) (*Numbers, error) {
	wb.numbersMu.Lock()
	defer wb.numbersMu.Unlock()
	if n := wb.numbers[sheet]; n != nil {
		return n, nil
	}
	data, err := wb.openedXML(sheet)
	if err != nil {
		return nil, err
	}
	n := &Numbers{columns: map[int][]numberCell{}}
	if !n.read(wb, tidied(data), stop) {
		return nil, ErrStopped
	}
	n.inOrder()
	filled := wb.filledMerges(sheet, nil)
	wb.mu.RLock()
	calculated := wb.calculated[sheet]
	wb.mu.RUnlock()
	for row, results := range calculated {
		for _, r := range results {
			if number, date, ok := wb.CalculatedNumber(r.PreviewValue); ok {
				n.add(row-1, r.col-1, number, date)
			}
		}
	}
	n.inOrder()
	// Apart, as At needs n in order.
	copies := &Numbers{columns: map[int][]numberCell{}}
	for from, r := range filled {
		number, date, ok := n.At(from.row-1, from.col-1)
		for row := r.r1; ok && row <= r.r2; row++ {
			for col := r.c1; col <= r.c2; col++ {
				if (gridCell{col, row}) != from {
					copies.add(row-1, col-1, number, date)
				}
			}
		}
	}
	for col, cells := range copies.columns {
		n.columns[col] = append(n.columns[col], cells...)
	}
	n.inOrder()
	if wb.numbers == nil {
		wb.numbers = map[int]*Numbers{}
	}
	wb.numbers[sheet] = n
	return n, nil
}

// openedXML is a sheet's XML as it was when the workbook was opened.
// excelize keeps it in memory, but for one of more than 16 MiB.
func (wb *Workbook) openedXML(sheet int) ([]byte, error) {
	wb.mu.RLock()
	part := wb.parts[sheet]
	wb.mu.RUnlock()
	if data, _ := wb.xf.Pkg.Load(part); data != nil {
		if data, ok := data.([]byte); ok && len(data) > 0 {
			return toUTF8(data)
		}
	}
	data, _, err := wb.sheetXML(sheet, "<")
	if moved := wb.changed(); moved != nil {
		return nil, moved
	}
	return data, err
}

func (n *Numbers) read(wb *Workbook, data []byte, stop func() bool) (finished bool) {
	kinds := map[int]entryKind{}
	s := tagScanner{data: data}
	tags := 0
	for c, ok := s.next(); ok; c, ok = s.next() {
		if tags++; tags%4096 == 0 && stop() {
			return false
		}
		if !c.opens || c.ends || localName(c.name) != "c" {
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
		if t, typed := quickAttr(tag, "t"); kind == generalEntry || place.row < 1 || place.col < 1 || typed && t != "n" {
			continue
		}
		for v, ok := s.next(); ok && (v.opens || localName(v.name) != "c"); v, ok = s.next() {
			if !v.opens || v.ends || localName(v.name) != "v" {
				continue
			}
			text, _, _ := bytes.Cut(data[v.end:], []byte("<"))
			if f, err := strconv.ParseFloat(strings.TrimSpace(string(text)), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				n.add(place.row-1, place.col-1, f, kind == dateEntry)
			}
		}
	}
	return true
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

func (n *Numbers) add(row, col int, number float64, date bool) {
	n.columns[col] = append(n.columns[col], numberCell{number, int32(row), date})
}

// inOrder sorts what add added, for At.
func (n *Numbers) inOrder() {
	byRow := func(a, b numberCell) int { return cmp.Compare(a.row, b.row) }
	for _, cells := range n.columns {
		if !slices.IsSortedFunc(cells, byRow) {
			slices.SortStableFunc(cells, byRow)
		}
	}
}

// At is the number in the cell at row and column, and whether its format
// makes a date or a time of it. ok is false for any other cell, which is as
// it shows.
func (n *Numbers) At(row, col int) (number float64, date, ok bool) {
	cells := n.columns[col]
	i, ok := slices.BinarySearchFunc(cells, row, func(c numberCell, row int) int { return cmp.Compare(int(c.row), row) })
	if !ok {
		return 0, false, false
	}
	return cells[i].number, cells[i].date, true
}

// EditedNumber is Numbers.At for a cell edited to value, which is no formula.
func (wb *Workbook) EditedNumber(sheet, dr, col, headerRows int, value string) (number float64, date, ok bool) {
	if !isNumberEdit(value, false, false) {
		return 0, false, false
	}
	format, _, ok := wb.entryOf(sheet, dr, col, headerRows)
	if !ok || format.kind == generalEntry {
		return 0, false, false
	}
	number, err := strconv.ParseFloat(value, 64)
	return number, format.kind == dateEntry, err == nil
}

// CalculatedNumber is Numbers.At for a cell that shows v.
func (wb *Workbook) CalculatedNumber(v PreviewValue) (number float64, date, ok bool) {
	if v.number == "" {
		return 0, false, false
	}
	number, err := strconv.ParseFloat(v.number, 64)
	return number, wb.entries.of(wb.xf, v.style).kind == dateEntry, err == nil
}

// keepsDigits reports whether s is a number that is written the same once
// read: no more digits than a float64 has, and no zero in front.
func keepsDigits(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && strconv.FormatFloat(f, 'f', -1, 64) == s
}
