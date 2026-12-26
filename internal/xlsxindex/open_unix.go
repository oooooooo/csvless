//go:build unix

package xlsxindex

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xuri/excelize/v2"
)

// fdDir is where the running process's open files appear as paths; a
// variable so a test can stand in a system that lacks it.
var fdDir = "/dev/fd"

// source is the workbook file as csvindex.OpenRegular opened and checked
// it, kept open for the session: a save renames a new file over the path,
// but the open file still reads the original, which every save starts
// from (see Workbook.Save).
type source struct {
	f    *os.File
	size int64
}

func keepSource(src *os.File, info os.FileInfo) (source, error) {
	return source{f: src, size: info.Size()}, nil
}

// open reads the source with excelize. excelize.OpenFile reads entry by
// entry but opens a path itself; fdDir/N names the open file, so a path
// swapped for a FIFO after the check, or replaced by a save since, can't
// be what it reads. Where fdDir doesn't exist (a container without
// /proc), the file is read whole through excelize.OpenReader instead,
// holding the archive in memory while it opens.
func (s source) open() (*excelize.File, error) {
	fdPath := filepath.Join(fdDir, strconv.Itoa(int(s.f.Fd())))
	if _, err := os.Stat(fdPath); err != nil {
		return excelize.OpenReader(io.NewSectionReader(s.f, 0, s.size))
	}
	return excelize.OpenFile(fdPath)
}

func (s source) close() error { return s.f.Close() }

// sourceFingerprint tells whether the source's contents may have changed
// since it was taken: another program can rewrite the file in place.
type sourceFingerprint struct {
	size    int64
	modTime int64
}

// fingerprint is the open file's size and modification time now, or the
// zero fingerprint when it cannot be read (which then never matches a
// real one, so a kept preview is rebuilt).
func (s source) fingerprint() sourceFingerprint {
	info, err := s.f.Stat()
	if err != nil {
		return sourceFingerprint{-1, -1}
	}
	return sourceFingerprint{info.Size(), info.ModTime().UnixNano()}
}

// archive reads the source's zip entries directly, for parts excelize does
// not expose (see sheetEligibility). Reads go through ReadAt, so they do
// not disturb an open running at the same time.
func (s source) archive() (*zip.Reader, error) {
	// The size now, as open's OpenFile takes it: another program can have
	// rewritten the file in place.
	info, err := s.f.Stat()
	if err != nil {
		return nil, err
	}
	return zip.NewReader(s.f, info.Size())
}

// openFirst opens the workbook when the session starts (see source.open).
func openFirst(src *os.File, info os.FileInfo, _ string) (*excelize.File, error) {
	return source{f: src, size: info.Size()}.open()
}
