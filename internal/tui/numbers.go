package tui

import (
	"strconv"
	"strings"

	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// cellNumbers are, for a scan, the numbers of the cells of an xlsx sheet
// that show theirs in a number format, which are no number to read: "$1,234"
// and "60%". Its zero value has none, as a CSV.
type cellNumbers struct {
	workbook   *xlsxindex.Workbook
	index      int
	headerRows int
	// edited are the cells the edits reach, by data row and column.
	edited map[[2]int]cellNumber
	sheet  *xlsxindex.Numbers // the others, once read
}

// cellNumber is what at gives for a cell.
type cellNumber struct {
	number   float64
	date, ok bool
}

// scanNumbers is the numbers for a scan that scanEdits is ready for.
func (m *Model) scanNumbers() cellNumbers {
	if m.workbook == nil {
		return cellNumbers{}
	}
	c := cellNumbers{workbook: m.workbook, index: m.sheetIndex, headerRows: m.headerRows, edited: map[[2]int]cellNumber{}}
	for at, v := range m.previewValues {
		if at.Sheet == m.sheetIndex {
			var n cellNumber
			n.number, n.date, n.ok = m.workbook.CalculatedNumber(v)
			c.edited[[2]int{at.Row, at.Col}] = n
		}
	}
	m.shownEdits().Each(func(row, col int, v string) {
		if !strings.HasPrefix(v, "=") {
			var n cellNumber
			n.number, n.date, n.ok = m.workbook.EditedNumber(m.sheetIndex, row, col, m.headerRows, v)
			c.edited[[2]int{row, col}] = n
		}
	})
	return c
}

// read reads the sheet's numbers, for at, unless stop reports true. It takes
// about a second for 300,000 cells, the first time.
func (c *cellNumbers) read(stop func() bool) (err error) {
	if c.workbook != nil {
		c.sheet, err = c.workbook.Numbers(c.index, stop)
	}
	return err
}

// scanFailed is the notice of a scan that couldn't read a workbook's numbers.
func (m *Model) scanFailed(err error) {
	m.setStatus(statusError, "can't read the cells' numbers: %v", err)
}

// at is the number of the cell in data row dr and column col, and whether
// it shows that as a date. ok is false for a cell that shows a number as it
// is, or has none.
func (c *cellNumbers) at(dr, col int) (number float64, date, ok bool) {
	if c.sheet == nil {
		return 0, false, false
	}
	if n, edited := c.edited[[2]int{dr, col}]; edited {
		return n.number, n.date, n.ok
	}
	return c.sheet.At(dr+c.headerRows, col)
}

// match is matchFilterOperator for a cell that shows field. "60%" is a
// number here.
func (c *cellNumbers) match(dr, col int, field, op, operand string) bool {
	number, date, ok := c.at(dr, col)
	if !ok || date {
		return matchFilterOperator(field, op, operand)
	}
	if op == "=" && matchFilterOperator(field, op, operand) {
		return true // as it shows
	}
	digits, percent := strings.CutSuffix(operand, "%")
	if percent {
		digits = strings.TrimSpace(digits) + "e-2"
	}
	target, ok := parseNumericField(digits)
	if !ok {
		return false
	}
	switch {
	case number < target:
		return holds(op, -1)
	case number > target:
		return holds(op, 1)
	}
	return holds(op, 0)
}

// wholeStats is the sum and the ends of a column of whole numbers, to the
// last digit: a float64 has 15 to 17, and an ID of 19 was shown as another.
type wholeStats struct {
	sum, min, max int64
	n             int
	not           bool // one that is not whole, or too large
}

func (w *wholeStats) add(field string, formatted bool) {
	if w.not {
		return
	}
	v, err := strconv.ParseInt(strings.ReplaceAll(strings.TrimSpace(field), ",", ""), 10, 64)
	if formatted || err != nil {
		w.not = true
		return
	}
	w.merge(wholeStats{sum: v, min: v, max: v, n: 1})
}

func (w *wholeStats) merge(o wholeStats) {
	switch {
	case o.n == 0 || w.not:
		w.not = w.not || o.not
	case w.n == 0:
		*w = o
	default:
		sum := w.sum + o.sum
		w.not = o.not || (sum > w.sum) != (o.sum > 0) // overflown
		w.sum, w.min, w.max, w.n = sum, min(w.min, o.min), max(w.max, o.max), w.n+o.n
	}
}

func (w *wholeStats) text(whole int64, f float64) string {
	if w.n > 0 && !w.not {
		return strconv.FormatInt(whole, 10)
	}
	return sumFooterNumber(f)
}

func (r *sumStats) sumText() string { return r.whole.text(r.whole.sum, r.sum) }
func (r *sumStats) minText() string { return r.whole.text(r.whole.min, r.min) }
func (r *sumStats) maxText() string { return r.whole.text(r.whole.max, r.max) }
