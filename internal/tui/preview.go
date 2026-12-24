package tui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// previewPendingText stands in for an edited formula's result while it is
// being calculated.
const previewPendingText = "calculating…"

// waitingStatus says an action waits for edited formulas' results.
const waitingStatus = "calculating formulas…"

// previewResultMsg carries a formula preview the Previewer finished.
type previewResultMsg struct {
	result xlsxindex.PreviewResult
}

// waitingAction is something that needs edited formulas' results and runs
// once they are in (see waitForPreview), unless what it was asked for no
// longer exists: the sheet changed (sheetGen), or, when viewGen is not
// -1, the rows on screen did (viewGen, as a scan's own result checks).
type waitingAction struct {
	sheetGen, viewGen int
	run               func() tea.Cmd
	// copy marks a waiting y, which a later y replaces.
	copy bool
}

// previewOverlayValue is cellValue's and preparedRow's shared resolution
// for a raw overlay value at data row dr, column col: an xlsx edit
// starting with "=" shows what it calculates to, not the "=..." text, so
// a formula typed into a cell visibly became a calculation. While it is
// being calculated it shows previewPendingText. It falls back to the raw
// text for a plain CSV session, a value that isn't formula-shaped, or a
// formula that failed to calculate: better to show what was typed than
// nothing.
func (m *Model) previewOverlayValue(dr, col int, raw string) string {
	if m.workbook == nil || !strings.HasPrefix(raw, "=") {
		return raw
	}
	if !m.previewReady() {
		return previewPendingText
	}
	if v, ok := m.previewValues[xlsxindex.PreviewCell{Sheet: m.sheetIndex, Row: dr, Col: col}]; ok && v.Err == nil {
		return v.Value
	}
	return raw
}

// previewPending reports whether data row dr, column col holds an edited
// formula whose result is not in yet.
func (m *Model) previewPending(dr, col int) bool {
	if m.workbook == nil || m.previewReady() {
		return false
	}
	v, ok := m.overlay.Get(dr, col)
	return ok && strings.HasPrefix(v, "=")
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

// requestPreview asks for the edited formulas of every sheet to be
// calculated, once per change of the edits. Calculating means opening the
// workbook again with the edits written in (see xlsxindex.Previewer),
// which takes about 220 ms for 100,000 cells, so it runs in the
// background; the grid shows previewPendingText meanwhile. The returned
// command receives the result, or runs what was waiting when nothing
// needs calculating.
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
	if !hasFormula(snap) {
		// Nothing to calculate: ready at once. A Previewer still working
		// on older edits is told, so its result is not taken for these.
		m.previewValues, m.previewValuesKey = nil, key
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

func hasFormula(snap xlsxindex.PreviewSnapshot) bool {
	for _, v := range snap.Edits {
		if strings.HasPrefix(v, "=") {
			return true
		}
	}
	return false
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
	m.overlay.Each(func(_, col int, v string) {
		if strings.HasPrefix(v, "=") {
			if cols == nil {
				cols = map[int]bool{}
			}
			cols[col] = true
		}
	})
	return cols
}

// waitForPreview runs run once edited formulas' results are in, and says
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
// file of an edit whose result never arrived, and stops the formula
// Previewer, waiting for it to close the workbooks it opened. Call it
// once the program has ended, before closing the file or workbook. quit
// ending cuts short the wait for the copies still to be made. Calling it
// again does nothing.
func (m *Model) Close(quit context.Context) {
	m.stopClipboard(quit)
	m.saves.close()
	if m.editPath != "" {
		_ = os.Remove(m.editPath)
		m.editPath = ""
	}
	if m.previewer == nil {
		return
	}
	close(m.previewStop)
	_ = m.previewer.Close()
	m.previewer = nil
}
