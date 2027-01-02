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
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/xml"
	"errors"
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
	filled []map[gridCell]cellRange // by sheet, see filledMerges
	merges [][]cellRange            // by sheet, see MergeHome

	// loaded, by sheet, is closed once that one has been, or has failed to.
	loaded []chan struct{}
	// mergeSpare is what is left of mergeFillSpare. Sheets load one at a
	// time.
	mergeSpare int

	sharedMu sync.Mutex
	shared   map[int]*sharedFormulas // see sharedFormulaAt

	entries entryFormats

	numbersMu sync.Mutex
	numbers   map[int]*Numbers // see Numbers

	// archived is the archive's as opened, see changed.
	archived []zip.FileHeader

	// calcMissing is calculateMissing, run once, when a sheet needs it.
	calcMissing func() ([]map[int][]rowResult, error)

	parts      []string              // the sheets' names in the archive, by sheet
	calculated []map[int][]rowResult // by sheet, those its rows show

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

	names, err := worksheets(xf, src)
	if err == nil && len(names) == 0 {
		err = errors.New("workbook has no worksheets")
	}
	if err != nil {
		_ = xf.Close()
		_ = src.close()
		return nil, fmt.Errorf("%s: %w", path, err)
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
		filled:  make([]map[gridCell]cellRange, len(names)),
		merges:  make([][]cellRange, len(names)),
		stop:    make(chan struct{}),
		loaded:  make([]chan struct{}, len(names)),

		parts:      make([]string, len(names)),
		calculated: make([]map[int][]rowResult, len(names)),

		mergeSpare: mergeFillSpare,
	}

	for i := range wb.loaded {
		wb.loaded[i] = make(chan struct{})
	}
	if wb.archived, err = archiveEntries(src); err != nil {
		_ = xf.Close()
		_ = src.close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	wb.calcMissing = sync.OnceValues(wb.calculateMissing)

	first, err := wb.loadSheet(0)
	if err != nil {
		_ = xf.Close()
		_ = src.close()
		return nil, fmt.Errorf("%s: sheet %q: %w", path, names[0], err)
	}
	wb.sheets[0] = first
	wb.ready[0] = true

	close(wb.loaded[0])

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
	content, merges, filled, err := wb.sheetToCSV(i)
	if err != nil {
		return nil, err
	}
	wb.mu.Lock()
	wb.merges[i], wb.filled[i] = merges, filled
	wb.mu.Unlock()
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
		close(wb.loaded[i])
	}
}

// filledMerges is the merged ranges whose value the sheet's other cells were
// given too, by their first cell and only as far as they were. It waits for
// the sheet to load, until stop or Close.
func (wb *Workbook) filledMerges(sheet int, stop <-chan struct{}) map[gridCell]cellRange {
	select {
	case <-wb.loaded[sheet]:
	case <-stop:
	case <-wb.stop:
	}
	wb.mu.RLock()
	defer wb.mu.RUnlock()
	return wb.filled[sheet]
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
//     a value) comes back as "". Those are calculated (see
//     calculateMissing), but not the ones whose result is an empty text,
//     which come back the same.
//  2. Every cell in a merged range except its top-left anchor comes back as
//     "" too (Excel only ever stores the anchor's value; merging discards
//     the rest, per MergeCell's own doc). fillMerges copies the anchor's
//     value across the rest of the range, within limits, and sheetToCSV
//     returns the ranges, and those it did so for.
func (wb *Workbook) sheetToCSV(i int) (content []byte, merges []cellRange, filled map[gridCell]cellRange, err error) {
	xf, sheet := wb.xf, wb.names[i]
	if err := wb.tidySheet(xf, i); err != nil {
		return nil, nil, nil, err
	}
	rows, err := xf.Rows(sheet)
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	// Most sheets have no formula that reads as empty, and are read once.
	missing := sync.OnceValues(func() (map[int][]rowResult, error) {
		if lacks, err := wb.lacksResults(i); !lacks || err != nil {
			return nil, err
		}
		all, err := wb.calcMissing()
		if err != nil {
			return nil, err
		}
		return all[i], nil
	})
	seen := false // a formula that reads as empty
	width := 0
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	cur := 0
	for rows.Next() {
		cur++
		record, err := rows.Columns()
		if err != nil {
			return nil, nil, nil, err
		}
		if seen = seen || holdsEmptyFormula(xf, sheet, cur, record); seen {
			results, err := missing()
			if err != nil {
				return nil, nil, nil, err
			}
			record = fillResults(record, results[cur])
		}
		width = max(width, len(record))
		if err := w.Write(record); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := rows.Error(); err != nil {
		return nil, nil, nil, err
	}
	if seen {
		results, _ := missing() // no error: the rows have them
		wb.mu.Lock()
		wb.calculated[i] = results
		wb.mu.Unlock()
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, nil, nil, err
	}
	merges, err = sheetMerges(xf, sheet)
	if err != nil {
		return nil, nil, nil, err
	}
	content, filled = fillMerges(buf.Bytes(), width, merges, &wb.mergeSpare)
	return content, merges, filled, nil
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
// formatted as text (see isNumberEdit). What is typed into a cell with a
// number format is made a number before (see EnteredValue).
//
// A text a cell can't hold fails it with an *UnsavableTextError.
func (wb *Workbook) Save(w io.Writer, overlays map[int]*edits.Overlay, headerRows int) error {
	if err := checkTexts(overlays, headerRows); err != nil {
		return err
	}
	if err := wb.changed(); err != nil {
		return err
	}
	sheets := map[int][]byte{}
	for i, ov := range overlays {
		if ov == nil || ov.Len() == 0 {
			continue
		}
		if i < 0 || i >= len(wb.names) {
			return fmt.Errorf("sheet index %d out of range", i)
		}
		// Before the workbook is in memory as well.
		var err error
		if sheets[i], _, err = wb.sheetXML(i, "<"); err != nil {
			return err
		}
	}
	// A workbook of its own, read from the file as opened: writing the
	// edits into wb.xf instead kept them there, so a later save after U
	// still wrote an undone edit.
	xf, edited, tables, err := wb.withEdits(overlays, headerRows, sheets)
	if err != nil {
		return err
	}
	defer func() { _ = xf.Close() }()
	kw, err := wb.keptParts(edited, sheets)
	if err != nil {
		return err
	}
	for part, data := range tables {
		kw.parts[partKey(part)] = asItWas(data)
	}
	if err := writeKeeping(w, xf, kw); err != nil {
		return err
	}
	return wb.changed()
}

// changed is csvindex.ErrMoved once another program has written another
// workbook over the file in place: the edits are of the cells of the one
// opened, and a save would put them among those of the new one.
func (wb *Workbook) changed() error {
	now, err := archiveEntries(wb.src)
	if err != nil || !slices.EqualFunc(now, wb.archived, func(a, b zip.FileHeader) bool {
		return a.Name == b.Name && a.CRC32 == b.CRC32 && a.UncompressedSize64 == b.UncompressedSize64
	}) {
		return csvindex.ErrMoved
	}
	return nil
}

func archiveEntries(src source) ([]zip.FileHeader, error) {
	zr, err := src.archive()
	if err != nil {
		return nil, err
	}
	entries := make([]zip.FileHeader, len(zr.File))
	for i, f := range zr.File {
		entries[i] = f.FileHeader
	}
	return entries, nil
}

// mergesOf is the merged ranges of a sheet, which MergeHome goes by.
func (wb *Workbook) mergesOf(sheet int) ([]cellRange, error) {
	wb.mu.RLock()
	merges, loaded := wb.merges[sheet], wb.ready[sheet] && wb.errs[sheet] == nil
	wb.mu.RUnlock()
	if loaded {
		return merges, nil
	}
	return sheetMerges(wb.xf, wb.names[sheet])
}

// withEdits opens a workbook of its own from the file as opened (see
// source) and writes overlays into it: what Save writes out. places is where,
// by sheet, in order by row and column: for any cell of a merged range, its
// top left one, as MergeHome says. tables is for renameColumns. sheets is for prepareForEdits.
func (wb *Workbook) withEdits(overlays map[int]*edits.Overlay, headerRows int, sheets map[int][]byte) (xf *excelize.File, places map[int][]gridCell, tables map[string][]byte, err error) {
	var cells []cellEdit
	for sheetIdx, ov := range overlays {
		if ov == nil {
			continue
		}
		ov.Each(func(row, col int, value string) {
			cells = append(cells, cellEdit{cell: PreviewCell{sheetIdx, row, col}, value: value})
		})
	}
	slices.SortFunc(cells, func(a, b cellEdit) int { return a.cell.compare(b.cell) })
	merges := map[int][]cellRange{}
	for i := range sheets {
		if merges[i], err = wb.mergesOf(i); err != nil {
			return nil, nil, nil, fmt.Errorf("sheet %q: %w", wb.names[i], err)
		}
	}
	places = map[int][]gridCell{}
	for i := range cells {
		c := &cells[i].cell
		at := gridCell{c.Col + 1, c.Row + headerRows + 1}
		if m := slices.IndexFunc(merges[c.Sheet], at.in); m >= 0 {
			at = gridCell{merges[c.Sheet][m].c1, merges[c.Sheet][m].r1}
			c.Row, c.Col = at.row-headerRows-1, at.col-1
		}
		places[c.Sheet] = append(places[c.Sheet], at)
	}
	for i := range places {
		places[i] = inOrder(places[i])
	}
	tables, heads, err := wb.renameColumns(cells, headerRows)
	if err != nil {
		return nil, nil, nil, err
	}
	for i, c := range cells {
		cells[i].head = heads[headerEdit{c.cell.Sheet, gridCell{c.cell.Col + 1, c.cell.Row + headerRows + 1}}]
	}
	xf, err = wb.withCellEdits(cells, headerRows, sheets)
	return xf, places, tables, err
}

// inOrder is cells by row and column, each once.
func inOrder(cells []gridCell) []gridCell {
	slices.SortFunc(cells, func(a, b gridCell) int {
		return cmp.Or(cmp.Compare(a.row, b.row), cmp.Compare(a.col, b.col))
	})
	return slices.Compact(cells)
}

// cellEdit is one edited cell's new content.
type cellEdit struct {
	cell  PreviewCell
	value string
	head  bool // of a table's column: always a text (see renameColumns)
}

// withCellEdits opens a workbook of its own from the file as opened (see
// source) and writes edits into it, as Save writes them: a value starting
// with "=" as a formula, a number as one, anything else as text. It writes
// them sorted by sheet, row and column, so that edits which touch the same underlying
// cell (a merged range's cells, a shared formula's master and followers)
// always end the same way, for a save and a preview alike.
func (wb *Workbook) withCellEdits(cells []cellEdit, headerRows int, sheets map[int][]byte) (*excelize.File, error) {
	// Stable, for the last of those withEdits has given the same cell.
	slices.SortStableFunc(cells, func(a, b cellEdit) int { return a.cell.compare(b.cell) })
	for _, e := range cells {
		if e.cell.Sheet < 0 || e.cell.Sheet >= len(wb.names) {
			return nil, fmt.Errorf("sheet index %d out of range", e.cell.Sheet)
		}
	}
	xf, err := wb.src.openWithStrings()
	if err != nil {
		return nil, err
	}
	// Write picks .xlsx or .xlsm framing (macros kept) from Path's
	// extension; source.open's /dev/fd/N has none.
	xf.Path = wb.xf.Path
	err = wb.prepareForEdits(xf, cells, headerRows, sheets)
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
	// Before any is written: two may be for the same cell.
	numbers := make([]bool, len(cells))
	for i, e := range cells {
		if e.cell.Sheet < 0 || e.cell.Sheet >= len(wb.names) {
			return fmt.Errorf("sheet index %d out of range", e.cell.Sheet)
		}
		if !isNumberEdit(e.value, false, false) {
			continue
		}
		var err error
		if e.head {
			continue
		}
		if numbers[i], err = isNumberIn(xf, wb.names[e.cell.Sheet], e, headerRows); err != nil {
			return fmt.Errorf("sheet %q: %w", wb.names[e.cell.Sheet], err)
		}
	}
	for i, e := range cells {
		sheetName := wb.names[e.cell.Sheet]
		ref, err := CellRef(e.cell.Col, e.cell.Row, headerRows)
		bare := false
		if err == nil {
			_, bare, err = cellStyle(xf, sheetName, ref)
		}
		if err == nil {
			if len(e.value) > 1 && e.value[0] == '=' {
				err = setFormula(xf, sheetName, ref, e.value)
			} else {
				if f, _ := xf.GetCellFormula(sheetName, ref); f != "" {
					nameCalcChainSheets(xf)
				}
				if numbers[i] {
					err = xf.SetCellDefault(sheetName, ref, e.value)
				} else {
					err = setText(xf, sheetName, ref, e.value)
				}
			}
		}
		if err == nil && bare { // excelize has given it one
			err = xf.SetCellStyle(sheetName, ref, ref, 0)
		}
		if err != nil {
			return fmt.Errorf("sheet %q: %w", sheetName, err)
		}
	}
	return nil
}

// isNumberIn reports whether e is to be written into xf, where formulas
// have no results left, as a number.
func isNumberIn(xf *excelize.File, sheet string, e cellEdit, headerRows int) (bool, error) {
	ref, err := CellRef(e.cell.Col, e.cell.Row, headerRows)
	if err != nil {
		return false, err
	}
	if text, err := holdsText(xf, sheet, ref); err != nil || text {
		return false, err
	}
	style, _, err := cellStyle(xf, sheet, ref)
	return err == nil && !isTextStyle(xf, style), err
}

// holdsText reports whether the cell at ref holds a text that isn't empty.
func holdsText(xf *excelize.File, sheet, ref string) (bool, error) {
	kind, err := xf.GetCellType(sheet, ref)
	if err != nil || kind != excelize.CellTypeSharedString && kind != excelize.CellTypeInlineString && kind != excelize.CellTypeFormula {
		return false, err
	}
	text, err := xf.GetCellValue(sheet, ref, excelize.Options{RawCellValue: true})
	return text != "", err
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
	// The file has it without the "=", which openpyxl and others would read
	// as a second one.
	return xf.SetCellFormula(sheet, ref, strings.TrimPrefix(formula, "="))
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
	zr, err := src.archive()
	if err == nil {
		err = findStrings(xf, zr)
	}
	if err != nil {
		_ = xf.Close()
		_ = src.close()
		return nil, source{}, nil, err
	}
	xf.Path = path
	return xf, src, info, nil
}

// openWithStrings is open, and findStrings.
func (s source) openWithStrings() (*excelize.File, error) {
	xf, err := s.open()
	if err != nil {
		return nil, err
	}
	zr, err := s.archive()
	if err == nil {
		err = findStrings(xf, zr)
	}
	if err != nil {
		_ = xf.Close()
		return nil, err
	}
	return xf, nil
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
