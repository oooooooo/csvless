package xlsxindex

import (
	"reflect"

	"github.com/xuri/excelize/v2"
)

// cellStyle is the style of the cell at ref, and whether it is a bare one:
// one that holds something and has no style, which is then that of no format.
// Only a cell that holds nothing takes the style of its row or column, where
// excelize's GetCellStyle gives it to both.
func cellStyle(xf *excelize.File, sheet, ref string) (style int, bare bool, err error) {
	if style, err = xf.GetCellStyle(sheet, ref); err != nil || style == 0 {
		return style, false, err
	}
	col, row, err := excelize.CellNameToCoordinates(ref)
	if err != nil {
		return 0, false, err
	}
	// Nothing else tells the two apart: excelize has no function for a
	// cell's own style, and GetCellStyle has just read the sheet. The types
	// are not exported, but all fields of these are.
	part := reflect.ValueOf(xf).Elem().FieldByName("sheetMap").MapIndex(reflect.ValueOf(sheet))
	if !part.IsValid() {
		return style, false, nil
	}
	ws, ok := xf.Sheet.Load(part.String())
	if !ok {
		return style, false, nil
	}
	c := reflect.ValueOf(ws).Elem().FieldByName("SheetData").FieldByName("Row").Index(row - 1).FieldByName("C").Index(col - 1)
	holds := c.FieldByName("V").String() != "" || !c.FieldByName("F").IsNil() || !c.FieldByName("IS").IsNil()
	if holds && c.FieldByName("S").Int() == 0 {
		return 0, true, nil
	}
	return style, false, nil
}
