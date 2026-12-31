package xlsxindex

import (
	"bytes"
	"cmp"
	"slices"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// Only the first cell of a merged range holds its value. Showing it in the
// others too, as qsv's --fill-merged does, keeps every row meaningful on
// its own once scrolled to. Two limits keep a small workbook from taking
// all the memory there is (#15): a range is filled no further than the
// columns and rows the sheet uses, as in qsv, and all the filling of a
// sheet may add to its CSV no more than mergeFillRatio times its size,
// plus what is left of mergeFillSpare, which the workbook's sheets share.
// A range past that keeps its value in the first cell only, as Excel and
// LibreOffice show it: one filled part of the way would look like data.
const (
	mergeFillRatio = 4
	mergeFillSpare = 8 << 20
	// mergeFillCell is the least a filled cell counts for, however short:
	// a Previewer's result is kept by cell.
	mergeFillCell = 8
)

// mergeFill is a merged range to fill, limited to the cells in use, and the
// value of its first cell, as the CSV has it.
type mergeFill struct {
	cellRange
	value []byte
}

// sheetMerges is sheet's merged ranges by row, then column. excelize joins
// those that overlap.
func sheetMerges(xf *excelize.File, sheet string) ([]cellRange, error) {
	// true: without the values, which the CSV has calculated ones among.
	cells, err := xf.GetMergeCells(sheet, true)
	if err != nil {
		return nil, err
	}
	merges := make([]cellRange, 0, len(cells))
	for i := range cells {
		c1, r1, err := excelize.CellNameToCoordinates(cells[i].GetStartAxis())
		if err != nil {
			return nil, err
		}
		c2, r2, err := excelize.CellNameToCoordinates(cells[i].GetEndAxis())
		if err != nil {
			return nil, err
		}
		merges = append(merges, cellRange{min(c1, c2), min(r1, r2), max(c1, c2), max(r1, r2)})
	}
	slices.SortFunc(merges, func(a, b cellRange) int {
		return cmp.Or(cmp.Compare(a.r1, b.r1), cmp.Compare(a.c1, b.c1))
	})
	return merges, nil
}

// fillMerges is content, a sheet's CSV of at most width columns, with its
// merged ranges filled, and those that were, by their first cell. spare is
// what is left of mergeFillSpare. It copies the CSV's own bytes: decoding
// and writing them again would drop a CR.
func fillMerges(content []byte, width int, merges []cellRange, spare *int) ([]byte, map[gridCell]cellRange) {
	if len(merges) == 0 {
		return content, nil
	}
	rows := csvindex.Scan(content)
	fills, added := planFills(content, rows, width, merges, spare)
	if len(fills) == 0 {
		return content, nil
	}
	filled := make(map[gridCell]cellRange, len(fills))
	for _, m := range fills {
		filled[gridCell{m.c1, m.r1}] = m.cellRange
	}

	var out bytes.Buffer
	out.Grow(len(content) + added)
	var open []mergeFill // those with cells in this row
	for i := range rows {
		n := i + 1
		for len(fills) > 0 && fills[0].r1 == n {
			open, fills = append(open, fills[0]), fills[1:]
		}
		line := lineOf(content, rows, i)
		if len(open) == 0 {
			out.Write(line)
			out.WriteByte('\n')
			continue
		}
		fields := csvFields(line)
		for _, m := range open {
			for len(fields) < m.c2 && len(m.value) > 0 {
				fields = append(fields, nil)
			}
			for c := m.c1; c <= min(m.c2, len(fields)); c++ {
				fields[c-1] = m.value
			}
		}
		for j, f := range fields {
			if j > 0 {
				out.WriteByte(',')
			}
			out.Write(f)
		}
		out.WriteByte('\n')
		open = slices.DeleteFunc(open, func(m mergeFill) bool { return m.r2 == n })
	}
	return out.Bytes(), filled
}

// lineOf is row i of content, which csv.Writer wrote, without its newline.
func lineOf(content []byte, rows []csvindex.Row, i int) []byte {
	end := len(content)
	if i+1 < len(rows) {
		end = int(rows[i+1].Offset())
	}
	return bytes.TrimSuffix(content[rows[i].Offset():end], []byte{'\n'})
}

// csvFields splits line, which csv.Writer wrote, into its fields as they
// are, quotes included. A blank line has none.
func csvFields(line []byte) [][]byte {
	if len(line) == 0 {
		return nil
	}
	var fields [][]byte
	start, quoted := 0, false
	for i, b := range line {
		switch {
		case b == '"':
			quoted = !quoted // twice for a quote inside the field
		case b == ',' && !quoted:
			fields = append(fields, line[start:i])
			start = i + 1
		}
	}
	return append(fields, line[start:])
}

// countFields is len(csvFields(line)), without making them.
func countFields(line []byte) int {
	if len(line) == 0 {
		return 0
	}
	n, quoted := 1, false
	for _, b := range line {
		if b == '"' {
			quoted = !quoted
		} else if b == ',' && !quoted {
			n++
		}
	}
	return n
}

// planFills chooses which of merges to fill, and about how many bytes that
// adds.
func planFills(content []byte, rows []csvindex.Row, width int, merges []cellRange, spare *int) (fills []mergeFill, added int) {
	left := mergeFillRatio*int64(len(content)) + int64(*spare)
	var widths []int    // each row's columns, once filled
	var fields [][]byte // of row fieldsRow, where the ranges being looked at start
	fieldsRow := 0
	for _, m := range merges {
		m.c2, m.r2 = min(m.c2, width), min(m.r2, len(rows))
		if m.c1 > m.c2 || m.r1 > m.r2 || m.c1 == m.c2 && m.r1 == m.r2 {
			continue
		}
		if widths == nil {
			widths = make([]int, len(rows))
			for i := range rows {
				widths[i] = countFields(lineOf(content, rows, i))
			}
		}
		if fieldsRow != m.r1 {
			fields, fieldsRow = csvFields(lineOf(content, rows, m.r1-1)), m.r1
		}
		var value []byte
		if m.c1 <= len(fields) {
			value = fields[m.c1-1]
		}
		cells := int64(m.c2-m.c1+1) * int64(m.r2-m.r1+1)
		cost := cells * int64(max(len(value)+1, mergeFillCell))
		// The commas of the rows it makes longer.
		for r := m.r1; r <= m.r2 && cost <= left && len(value) > 0; r++ {
			cost += int64(max(0, m.c2-widths[r-1]))
		}
		if cost > left {
			continue
		}
		left -= cost
		added += int(cost)
		for r := m.r1; r <= m.r2 && len(value) > 0; r++ {
			widths[r-1] = max(widths[r-1], m.c2)
		}
		fills = append(fills, mergeFill{m, value})
	}
	*spare = int(min(int64(*spare), left))
	return fills, added
}

// MergeHome is the cell an edit of data row dr, column col of sheet belongs
// to: for one in a merged range, which is a single cell in the file, the
// range's first. If that is in a header row, which an edit can't name, it
// is the range's first in a data row, and a save writes it to the range all
// the same. The sheet must have loaded.
func (wb *Workbook) MergeHome(sheet, dr, col, headerRows int) (row, column int) {
	if r, ok := wb.mergeAt(sheet, dr, col, headerRows); ok {
		return max(r.r1-headerRows-1, 0), r.c1 - 1
	}
	return dr, col
}

// MergeShown calls fn for each data cell that shows the value of the merged
// range that data row dr, column col of sheet is in (see fillMerges), and
// reports whether there are any.
func (wb *Workbook) MergeShown(sheet, dr, col, headerRows int, fn func(row, column int)) bool {
	r, ok := wb.mergeAt(sheet, dr, col, headerRows)
	if !ok {
		return false
	}
	wb.mu.RLock()
	r, ok = wb.filled[sheet][gridCell{r.c1, r.r1}]
	wb.mu.RUnlock()
	for row := max(r.r1-headerRows-1, 0); ok && row < r.r2-headerRows; row++ {
		for column := r.c1 - 1; column < r.c2; column++ {
			fn(row, column)
		}
	}
	return ok
}

func (wb *Workbook) mergeAt(sheet, dr, col, headerRows int) (cellRange, bool) {
	wb.mu.RLock()
	defer wb.mu.RUnlock()
	at := gridCell{col + 1, dr + headerRows + 1}
	for _, r := range wb.merges[sheet] {
		if at.in(r) {
			return r, true
		}
	}
	return cellRange{}, false
}
