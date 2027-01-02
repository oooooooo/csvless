package tui

import (
	"strconv"
	"strings"

	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// cellNumbers are, for a scan, the numbers of the cells of an xlsx sheet
// that show theirs in a number format, which are no number to read: "$1,234"
// and "60%". Its zero value has none, as a CSV.
type cellNumbers struct {
	workbook   *xlsxindex.Workbook
	index      int
	headerRows int
	// entered are the edits, and shown what the cells they reach show.
	entered, shown *edits.Overlay
	sheet          *xlsxindex.Numbers // once read
}

// scanNumbers is the numbers for a scan that scanEdits is ready for.
func (m *Model) scanNumbers() cellNumbers {
	if m.workbook == nil {
		return cellNumbers{}
	}
	shown, _ := m.scanEdits()
	return cellNumbers{workbook: m.workbook, index: m.sheetIndex, headerRows: m.headerRows, entered: m.shownEdits().Clone(), shown: shown}
}

// read reads the sheet's numbers, for at. It takes as long as opening the
// sheet did, the first time.
func (c *cellNumbers) read() {
	if c.workbook != nil {
		c.sheet = c.workbook.Numbers(c.index)
	}
}

// at is the number of the cell in data row dr and column col, which shows
// shown, and whether that is as a date. ok is false for a cell that shows
// it, if it has one.
func (c *cellNumbers) at(dr, col int, shown string) (number float64, date, ok bool) {
	if c.sheet == nil {
		return 0, false, false
	}
	if c.shown.Has(dr, col) {
		entered, _ := c.entered.Get(dr, col)
		return c.sheet.Edited(dr+c.headerRows, col, entered, shown)
	}
	return c.sheet.At(dr+c.headerRows, col)
}

// match is matchFilterOperator for a cell that shows field. "60%" is a
// number here.
func (c *cellNumbers) match(dr, col int, field, op, operand string) bool {
	number, date, ok := c.at(dr, col, field)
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
