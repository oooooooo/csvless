package tui

import (
	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
)

// wrapAtOnce is how much of a cell V wraps to start with. An ordinary cell
// is wrapped whole, so that its number of lines is shown; a larger one is
// wrapped as far as it is scrolled.
const wrapAtOnce = 1 << 20

// expandedCell is the cell V shows, kept from one draw to the next: reading
// and wrapping a cell of hundreds of MB again for every key froze the
// screen (#70). ov keeps where the lines of a wrapped line start, too. The
// zero value holds nothing.
type expandedCell struct {
	// raw is the cell at row, col of file, as the file has it.
	file     *csvindex.File
	row, col int
	raw      string

	value   string // what the cell reads as, edits included
	text    string // value as shown
	width   int
	wrapped *layout.Wrapped // text at width; nil before the first draw
}

// expandedLines is the cell under the cursor wrapped for V, and whether it
// can be read. What the cell reads as is looked up each time: a sort, an
// edit or a formula's result may have changed it, or which cell it is.
func (m *Model) expandedLines() (lines *layout.Wrapped, ok bool) {
	e := &m.expanded
	dr := m.dataRow(m.row)
	value, ok := m.editedValue(dr, m.col)
	if !ok {
		row := dr + m.headerRows
		// HasRow finds a file cut short since the cell was read.
		if e.file != m.file || e.row != row || e.col != m.col || !m.file.HasRow(row) {
			*e = expandedCell{}
			raw, err := m.file.Cell(row, m.col)
			if err != nil {
				return nil, false
			}
			e.file, e.row, e.col, e.raw = m.file, row, m.col, raw
		}
		value = e.raw
	}

	// Comparing a huge value with itself takes no time: it is the same
	// string.
	if e.wrapped == nil || e.value != value {
		// ComposeVoicedKana here, not in cellValue: this is a display surface
		// (the same renderer-width bug the grid dodges via PrepareCell applies
		// to these lines too), but cellValue also seeds the editor and the
		// clipboard, which must keep the file's real bytes.
		// InertLines first: the cell's text is shown, never obeyed by the
		// terminal, with its line breaks kept (see layout.Inert).
		e.value, e.text = value, layout.ComposeVoicedKana(layout.InertLines(value))
		e.wrapped = nil
	}
	if width := max(m.width, 1); e.wrapped == nil || e.width != width {
		e.width, e.wrapped = width, layout.NewWrapped(e.text, width)
		e.wrapped.WrapStart(wrapAtOnce)
	}
	return e.wrapped, true
}
