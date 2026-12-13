//go:build !unix

package xlsxindex

import (
	"archive/zip"
	"bytes"
	"io"
	"os"

	"github.com/xuri/excelize/v2"
)

// source is the workbook file as it was opened, which every save starts
// from (see Workbook.Save). Here it is the file's bytes, read once: a save
// renames a new file over the path, and Windows refuses that rename while
// another handle holds the file open, as one kept open for the session
// would (Go opens files without FILE_SHARE_DELETE).
type source struct {
	data []byte
}

// keepSource reads src whole and closes it.
func keepSource(src *os.File, info os.FileInfo) (source, error) {
	data, err := io.ReadAll(io.NewSectionReader(src, 0, info.Size()))
	if closeErr := src.Close(); err == nil {
		err = closeErr
	}
	return source{data: data}, err
}

func (s source) open() (*excelize.File, error) {
	return excelize.OpenReader(bytes.NewReader(s.data))
}

func (s source) close() error { return nil }

// sourceFingerprint tells whether the source's contents may have changed
// (see the unix version); the bytes read at open never do here.
type sourceFingerprint struct{}

func (s source) fingerprint() sourceFingerprint { return sourceFingerprint{} }

// archive reads the source's zip entries directly (see the unix version).
func (s source) archive() (*zip.Reader, error) {
	return zip.NewReader(bytes.NewReader(s.data), int64(len(s.data)))
}

// openFirst opens path itself when the session starts: there are no
// FIFOs to guard against here (see open_unix.go), and excelize.OpenFile
// reads entry by entry instead of holding the archive in memory.
func openFirst(_ *os.File, _ os.FileInfo, path string) (*excelize.File, error) {
	return excelize.OpenFile(path)
}
