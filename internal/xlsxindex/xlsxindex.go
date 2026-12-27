// Package xlsxindex opens an .xlsx workbook and exposes each sheet as an
// ordinary csvindex.File, by serializing the sheet's cells into an
// equivalent in-memory CSV byte buffer and handing that to
// csvindex.OpenBytes. Every downstream consumer (internal/tui, sorting,
// searching, filtering, editing, saving) already knows how to work with a
// csvindex.File; representing a sheet as one, rather than inventing a
// second, parallel row-source abstraction, means none of that code needs to
// know xlsx exists at all.
package xlsxindex

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

// Workbook holds a parsed .xlsx file's sheets, loaded lazily: Open loads
// only the first sheet synchronously (see its doc for why even that isn't
// instant, unlike csvindex.Open on a plain CSV), then loads the rest, one
// at a time in workbook order, on a background goroutine — a human only
// ever looks at one sheet at a time, so there's nothing to gain from
// loading them concurrently, and doing so one at a time keeps whichever
// sheet is visited next (via gt/gT, in order) the one most likely to
// already be ready.
type Workbook struct {
	xf *excelize.File
	// src is the workbook file as it was opened, which every save starts
	// from (see Save and source); srcInfo is how Open found it.
	src     source
	srcInfo os.FileInfo
	names   []string
	visible []bool

	mu     sync.RWMutex
	sheets []*csvindex.File
	ready  []bool
	errs   []error

	sharedMu sync.Mutex
	shared   map[int]*sharedFormulas // see sharedFormulaAt

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

// Open reads path as an xlsx workbook and synchronously loads its first
// sheet, returning a Workbook once that sheet is ready to display. Loading
// the remaining sheets (if any) continues in the background; use Sheet to
// poll their readiness.
//
// Unlike csvindex.Open on a plain CSV, this is not instant regardless of
// file size: a sheet's cells only exist once excelize has decompressed and
// parsed that much of the underlying zipped XML, so there is no mmap-style
// shortcut to "show the first few hundred rows without touching the rest".
// The whole first sheet is read here before Open returns. This is an
// intentional, limited tradeoff (the same shape as the one Open documents
// for a Shift_JIS CSV's synchronous transcode): realistic xlsx workbooks
// are small next to the multi-GB CSVs this project is built to handle
// instantly, so paying the full parse cost of just the first sheet, once,
// up front is acceptable in exchange for not duplicating csvindex's
// incremental-scan machinery for a fundamentally different data shape.
func Open(path string) (*Workbook, error) {
	xf, src, srcInfo, err := openArchive(path)
	if err != nil {
		return nil, err
	}

	names := xf.GetSheetList()
	if len(names) == 0 {
		_ = xf.Close()
		_ = src.close()
		return nil, fmt.Errorf("%s: workbook has no sheets", path)
	}

	// Resolved once here, not queried live later: Excel's own hidden/
	// veryHidden state for a sheet doesn't change over the course of a
	// csvless session (nothing in this program can toggle it), so this is
	// the same "capture once at Open, treat as immutable" treatment names
	// itself already gets. A GetSheetVisible error (only possible for a
	// malformed sheet name, which GetSheetList itself wouldn't have
	// produced) defaults to visible rather than hidden — failing open, not
	// closed, since wrongly hiding a real sheet from gt/gT is worse than
	// wrongly leaving a genuinely hidden one reachable.
	visible := make([]bool, len(names))
	for i, name := range names {
		v, err := xf.GetSheetVisible(name)
		visible[i] = err != nil || v
	}

	wb := &Workbook{
		xf:      xf,
		src:     src,
		srcInfo: srcInfo,
		names:   names,
		visible: visible,
		sheets:  make([]*csvindex.File, len(names)),
		ready:   make([]bool, len(names)),
		errs:    make([]error, len(names)),
		stop:    make(chan struct{}),
	}

	first, err := wb.loadSheet(0)
	if err != nil {
		_ = xf.Close()
		_ = src.close()
		return nil, fmt.Errorf("%s: sheet %q: %w", path, names[0], err)
	}
	wb.sheets[0] = first
	wb.ready[0] = true

	if len(names) > 1 {
		wb.wg.Go(wb.loadRest)
	}

	return wb, nil
}

// loadSheet reads sheet index i's cells (via excelize's streaming row
// reader, so a large sheet isn't held twice over in memory along the way)
// and serializes them as CSV, then hands that buffer to csvindex.OpenBytes.
// The delimiter is fixed at ',' rather than auto-detected: this CSV's own
// writer chose it, so there's nothing to sniff, and skipping
// csvindex.DetectDelimiter avoids it ever second-guessing a sheet whose
// data happens to be dense with some other punctuation.
func (wb *Workbook) loadSheet(i int) (*csvindex.File, error) {
	content, err := wb.sheetToCSV(i)
	if err != nil {
		return nil, err
	}
	return csvindex.OpenBytes(content, csvindex.Options{Delimiter: ','})
}

// loadRest loads every sheet after the first, one at a time and in
// workbook order, publishing each as it finishes so Sheet can observe
// partial progress rather than only an all-or-nothing result.
func (wb *Workbook) loadRest() {
	for i := 1; i < len(wb.names); i++ {
		select {
		case <-wb.stop:
			return
		default:
		}

		file, err := wb.loadSheet(i)

		wb.mu.Lock()
		if err != nil {
			wb.errs[i] = fmt.Errorf("sheet %q: %w", wb.names[i], err)
		} else {
			wb.sheets[i] = file
		}
		wb.ready[i] = true
		wb.mu.Unlock()
	}
}

// sheetToCSV reads sheet index i's rows via excelize's streaming iterator and
// writes them out as CSV into an in-memory buffer, so the result can be
// handed to csvindex.OpenBytes and reused as an ordinary csvindex.File from
// then on.
//
// Two gaps in the raw streamed values are patched up along the way, both
// found by writing small xlsx files and inspecting what Rows/Columns
// actually returned for them:
//
//  1. A formula cell with no cached result (common in xlsx files written by
//     something other than Excel/LibreOffice/Google Sheets, e.g. a script
//     using openpyxl, none of which are obligated to also compute and cache
//     a value) comes back as "". fillFormulaFallbacks recomputes those with
//     excelize's own formula engine, but not the ones whose result is an
//     empty text, which come back the same.
//  2. Every cell in a merged range except its top-left anchor comes back as
//     "" too (Excel only ever stores the anchor's value; merging discards
//     the rest, per MergeCell's own doc). fillMergedCells copies the
//     anchor's value across the rest of the range so every row remains
//     meaningful on its own once scrolled to, rather than looking like data
//     silently went missing.
func (wb *Workbook) sheetToCSV(i int) ([]byte, error) {
	xf, sheet := wb.xf, wb.names[i]
	rows, err := xf.Rows(sheet)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	merges, err := sheetMerges(xf, sheet)
	if err != nil {
		return nil, err
	}
	var activeMerges []activeMerge

	// Most sheets have no formula that reads as empty, and are read once.
	missing := sync.OnceValues(func() (map[gridCell]bool, error) { return wb.missingResults(i) })
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	cur := 0
	for rows.Next() {
		cur++
		record, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		if err := fillFormulaFallbacks(xf, sheet, cur, record, missing); err != nil {
			return nil, err
		}
		record, activeMerges = fillMergedCells(record, cur, merges, activeMerges)
		if err := w.Write(record); err != nil {
			return nil, err
		}
	}
	if err := rows.Error(); err != nil {
		return nil, err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fillFormulaFallbacks recomputes, in place, any cell in record (worksheet
// row wsRow, 1-based) that came back empty from Rows/Columns but actually
// holds a formula without a result, which missing has — see sheetToCSV's doc
// for why that combination happens. A result the file holds stays, as in
// openpyxl and Apache POI: excelize calculates some formulas wrong, such as
// IF(A3="","",A3*2) with an empty A3.
//
// Cells that already have a value skip the formula lookup entirely, so a
// normal, densely-populated sheet pays nothing extra here; the cost is
// bounded by how many cells are genuinely blank, an existing csv/xlsx
// scanning cost this project already tolerates (see Open's doc on paying
// the whole first sheet's parse cost up front).
//
// A cell that excelize's formula engine can't evaluate (not every Excel
// function is implemented) is left blank rather than failing the whole
// sheet load — a best-effort value is strictly better than not loading the
// workbook at all, and the sheet's other cells are unaffected either way.
func fillFormulaFallbacks(xf *excelize.File, sheet string, wsRow int, record []string, missing func() (map[gridCell]bool, error)) error {
	for i, v := range record {
		if v != "" {
			continue
		}
		cell, err := excelize.CoordinatesToCellName(i+1, wsRow)
		if err != nil {
			continue
		}
		formula, err := xf.GetCellFormula(sheet, cell)
		if err != nil || formula == "" {
			continue
		}
		cells, err := missing()
		if err != nil {
			return err
		}
		if !cells[gridCell{i + 1, wsRow}] {
			continue
		}
		if calc, err := xf.CalcCellValue(sheet, cell); err == nil {
			record[i] = calc
		}
	}
	return nil
}

// sheetMerge is one merged range, in 1-based worksheet coordinates
// (matching excelize's own CoordinatesToCellName/CellNameToCoordinates),
// normalized so col0/row0 is always the top-left corner. Excel itself
// always writes ranges this way, but nothing guarantees a workbook authored
// by some other tool does.
type sheetMerge struct {
	col0, row0, col1, row1 int
}

// activeMerge is a sheetMerge currently being applied to the rows between
// its anchor and its last row (see fillMergedCells), carrying the value
// that'll be copied across the rest of its range — the anchor cell's own
// value, captured once when the loop first reaches row0, after
// fillFormulaFallbacks has already resolved it in case the anchor is
// itself a cache-less formula cell.
type activeMerge struct {
	sheetMerge
	value string
}

// sheetMerges reads sheet's merged ranges once, up front, and converts each
// into 1-based coordinates. withoutValues=true skips excelize's own
// GetCellValue lookup per range (GetMergeCells' normal behavior): the value
// this package actually wants is read off record after fillFormulaFallbacks
// has run, not the raw cached value, so fetching it here would be wasted
// work.
func sheetMerges(xf *excelize.File, sheet string) ([]sheetMerge, error) {
	cells, err := xf.GetMergeCells(sheet, true)
	if err != nil {
		return nil, err
	}
	if len(cells) == 0 {
		return nil, nil
	}
	merges := make([]sheetMerge, 0, len(cells))
	for i := range cells {
		c0, r0, err := excelize.CellNameToCoordinates(cells[i].GetStartAxis())
		if err != nil {
			return nil, err
		}
		c1, r1, err := excelize.CellNameToCoordinates(cells[i].GetEndAxis())
		if err != nil {
			return nil, err
		}
		merges = append(merges, sheetMerge{
			col0: min(c0, c1), row0: min(r0, r1),
			col1: max(c0, c1), row1: max(r0, r1),
		})
	}
	return merges, nil
}

// fillMergedCells applies every merge that spans worksheet row wsRow to
// record — extending it if the merge reaches columns past what
// Rows/Columns returned for this row (a merge's non-anchor cells are simply
// absent from the underlying XML, same as any other trailing blank cell;
// see sheetToCSV's doc) — and returns the (possibly grown) record along
// with the still-open subset of active for the caller to carry into the
// next row.
//
// active is threaded through the row loop rather than recomputed from
// merges each time: merges is sorted by nothing in particular (workbook
// declaration order), so re-scanning all of it every row to ask "is my
// anchor row here" would cost more than tracking which ranges are
// currently open.
func fillMergedCells(record []string, wsRow int, merges []sheetMerge, active []activeMerge) ([]string, []activeMerge) {
	for _, m := range merges {
		if m.row0 != wsRow {
			continue
		}
		value := ""
		if m.col0-1 < len(record) {
			value = record[m.col0-1]
		}
		active = append(active, activeMerge{sheetMerge: m, value: value})
	}
	if len(active) == 0 {
		return record, active
	}

	for _, am := range active {
		if am.col1 > len(record) {
			grown := make([]string, am.col1)
			copy(grown, record)
			record = grown
		}
		for c := am.col0; c <= am.col1; c++ {
			if wsRow == am.row0 && c == am.col0 {
				continue // the anchor cell already holds its own value
			}
			record[c-1] = am.value
		}
	}

	kept := active[:0]
	for _, am := range active {
		if am.row1 > wsRow {
			kept = append(kept, am)
		}
	}
	return record, kept
}

// Save applies overlays — sheet index to its edits.Overlay, one entry per
// sheet with any unsaved edits (see internal/tui's sheetOverlays, which is
// where the caller assembles this from) — onto the underlying workbook and
// writes the whole thing to w. A sheet with no entry in overlays, or a nil
// one, is written back exactly as read: unlike a plain CSV, whose file
// holds only the one sheet on screen, an xlsx file holds every sheet
// together, so writing one back always means writing all of them, edited
// or not — there's no way to persist just the current sheet's edits
// without touching the file as a whole.
//
// headerRows converts an overlay's data-row indices (0-based, excluding
// any header row — see edits.Overlay's doc) back into worksheet rows: a
// sheet was serialized to CSV row for row, with no rows skipped or
// reordered (see sheetToCSV), so CSV row i is worksheet row i+1 (1-based),
// and data row dr is CSV row dr+headerRows. A value starting with "=" is
// written as a formula, as in Excel, whatever the cell held (internal/tui's
// startExternalEdit gives the editor a formula cell's formula, not its
// result, so one left as it was comes back as one). A plain number is
// written as a number, since SUM leaves out numbers stored as texts; what
// may be a code rather than a number stays a text, exactly as typed: a
// postal code with a zero in front, or anything in a cell that holds or is
// formatted as text (see isNumberEdit).
func (wb *Workbook) Save(w io.Writer, overlays map[int]*edits.Overlay, headerRows int) error {
	// A workbook of its own, read from the file as opened: writing the
	// edits into wb.xf instead kept them there, so a later save after U
	// still wrote an undone edit.
	xf, err := wb.withEdits(overlays, headerRows)
	if err != nil {
		return err
	}
	defer func() { _ = xf.Close() }()
	return xf.Write(w)
}

// withEdits opens a workbook of its own from the file as opened (see
// source) and writes overlays into it: what Save writes out.
func (wb *Workbook) withEdits(overlays map[int]*edits.Overlay, headerRows int) (*excelize.File, error) {
	var cells []cellEdit
	for sheetIdx, ov := range overlays {
		if ov == nil {
			continue
		}
		ov.Each(func(row, col int, value string) {
			cells = append(cells, cellEdit{PreviewCell{sheetIdx, row, col}, value})
		})
	}
	return wb.withCellEdits(cells, headerRows)
}

// cellEdit is one edited cell's new content.
type cellEdit struct {
	cell  PreviewCell
	value string
}

// withCellEdits opens a workbook of its own from the file as opened (see
// source) and writes edits into it, as Save writes them: a value starting
// with "=" as a formula, a number as one, anything else as text. It writes
// them sorted by sheet, row and column, so that edits which touch the same underlying
// cell (a merged range's cells, a shared formula's master and followers)
// always end the same way, for a save and a preview alike.
func (wb *Workbook) withCellEdits(cells []cellEdit, headerRows int) (*excelize.File, error) {
	slices.SortFunc(cells, func(a, b cellEdit) int { return a.cell.compare(b.cell) })
	for _, e := range cells {
		if e.cell.Sheet < 0 || e.cell.Sheet >= len(wb.names) {
			return nil, fmt.Errorf("sheet index %d out of range", e.cell.Sheet)
		}
	}
	xf, err := wb.src.open()
	if err != nil {
		return nil, err
	}
	// Write picks .xlsx or .xlsm framing (macros kept) from Path's
	// extension; source.open's /dev/fd/N has none.
	xf.Path = wb.xf.Path
	err = wb.prepareForEdits(xf, cells, headerRows)
	if err == nil {
		err = wb.applyCellEdits(xf, cells, headerRows)
	}
	if err != nil {
		_ = xf.Close()
		return nil, err
	}
	return xf, nil
}

// applyCellEdits writes cells, in order, into xf (see Save).
func (wb *Workbook) applyCellEdits(xf *excelize.File, cells []cellEdit, headerRows int) error {
	// Before any is written: two may be for the same merged range.
	numbers := make([]bool, len(cells))
	merges := map[int][]excelize.MergeCell{}
	for i, e := range cells {
		if e.cell.Sheet < 0 || e.cell.Sheet >= len(wb.names) {
			return fmt.Errorf("sheet index %d out of range", e.cell.Sheet)
		}
		if !isNumberEdit(e.value, false, false) {
			continue
		}
		_, known := merges[e.cell.Sheet]
		var err error
		if !known {
			merges[e.cell.Sheet], err = xf.GetMergeCells(wb.names[e.cell.Sheet], true)
		}
		if err == nil {
			numbers[i], err = isNumberIn(xf, wb.names[e.cell.Sheet], e, headerRows, merges[e.cell.Sheet])
		}
		if err != nil {
			return fmt.Errorf("sheet %q: %w", wb.names[e.cell.Sheet], err)
		}
	}
	for i, e := range cells {
		sheetName := wb.names[e.cell.Sheet]
		ref, err := CellRef(e.cell.Col, e.cell.Row, headerRows)
		if err == nil {
			if strings.HasPrefix(e.value, "=") {
				err = setFormula(xf, sheetName, ref, e.value)
			} else {
				if f, _ := xf.GetCellFormula(sheetName, ref); f != "" {
					nameCalcChainSheets(xf)
				}
				if numbers[i] {
					err = xf.SetCellDefault(sheetName, ref, e.value)
				} else {
					err = xf.SetCellStr(sheetName, ref, e.value)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("sheet %q: %w", sheetName, err)
		}
	}
	return nil
}

// isNumberIn reports whether e is to be written into xf, where formulas
// have no results left, as a number.
func isNumberIn(xf *excelize.File, sheet string, e cellEdit, headerRows int, merges []excelize.MergeCell) (bool, error) {
	ref, err := CellRef(e.cell.Col, e.cell.Row, headerRows)
	if err != nil {
		return false, err
	}
	at := gridCell{e.cell.Col + 1, e.cell.Row + headerRows + 1}
	for _, m := range merges {
		if r, ok := parseRange(m[0]); ok && at.in(r) {
			ref = m.GetStartAxis() // where the edit is written
		}
	}
	kind, err := xf.GetCellType(sheet, ref)
	if err != nil {
		return false, err
	}
	if kind == excelize.CellTypeSharedString || kind == excelize.CellTypeInlineString || kind == excelize.CellTypeFormula {
		if text, err := xf.GetCellValue(sheet, ref, excelize.Options{RawCellValue: true}); err != nil || text != "" {
			return false, err
		}
	}
	style, err := xf.GetCellStyle(sheet, ref)
	return err == nil && !isTextStyle(xf, style), err
}

// nameCalcChainSheets writes out the sheet of every entry in xf's list of
// formula cells, before one is removed. An entry may leave it out, meaning
// that of the entry before; excelize removes entries without regard to
// that, so the next one would lose its sheet, and one for the same cell of
// another sheet would go too. A list that can't be read is left to excelize.
func nameCalcChainSheets(xf *excelize.File) {
	if xf.CalcChain == nil {
		part, _ := xf.Pkg.Load("xl/calcChain.xml")
		data, _ := part.([]byte)
		data = bytes.ReplaceAll(data, []byte("http://purl.oclc.org/ooxml/spreadsheetml/main"),
			[]byte("http://schemas.openxmlformats.org/spreadsheetml/2006/main"))
		if err := newDecoder(bytes.NewReader(data)).Decode(&xf.CalcChain); err != nil {
			xf.CalcChain = nil
			return
		}
	}
	sheet := 0
	for i := range xf.CalcChain.C {
		c := &xf.CalcChain.C[i]
		if c.I == 0 {
			c.I = sheet
		}
		sheet = c.I
	}
}

// setFormula writes formula into a cell. SetCellFormula alone keeps what
// the cell held as the formula's stored result (a shared string's index,
// for text), which readers then show, so the cell is emptied first: its
// formula, then its value, since SetCellDefault panics on a shared formula
// that has no index.
//
// Removing a formula also takes the cell out of the workbook's calc chain,
// the list of its formula cells. The cell is about to hold a formula
// again, the search is slow in a long chain, and an entry may lean on the
// one before it for its sheet, so a stand-in chain takes the removal. It
// has one entry, for no cell: excelize drops the part when a chain empties.
func setFormula(xf *excelize.File, sheet, ref, formula string) error {
	chain := xf.CalcChain
	defer func() { xf.CalcChain = chain }()
	xf.CalcChain = nil
	if err := xml.Unmarshal([]byte(standInCalcChain), &xf.CalcChain); err != nil {
		return err
	}
	if err := xf.SetCellFormula(sheet, ref, ""); err != nil {
		return err
	}
	if err := xf.SetCellDefault(sheet, ref, ""); err != nil {
		return err
	}
	return xf.SetCellFormula(sheet, ref, formula)
}

const standInCalcChain = `<calcChain xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><c r="none"/></calcChain>`

// openArchive opens path with excelize, returning the opened file too
// (see Workbook.src). excelize.OpenFile on path itself would wait forever
// on a FIFO and accept a directory or device; csvindex.OpenRegular
// refuses those on the file it opened, and excelize then reads that same
// file (see openFirst).
func openArchive(path string) (xf *excelize.File, src source, info os.FileInfo, err error) {
	f, info, err := csvindex.OpenRegular(path)
	if err != nil {
		return nil, source{}, nil, err
	}
	xf, err = openFirst(f, info, path)
	if err != nil {
		_ = f.Close()
		return nil, source{}, nil, err
	}
	src, err = keepSource(f, info)
	if err != nil {
		_ = xf.Close()
		return nil, source{}, nil, err
	}
	xf.Path = path
	return xf, src, info, nil
}

// OpenedInfo is the workbook file as Open found it (see
// csvindex.File.OpenedInfo).
func (wb *Workbook) OpenedInfo() os.FileInfo { return wb.srcInfo }

// CellRef converts a data row/column — 0-based, the same indexing
// edits.Overlay and csvindex.File rows use — into the underlying
// worksheet's 1-based cell reference (e.g. "B3"). headerRows accounts for
// however many rows were consumed as the header before the data rows
// begin: a sheet was serialized to CSV row for row with nothing skipped or
// reordered (see sheetToCSV), so CSV row i is worksheet row i+1, and data
// row dr is CSV row dr+headerRows. Exported so internal/tui can show the
// same Excel-style reference in the footer (see Model.excelCellRef) that
// Save and FormulaAt already use to address the underlying worksheet.
func CellRef(col, dataRow, headerRows int) (string, error) {
	return excelize.CoordinatesToCellName(col+1, dataRow+headerRows+1)
}

// FormulaAt returns the formula behind sheet index sheetIdx's data row dr,
// column col — same 0-based indexing as CellRef/edits.Overlay — and
// whether that cell actually holds one. headerRows converts dr into the
// underlying worksheet row the same way Save does.
//
// The result is normalized to always start with "=": excelize's
// GetCellFormula returns the raw <f> element content, which per the OOXML
// spec omits the leading "=" that Excel's own formula bar shows (and that
// SetCellFormula happens not to strip back off if a caller passes one in,
// as this package's own tests do) — without normalizing here, whether a
// displayed formula has an "=" would depend on which tool wrote the file,
// which is a distinction users have no reason to know or care about.
//
// wb.xf stays open for the lifetime of the Workbook (see Close), so this is
// a plain lookup against already-parsed worksheet data. A sheet's shared
// formulas are the exception: excelize gets the text of their cells wrong
// (see shiftFormula), so they are read from the sheet's XML, once, the first
// time a formula of that sheet is asked for.
func (wb *Workbook) FormulaAt(sheetIdx, dr, col, headerRows int) (formula string, ok bool) {
	if sheetIdx < 0 || sheetIdx >= len(wb.names) {
		return "", false
	}
	cell, err := CellRef(col, dr, headerRows)
	if err != nil {
		return "", false
	}
	f, err := wb.xf.GetCellFormula(wb.names[sheetIdx], cell)
	if err != nil || f == "" {
		return "", false
	}
	if shared, ok := wb.sharedFormulaAt(sheetIdx, gridCell{col + 1, dr + headerRows + 1}); ok {
		f = shared
	}
	if !strings.HasPrefix(f, "=") {
		f = "=" + f
	}
	return f, true
}

// sharedFormulaAt is the formula of a cell that belongs to a shared
// formula. ok is false for any other cell, and when the sheet's XML can't
// be read.
func (wb *Workbook) sharedFormulaAt(sheetIdx int, at gridCell) (string, bool) {
	wb.sharedMu.Lock()
	defer wb.sharedMu.Unlock()
	sf, read := wb.shared[sheetIdx]
	if !read {
		sf, _ = wb.sharedFormulas(sheetIdx)
		if wb.shared == nil {
			wb.shared = map[int]*sharedFormulas{}
		}
		wb.shared[sheetIdx] = sf
	}
	if sf == nil {
		return "", false
	}
	f, ok, _ := sf.formula(sf.target(at))
	return f, ok
}

// Names returns the workbook's sheet names, in workbook order.
func (wb *Workbook) Names() []string {
	return append([]string(nil), wb.names...)
}

// Len returns the number of sheets in the workbook.
func (wb *Workbook) Len() int {
	return len(wb.names)
}

// Visible reports whether sheet index i is visible in Excel itself (not
// hidden or veryHidden) — see Open's doc for when this is resolved. i is
// assumed in range, matching every other index-taking method here.
func (wb *Workbook) Visible(i int) bool {
	return wb.visible[i]
}

// IndexOf returns sheet name's index (case-sensitive, matching how Excel
// itself treats sheet names), and whether it was found at all.
func (wb *Workbook) IndexOf(name string) (int, bool) {
	for i, n := range wb.names {
		if n == name {
			return i, true
		}
	}
	return 0, false
}

// Sheet returns sheet index i's File, and whether it's finished loading.
// ready is false while it's still being loaded in the background (see
// loadRest); file is nil in that case, and also if loading it failed, in
// which case err explains why. i is assumed in range (callers only ever
// derive it from Names/Len).
func (wb *Workbook) Sheet(i int) (file *csvindex.File, ready bool, err error) {
	wb.mu.RLock()
	defer wb.mu.RUnlock()
	return wb.sheets[i], wb.ready[i], wb.errs[i]
}

// Close stops any in-flight background sheet loading, waits for it to
// actually exit, then closes every sheet that did finish loading and the
// underlying workbook file. Mirrors csvindex.File.Close's shutdown
// ordering, and for the same reason: closing the workbook out from under a
// sheet load still in flight would be a use-after-close.
func (wb *Workbook) Close() error {
	wb.stopOnce.Do(func() { close(wb.stop) })
	wb.wg.Wait()

	wb.mu.Lock()
	defer wb.mu.Unlock()

	var firstErr error
	for _, f := range wb.sheets {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := wb.xf.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := wb.src.close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
