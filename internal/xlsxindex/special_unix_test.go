//go:build unix

package xlsxindex

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestOpen_RejectsAFIFONamedLikeAWorkbook covers a FIFO whose name ends
// in .xlsx: opening it waited forever for a writer. Open now refuses it
// as not a regular file, like csvindex.Open does for a CSV path.
func TestOpen_RejectsAFIFONamedLikeAWorkbook(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "book.xlsx")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		wb, err := Open(fifo)
		if err == nil {
			_ = wb.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, csvindex.ErrNotRegular) {
			t.Errorf("err = %v, want csvindex.ErrNotRegular", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Open did not return")
	}
}

// TestSourceOpen_WithoutDevFdReadsTheCheckedFile covers a system with no
// /dev/fd (a container without /proc): excelize then reopened the path
// itself, so a path swapped for a FIFO after the check hung the open.
// source.open takes no path; without /dev/fd it reads the checked file.
func TestSourceOpen_WithoutDevFdReadsTheCheckedFile(t *testing.T) {
	saved := fdDir
	fdDir = filepath.Join(t.TempDir(), "no-such-dir")
	t.Cleanup(func() { fdDir = saved })

	book := writeWorkbook(t, map[string][][]string{"S": {{"a"}}}, []string{"S"})
	src, info, err := csvindex.OpenRegular(book)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	xf, err := source{f: src, size: info.Size()}.open()
	if err != nil {
		t.Fatalf("source.open: %v", err)
	}
	defer func() { _ = xf.Close() }()
	if got, _ := xf.GetCellValue("S", "A1"); got != "a" {
		t.Errorf("A1 = %q, want a", got)
	}
}
