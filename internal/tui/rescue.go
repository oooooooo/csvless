package tui

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// rescueWait is how long KeepUnsaved waits for the index of a file still
// being read: a program told to end is killed some seconds later.
var rescueWait = 2 * time.Second

// KeepUnsaved writes what has unsaved edits to files of their own, and says
// where, for csvless to print. It is for an end the user wasn't asked about:
// a signal, as of a terminal that closes, or a failure. The file itself is
// left alone. As nano does it, a.csv goes to a.csv.save, or a.csv.save.1 if
// that exists, and piped input to csvless.save; a workbook keeps its
// extension, which it is opened by. Where the folder can't be written to,
// the temp folder is used. Where the file can't be written with them, for a
// value its encoding hasn't or rows that are gone, the edits alone go to
// a.csv.edits, a CSV of cells and values. Call it after Close, before closing the files.
func (m *Model) KeepUnsaved() (notes []string) {
	keep := func(name string, n int, overlays map[int]*edits.Overlay, headerRows int, write func(io.Writer) error) {
		if n == 0 {
			return
		}
		shown := name
		if shown == "" {
			shown = "piped input"
		}
		at, err := writeRescue(name, ".save", m.workbook != nil, write)
		if err != nil {
			why := explainSaveError(err)
			at, err = writeRescue(name, ".edits", false, func(w io.Writer) error {
				return m.writeEdits(w, overlays, headerRows)
			})
			if err != nil {
				notes = append(notes, fmt.Sprintf("%d unsaved edit(s) of %s are lost: %v; %v", n, shown, why, err))
				return
			}
			notes = append(notes, fmt.Sprintf("%s can't be written with its %d unsaved edit(s) (%v); the edits alone are in %s", shown, n, why, at))
			return
		}
		notes = append(notes, fmt.Sprintf("%s with its %d unsaved edit(s) is in %s", shown, n, at))
	}
	if m.workbook != nil {
		overlays, n := map[int]*edits.Overlay{m.sheetIndex: m.overlay}, 0
		for i, ov := range m.sheetOverlays {
			if i != m.sheetIndex {
				overlays[i] = ov
			}
		}
		for i := range overlays {
			n += m.unsavedAtEnd(i, overlays[i])
		}
		keep(m.savePath, n, overlays, m.headerRows, func(w io.Writer) error { return m.workbook.Save(w, overlays, m.headerRows) })
		return notes
	}
	for i := range max(len(m.sheetNames), 1) {
		overlay := m.overlay
		if i != m.sheetIndex {
			overlay = m.sheetOverlays[i]
		}
		if overlay == nil {
			continue
		}
		n := m.unsavedAtEnd(i, overlay)
		if n == 0 {
			continue
		}
		path := m.savePath
		if m.files != nil {
			path = m.files.Path(i)
		}
		file, overlay, headerRows, err := m.bufferOf(i)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%d unsaved edit(s) of %s are lost: %v", n, path, err))
			continue
		}
		// Of piped input that ended since the screen last looked, nothing
		// tells whether that was its end or its sender ended by the same
		// signal.
		piped := m.files == nil && m.savePath == ""
		seenWhole := !piped || m.indexingDone
		for end := time.Now().Add(rescueWait); !file.Indexed() && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		whole, rows := file.Indexed(), file.RowCount()
		headerRows = min(headerRows, rows)
		keep(path, n, map[int]*edits.Overlay{i: overlay}, headerRows, func(w io.Writer) error { return writeBuffer(w, file, headerRows, rows-headerRows, overlay) })
		switch cut := m.inputCutOff(); {
		case piped && cut != "":
			notes = append(notes, fmt.Sprintf("its %d rows are not all: %s", rows, cut))
		case !whole:
			notes = append(notes, fmt.Sprintf("only the first %d rows, read so far, are in it", rows))
		case !seenWhole:
			notes = append(notes, fmt.Sprintf("its %d rows may not be all: input was still coming", rows))
		}
	}
	return notes
}

// unsavedAtEnd is how many edits of sheet's buffer its file lacks. The
// result of a save that ended as the session did wasn't handled, so the
// flags may not know of it (see saveOrder.landed).
func (m *Model) unsavedAtEnd(sheet int, overlay *edits.Overlay) int {
	dirty := m.sheetDirty[sheet]
	if sheet == m.sheetIndex {
		dirty = m.dirty
	}
	if m.saveRunning != nil {
		m.saves.runMu.Lock()
		landed := m.saves.landed[sheet]
		m.saves.runMu.Unlock()
		if landed != nil { // even if not dirty: with "U", the file has an edit undone since
			return overlay.Changes(landed)
		}
	}
	if !dirty {
		return 0
	}
	return max(overlay.Changes(m.saved[sheet]), 1) // 1: its file was written over
}

// writeEdits writes the edits as a CSV of their own, by cell.
func (m *Model) writeEdits(w io.Writer, overlays map[int]*edits.Overlay, headerRows int) error {
	type edit struct {
		sheet, row, col int
		value           string
	}
	var all []edit
	for sheet, ov := range overlays {
		ov.Each(func(row, col int, value string) { all = append(all, edit{sheet, row, col, value}) })
	}
	slices.SortFunc(all, func(a, b edit) int {
		return cmp.Or(cmp.Compare(a.sheet, b.sheet), cmp.Compare(a.row, b.row), cmp.Compare(a.col, b.col))
	})
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"cell", "value"}) // Error has it
	for _, e := range all {
		ref, err := xlsxindex.CellRef(e.col, e.row, headerRows)
		if err != nil { // past the last column a workbook can have
			ref = fmt.Sprintf("row %d, column %d", e.row+headerRows+1, e.col+1)
		}
		if m.workbook != nil && len(m.sheetNames) > 1 {
			ref = m.sheetNames[e.sheet] + "!" + ref
		}
		_ = cw.Write([]string{ref, e.value})
	}
	cw.Flush()
	return cw.Error()
}

// EndNotes are what the footer said of saved files that is still to be known
// once csvless has ended, for it to print: a save before quitting leaves no
// time to read it.
func (m *Model) EndNotes() (notes []string) {
	for _, path := range slices.Sorted(maps.Keys(m.openWith)) {
		notes = append(notes, fmt.Sprintf("open %s with %s from now on", path, m.openWith[path]))
	}
	return notes
}

// writeRescue has write fill a new file named after path and suffix, and
// returns where.
func writeRescue(path, suffix string, workbook bool, write func(io.Writer) error) (at string, err error) {
	if path == "" {
		path = "csvless"
	}
	dirs := []string{filepath.Dir(path), os.TempDir()}
	for _, dir := range dirs {
		if at, err = writeRescueIn(dir, filepath.Base(path), suffix, workbook, write); err == nil {
			return at, nil
		}
		if fileFailure(err) == "" {
			break // writing it elsewhere fails too
		}
	}
	return "", err
}

// longestStem is how many bytes of a file's name are kept, so that what is
// added to it still fits in the 255 a name can have.
const longestStem = 200

func writeRescueIn(dir, name, suffix string, workbook bool, write func(io.Writer) error) (at string, err error) {
	stem, ext := name, ""
	if workbook {
		ext = filepath.Ext(name)
		stem = name[:len(name)-len(ext)]
	}
	if len(stem) > longestStem {
		end := longestStem
		for end > 0 && !utf8.RuneStart(stem[end]) {
			end--
		}
		stem = stem[:end]
	}
	stem += suffix
	var f *os.File
	for n := 0; ; n++ {
		at = filepath.Join(dir, stem+ext)
		if n > 0 {
			at = filepath.Join(dir, stem+"."+strconv.Itoa(n)+ext)
		}
		f, err = os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || n >= 10000 {
			return "", err
		}
	}
	err = write(f)
	if err == nil {
		err = syncFile(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(at)
		return "", err
	}
	if abs, absErr := filepath.Abs(at); absErr == nil {
		at = abs
	}
	return at, nil
}
