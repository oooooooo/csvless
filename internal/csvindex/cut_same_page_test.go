package csvindex

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/testenv"
)

// cutFile is content opened with opts and indexed, then cut to size bytes.
func cutFile(t *testing.T, content string, opts Options, size int64) *File {
	t.Helper()
	path := writeTemp(t, content)
	f, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	waitIndexed(t, f)
	if err := os.Truncate(path, size); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	return f
}

func foundCut(f *File) bool {
	select {
	case <-f.CutShort():
		return true
	default:
		return false
	}
}

// TestFile_CutWithinAPageIsFound is issue #6: past the end of a file cut
// short, the rest of its last page reads as zeros instead of faulting, and
// a row there was shown as NUL bytes. Whatever the length the file is cut
// to, each way to read its last row must refuse it and find the cut.
func TestFile_CutWithinAPageIsFound(t *testing.T) {
	reads := map[string]func(f *File, i int) bool{
		"Row": func(f *File, i int) bool {
			_, err := f.Row(i)
			if err != nil && !errors.Is(err, ErrCutShort) {
				t.Errorf("Row: %v", err)
			}
			return err == nil
		},
		"FieldAt":     func(f *File, i int) bool { _, ok := f.FieldAt(i, 0); return ok },
		"FieldsFunc":  func(f *File, i int) bool { return f.FieldsFunc(i, func(int, []byte) bool { return true }) },
		"RawContains": func(f *File, i int) bool { return f.RawContains(i, []byte("\x00")) },
		"RawRow":      func(f *File, i int) bool { _, _, ok := f.RawRow(i); return ok },
	}
	for name, content := range map[string]string{
		"LF":               "aa,bb\ncc,dd\nee,ff\ngg,hh\n",
		"no last LF":       "aa,bb\ncc,dd\nee,ff\ngg,hh",
		"CRLF, blank rows": "a,b\r\n\r\n\r\n1,\"x\ny\"\r\n",
		"BOM":              "\ufeffaa,bb\ncc,dd\n",
	} {
		last := len(strings.TrimRight(content, "\r\n"))
		for read, do := range reads {
			t.Run(name+" "+read, func(t *testing.T) {
				for size := range last {
					f := cutFile(t, content, Options{Delimiter: ','}, int64(size))
					if do(f, f.RowCount()-1) {
						t.Errorf("cut to %d of %d bytes: the last row was read", size, len(content))
					}
					if !foundCut(f) {
						t.Errorf("cut to %d of %d bytes: not found", size, len(content))
					}
				}
			})
		}
	}
}

// TestFile_CutWithinAPageKeepsWholeRows reads every row of a file of
// several pages, cut around the ends of pages and rows.
func TestFile_CutWithinAPageKeepsWholeRows(t *testing.T) {
	const row = "0123456,abc\n"
	content := strings.Repeat(row, 2000)
	for _, size := range []int{0, 1, 11, 12, 13, 4095, 4096, 4097, 8191, 8192, 8193, 20000, 23987} {
		f := cutFile(t, content, Options{Delimiter: ','}, int64(size))
		whole := (size + 1) / len(row) // the line ending may be gone
		for i := range f.RowCount() {
			fields, err := f.Row(i)
			if got := strings.Join(fields, ","); i < whole && got != "0123456,abc" || i >= whole && err == nil {
				t.Fatalf("cut to %d: row %d of %d whole ones = %q, %v", size, i, whole, fields, err)
			}
		}
		if !foundCut(f) {
			t.Errorf("cut to %d: not found", size)
		}
	}
}

// TestFile_CutAtAPageEndKeepsTheRowBefore cuts a file at the end of a page
// that is also the end of a row: only the row's line ending is gone, and
// looking for it faults.
func TestFile_CutAtAPageEndKeepsTheRowBefore(t *testing.T) {
	page := os.Getpagesize()
	for name, bom := range map[string]string{"no BOM": "", "BOM": "\ufeff"} {
		t.Run(name, func(t *testing.T) {
			row := strings.Repeat("x", page-len(bom))
			f := cutFile(t, bom+row+"\ny\n", Options{Delimiter: ','}, int64(page))
			for range 2 {
				if fields, err := f.Row(0); err != nil || fields[0] != row {
					t.Fatalf("row 0: %d fields, %v", len(fields), err)
				}
			}
			if !foundCut(f) {
				t.Error("the cut was not found")
			}
			if _, err := f.Row(1); !errors.Is(err, ErrCutShort) {
				t.Errorf("row 1: %v, want ErrCutShort", err)
			}
		})
	}
}

// TestFile_NULIsNotACut reads files that hold NUL bytes of their own, or
// that are read from memory, where the file's length says nothing.
func TestFile_NULIsNotACut(t *testing.T) {
	read := func(t *testing.T, f *File, want string) {
		t.Helper()
		fields, err := f.Row(f.RowCount() - 1)
		if err != nil || strings.Join(fields, ",") != want {
			t.Errorf("last row = %q, %v, want %q", fields, err, want)
		}
		if foundCut(f) {
			t.Error("the file was found cut short")
		}
	}
	t.Run("in the file", func(t *testing.T) {
		content := "a,b\nc,\x00\x00"
		read(t, cutFile(t, content, Options{Delimiter: ','}, int64(len(content))), "c,\x00\x00")
	})
	t.Run("Shift_JIS", func(t *testing.T) {
		content := strings.Repeat("\x82\xa0,b\n", 50) + "\x82\xa0,\x00"
		read(t, cutFile(t, content, Options{Delimiter: ',', Encoding: EncodingShiftJIS}, int64(len(content))), "あ,\x00")
	})
	t.Run("in memory", func(t *testing.T) {
		f, err := OpenBytes(bytes.Clone([]byte("a,b\nc,\x00")), Options{Delimiter: ','})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		waitIndexed(t, f)
		if fields, err := f.Row(1); err != nil || fields[1] != "\x00" {
			t.Errorf("row 1 = %q, %v", fields, err)
		}
	})
}
