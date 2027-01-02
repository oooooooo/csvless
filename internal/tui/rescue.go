package tui

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/oooooooo/csvless/internal/edits"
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
// the temp folder is used. Call it after Close, before closing the files.
func (m *Model) KeepUnsaved() (notes []string) {
	keep := func(name string, n int, write func(io.Writer) error) {
		if n == 0 {
			return
		}
		shown := name
		if shown == "" {
			shown = "piped input"
		}
		at, err := writeRescue(name, m.workbook != nil, write)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%d unsaved edit(s) of %s are lost: %v", n, shown, explainSaveError(err)))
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
		keep(m.savePath, n, func(w io.Writer) error { return m.workbook.Save(w, overlays, m.headerRows) })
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
		for end := time.Now().Add(rescueWait); !file.Indexed() && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		whole, rows := file.Indexed(), file.RowCount()
		headerRows = min(headerRows, rows)
		keep(path, n, func(w io.Writer) error { return writeBuffer(w, file, headerRows, rows-headerRows, overlay) })
		if !whole {
			notes = append(notes, fmt.Sprintf("only the first %d rows, read so far, are in it", rows))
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
	if !dirty {
		return 0
	}
	if m.saveRunning != nil {
		m.saves.runMu.Lock()
		landed := m.saves.landed[sheet]
		m.saves.runMu.Unlock()
		if landed != nil {
			return overlay.Changes(landed)
		}
	}
	return max(overlay.Changes(m.saved[sheet]), 1) // 1: its file was written over
}

// writeRescue has write fill a new file named after path, and returns where.
func writeRescue(path string, workbook bool, write func(io.Writer) error) (at string, err error) {
	if path == "" {
		path = "csvless"
	}
	dirs := []string{filepath.Dir(path), os.TempDir()}
	for _, dir := range dirs {
		if at, err = writeRescueIn(dir, filepath.Base(path), workbook, write); err == nil {
			return at, nil
		}
		if fileFailure(err) == "" {
			break // writing it elsewhere fails too
		}
	}
	return "", err
}

func writeRescueIn(dir, name string, workbook bool, write func(io.Writer) error) (at string, err error) {
	stem, ext := name+".save", ""
	if workbook {
		ext = filepath.Ext(name)
		stem = name[:len(name)-len(ext)] + ".save"
	}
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
