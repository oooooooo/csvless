package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// previewPendingText stands in for an edited formula's result while it is
// being calculated.
const previewPendingText = "calculating…"

// waitingStatus says an action waits for formulas' results.
const waitingStatus = "calculating formulas…"

// previewResultMsg carries a formula preview the Previewer finished.
type previewResultMsg struct {
	result xlsxindex.PreviewResult
}

// waitingAction is something that needs formulas' results and runs
// once they are in (see waitForPreview), unless what it was asked for no
// longer exists: the sheet changed (sheetGen), or, when viewGen is not
// -1, the rows on screen did (viewGen, as a scan's own result checks).
type waitingAction struct {
	sheetGen, viewGen int
	run               func() tea.Cmd
	// copy marks a waiting y, which a later y replaces.
	copy bool
}

// computedValue is what data row dr, column col of the sheet on screen
// shows because the edits reach the formula behind it, if they do. ok is
// false for any other cell, and for an edited one (see previewOverlayValue).
// While that is being calculated, a cell shows what it did before.
func (m *Model) computedValue(dr, col int) (value string, ok bool) {
	computed := m.computed[m.sheetIndex]
	if computed == nil || m.shownEdits().Has(dr, col) {
		return "", false
	}
	return computed.Get(dr, col)
}

// previewOverlayValue is cellValue's and preparedRow's shared resolution
// for a raw overlay value at data row dr, column col: an xlsx edit that is
// a number shows in the cell's number format, as it will once saved, and one
// starting with "=" shows what it calculates to, not the "=..." text, so
// a formula typed into a cell visibly became a calculation. While it is
// being calculated it shows previewPendingText. A CRLF shows as an LF, as in
// a cell read from the file. It falls back to the raw
// text for a plain CSV session, a value that isn't formula-shaped, or a
// formula that failed to calculate: better to show what was typed than
// nothing.
func (m *Model) previewOverlayValue(dr, col int, raw string) string {
	if m.workbook == nil {
		return withLF(raw)
	}
	if !strings.HasPrefix(raw, "=") {
		return withLF(m.workbook.ShownEdit(m.sheetIndex, dr, col, m.headerRows, raw))
	}
	if !m.previewReady() {
		return previewPendingText
	}
	if v, ok := m.previewValues[xlsxindex.PreviewCell{Sheet: m.sheetIndex, Row: dr, Col: col}]; ok && v.Err == nil {
		return v.Value
	}
	return raw
}

// previewPending reports whether what data row dr, column col shows may
// change once the edits' results are in: which formulas they reach is not
// known before.
func (m *Model) previewPending(dr, col int) bool {
	if m.workbook == nil || m.previewReady() {
		return false
	}
	v, ok := m.shownEdits().Get(dr, col)
	return !ok || strings.HasPrefix(v, "=")
}

// previewReady reports whether previewValues belong to the edits as they
// are now.
func (m *Model) previewReady() bool {
	return m.workbook == nil || m.previewValuesKey == m.editsKey()
}

// editsKey identifies the state of every sheet's edits: each overlay that
// holds any and its revision. A formula preview depends on all of them,
// on any sheet. Which sheet is on screen is not part of it, and neither
// is an empty overlay (a sheet visited for the first time gets one), so
// switching sheets calculates nothing again.
func (m *Model) editsKey() string {
	sheets := make([]int, 0, len(m.sheetOverlays)+1)
	for i := range m.sheetOverlays {
		sheets = append(sheets, i)
	}
	sheets = append(sheets, m.sheetIndex)
	slices.Sort(sheets)
	var b strings.Builder
	for _, i := range sheets {
		ov := m.overlay
		if i != m.sheetIndex {
			ov = m.sheetOverlays[i]
		}
		if ov.Len() > 0 {
			fmt.Fprintf(&b, "%d:%p:%d;", i, ov, ov.Rev())
		}
	}
	return b.String()
}

// syncRowCache drops every cached row once the edits or their formula
// results have changed: a formula's result can depend on any edited
// cell, not just its own row's, and a row prepared while its formula was
// being calculated holds the placeholder.
func (m *Model) syncRowCache() {
	if m.workbook == nil {
		return
	}
	key := m.editsKey() + "|" + m.previewValuesKey
	if key == m.rowCacheKey {
		return
	}
	m.rowCacheKey = key
	m.rowCache = make(map[int]shownRow)
}

// requestPreview asks for the formulas of every sheet that the edits reach
// to be calculated, once per change of the edits. That can take seconds in
// a large workbook (see xlsxindex.Previewer), so it runs in the
// background; meanwhile an edited formula shows previewPendingText, the
// other cells what they did, and the footer says so. The returned command
// receives the result, or runs what was waiting when nothing is edited.
func (m *Model) requestPreview() tea.Cmd {
	if m.workbook == nil {
		return nil
	}
	key := m.editsKey()
	if key == m.previewKey {
		return nil
	}
	m.previewKey = key
	m.previewGen++
	snap := m.previewSnapshot()
	if len(snap.Edits) == 0 {
		// Nothing to calculate: ready at once. A Previewer still working
		// on older edits is told, so its result is not taken for these.
		m.previewValues, m.computed, m.previewValuesKey = nil, nil, key
		if m.previewer != nil {
			m.previewer.Request(snap, m.previewGen)
		}
		return m.runWaiting()
	}
	var cmd tea.Cmd
	if m.previewer == nil {
		m.previewer = m.workbook.NewPreviewer()
		m.previewStop = make(chan struct{})
		cmd = m.waitPreview()
	}
	m.previewer.Request(snap, m.previewGen)
	return cmd
}

// previewSnapshot copies every sheet's edits, for the Previewer to read
// while the UI goes on editing.
func (m *Model) previewSnapshot() xlsxindex.PreviewSnapshot {
	snap := xlsxindex.PreviewSnapshot{HeaderRows: m.headerRows, Edits: map[xlsxindex.PreviewCell]string{}}
	add := func(sheet int, row, col int, v string) {
		snap.Edits[xlsxindex.PreviewCell{Sheet: sheet, Row: row, Col: col}] = v
	}
	for sheet, ov := range m.sheetOverlays {
		ov.Each(func(row, col int, v string) { add(sheet, row, col, v) })
	}
	m.overlay.Each(func(row, col int, v string) { add(m.sheetIndex, row, col, v) })
	return snap
}

// waitPreview receives the Previewer's next result, or nothing once Close
// stops it. Update arms it again after each result, so exactly one waits
// at a time.
func (m *Model) waitPreview() tea.Cmd {
	if m.previewer == nil {
		return nil
	}
	results, stop := m.previewer.Results(), m.previewStop
	return func() tea.Msg {
		select {
		case r := <-results:
			return previewResultMsg{result: r}
		case <-stop:
			return nil
		}
	}
}

// acceptPreview takes in a finished preview when it answers the latest
// request; one calculated from older edits is dropped. Rows and column
// widths measured with the placeholder are measured again, and what was
// waiting for the results runs.
func (m *Model) acceptPreview(r xlsxindex.PreviewResult) tea.Cmd {
	if r.Generation != m.previewGen {
		return nil
	}
	m.previewValues, m.previewValuesKey = r.Values, m.previewKey
	m.computed = map[int]*edits.Overlay{}
	for c, v := range r.Values {
		if m.computed[c.Sheet] == nil {
			m.computed[c.Sheet] = edits.New()
		}
		m.computed[c.Sheet].Set(c.Row, c.Col, v.Value)
	}
	if r.Err != nil {
		// Which formulas the edits reach may not be known, so those not
		// edited can't be told from the ones still right.
		m.setStatus(statusError, "formulas not calculated: %v", r.Err)
	}
	return m.runWaiting()
}

// pendingColumns reports the columns of the sheet on screen that hold an
// edited formula still being calculated, which shows previewPendingText;
// nil when there are none.
func (m *Model) pendingColumns() map[int]bool {
	if m.workbook == nil || m.previewReady() {
		return nil
	}
	var cols map[int]bool
	m.shownEdits().Each(func(_, col int, v string) {
		if strings.HasPrefix(v, "=") {
			if cols == nil {
				cols = map[int]bool{}
			}
			cols[col] = true
		}
	})
	return cols
}

// waitForPreview runs run once the formulas' results are in, and says
// so meanwhile. viewGen is -1 when run does not depend on the rows on
// screen.
func (m *Model) waitForPreview(viewGen int, run func() tea.Cmd) tea.Cmd {
	m.previewWaiting = append(m.previewWaiting, waitingAction{sheetGen: m.sheetGen, viewGen: viewGen, run: run})
	m.setStatus(statusNeutral, waitingStatus)
	return nil
}

// runWaiting runs what waitForPreview put off, once the results are in.
func (m *Model) runWaiting() tea.Cmd {
	if !m.previewReady() || len(m.previewWaiting) == 0 {
		return nil
	}
	waiting := m.previewWaiting
	m.previewWaiting = nil
	if m.statusMsg == waitingStatus {
		m.statusMsg = ""
	}
	var cmds []tea.Cmd
	for _, a := range waiting {
		if a.sheetGen != m.sheetGen || a.viewGen != -1 && a.viewGen != m.viewGen {
			continue
		}
		cmds = append(cmds, a.run())
	}
	return tea.Batch(cmds...)
}

// Close stops the clipboard's helpers still running (see stopClipboard),
// waits for the saves under way (see saveOrder.close), removes the temp
// file of an edit whose result never arrived, unless a text was written
// there (see KeptEdits), and stops the formula
// Previewer, waiting for it to close the workbooks it opened. Call it
// once the program has ended, before closing the file or workbook. quit
// ending cuts short the wait for the copies still to be made. Calling it
// again does nothing.
func (m *Model) Close(quit context.Context) {
	m.stopClipboard(quit)
	m.saves.close()
	m.keepEditFile()
	if m.previewer == nil {
		return
	}
	close(m.previewStop)
	_ = m.previewer.Close()
	m.previewer = nil
}
