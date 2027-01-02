package xlsxindex

import (
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// rowResult is what the cell in a column, 1-based, of some row shows.
type rowResult struct {
	col   int
	value string
}

// calculateMissing calculates the formulas the file holds no result of, by
// sheet and worksheet row, 1-based. One that can't be calculated, or maybe
// wrongly, shows itself, as after an edit (see PreviewValue).
//
// Asking excelize for one after the other as the rows are read would end the
// program on a long chain of formulas, each reading the next: see
// recalc.order.
func (wb *Workbook) calculateMissing() ([]map[int][]rowResult, error) {
	stop := func() bool {
		select {
		case <-wb.stop:
			return true
		default:
			return false
		}
	}
	book, err := wb.readFormulaBook(stop)
	if err != nil {
		return nil, err
	}
	rc := book.planMissing()
	finished, err := wb.runRecovering(rc, stop)
	if err == nil && !finished {
		return nil, errStopped
	}
	if err != nil {
		for i := range rc.nodes {
			rc.nodes[i].withheld = true
		}
	}
	values := map[PreviewCell]PreviewValue{}
	rc.publish(PreviewSnapshot{}, values)
	bySheet := make([]map[int][]rowResult, len(wb.names))
	for c, v := range values {
		if at := book.sheets[c.Sheet].cell(gridCell{c.Col + 1, c.Row + 1}); at != nil && at.kind == emptyText {
			continue // a result the file holds, of a formula that fills several cells
		}
		if bySheet[c.Sheet] == nil {
			bySheet[c.Sheet] = map[int][]rowResult{}
		}
		bySheet[c.Sheet][c.Row+1] = append(bySheet[c.Sheet][c.Row+1], rowResult{c.Col + 1, v.Value})
	}
	return bySheet, nil
}

// runRecovering is run, with a panic inside excelize as an error: a formula
// must not keep the workbook from opening.
func (wb *Workbook) runRecovering(rc *recalc, stop func() bool) (finished bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("calculating formulas: %v", r)
		}
	}()
	return wb.run(rc, stop, nil, nil)
}

// fillResults puts results into the empty cells of record, a row.
func fillResults(record []string, results []rowResult) []string {
	for _, r := range results {
		for len(record) < r.col {
			record = append(record, "")
		}
		if readsEmpty(record[r.col-1]) {
			record[r.col-1] = r.value
		}
	}
	return record
}

// readsEmpty reports whether v is what excelize reads an empty cell as:
// nothing, or the blanks an accounting format puts around a text.
func readsEmpty(v string) bool { return strings.Trim(v, " ") == "" }

// holdsEmptyFormula reports whether a cell in record, worksheet row row,
// that reads as empty holds a formula. Cells with a value skip the lookup,
// so a densely filled sheet pays nothing for it.
func holdsEmptyFormula(xf *excelize.File, sheet string, row int, record []string) bool {
	for i, v := range record {
		if !readsEmpty(v) {
			continue
		}
		formula, err := xf.GetCellFormula(sheet, gridCell{i + 1, row}.String())
		if err == nil && formula != "" {
			return true
		}
	}
	return false
}
