package tui

import "github.com/oooooooo/csvless/internal/edits"

// An xlsx sheet's merged range is one cell in the file, and the grid shows
// its value in each of its cells (see xlsxindex's fillMerges). So an edit of
// any of them is kept once, as that of the range's first cell, the one
// LibreOffice moves the cursor to: kept by cell, two would be written one
// over the other, and the one made last could be the one lost.

// editHome is the cell the overlay keeps an edit of data row dr, column col
// of sheet under.
func (m *Model) editHome(sheet, dr, col int) (row, column int) {
	if m.workbook == nil {
		return dr, col
	}
	return m.workbook.MergeHome(sheet, dr, col, m.headerRows)
}

// shownEdits is the edits of the sheet on screen by the cells that show
// them: the overlay, with a merged range's edit in each cell the grid shows
// its value in. What a cell reads as is looked up in it, and what is
// counted, undone and saved in the overlay.
func (m *Model) shownEdits() *edits.Overlay {
	if m.workbook == nil || m.overlay.Len() == 0 {
		return m.overlay
	}
	s := &m.shown
	if s.of == m.overlay && s.rev == m.overlay.Rev() && s.sheet == m.sheetIndex {
		return s.edits
	}
	*s = shownEdits{of: m.overlay, rev: m.overlay.Rev(), sheet: m.sheetIndex, edits: m.overlay}
	m.overlay.Each(func(row, col int, v string) {
		m.workbook.MergeShown(m.sheetIndex, row, col, m.headerRows, func(row, col int) {
			if s.edits == m.overlay {
				s.edits = m.overlay.Clone()
			}
			s.edits.Set(row, col, v)
		})
	})
	return s.edits
}

// shownEdits is what Model.shownEdits made last, and of what.
type shownEdits struct {
	of         *edits.Overlay
	rev, sheet int
	edits      *edits.Overlay
}
