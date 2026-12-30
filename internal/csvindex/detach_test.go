package csvindex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/japanese"
)

// openAll opens a file holding text and waits for its whole index.
func openAll(t *testing.T, text string, opts Options) (f *File, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	return f, path
}

// everything is what a File gives of its rows, each way it reads them.
func everything(t *testing.T, f *File) (all []any) {
	t.Helper()
	all = append(all, string(f.Preamble()), f.RowCount())
	for i := range f.RowCount() {
		row, err := f.Row(i)
		raw, end, ok := f.RawRow(i)
		if err != nil || !ok {
			t.Fatalf("row %d: %v, raw row read: %v", i, err, ok)
		}
		all = append(all, row, string(raw), string(end), f.RawContains(i, []byte("b")))
	}
	return all
}

// TestDetach covers a File whose file is about to be replaced where a
// mapped one can't be: it reads the same rows from a copy, and leaves
// nothing behind.
func TestDetach(t *testing.T) {
	sjis := func(s string) string {
		out, err := japanese.ShiftJIS.NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	long := strings.Repeat("x,\"a\r\nb\",y\r\n", 1000)
	for name, c := range map[string]struct {
		text string
		opts Options
	}{
		"UTF-8":     {"h,i\n日本,b\n" + long, Options{}},
		"BOM":       {"\ufeffh,i\r\na,b\r\n" + long + "last,b", Options{}},
		"Shift_JIS": {sjis("名前,b\n日本,表\n" + long), Options{Encoding: EncodingShiftJIS}},
		"thinned":   {"h,i\na,b\n" + long, Options{MaxRows: 16}},
		"empty":     {"", Options{}},
	} {
		t.Run(name, func(t *testing.T) {
			temp := t.TempDir()
			t.Setenv("TMPDIR", temp)
			t.Setenv("TMP", temp)
			f, path := openAll(t, c.text, c.opts)
			before, opened := everything(t, f), f.OpenedInfo()
			for range 2 {
				if err := f.Detach(opened); err != nil {
					t.Fatal(err)
				}
			}
			// Windows refuses this for a mapped file.
			if err := os.WriteFile(path, []byte("other\n"), 0o644); err != nil {
				t.Fatalf("still mapped: %v", err)
			}
			if after := everything(t, f); !reflect.DeepEqual(after, before) {
				t.Error("the rows differ after Detach")
			}
			if f.OpenedInfo() != opened {
				t.Error("OpenedInfo changed")
			}
			if err := f.Close(); err != nil {
				t.Error(err)
			}
			if left, err := os.ReadDir(temp); err != nil || len(left) > 0 {
				t.Errorf("left in the temp folder: %v, %v", left, err)
			}
		})
	}
}

// TestDetach_AnotherFile leaves a File of another file alone.
func TestDetach_AnotherFile(t *testing.T) {
	f, _ := openAll(t, "a\n", Options{})
	other, _ := openAll(t, "b\n", Options{})
	data := &f.data[0]
	if err := f.Detach(other.OpenedInfo()); err != nil || &f.data[0] != data {
		t.Errorf("a File of another file was detached (%v)", err)
	}
}

// TestDetach_CannotCopy keeps the file open and readable.
func TestDetach_CannotCopy(t *testing.T) {
	f, _ := openAll(t, "h\na\n", Options{})
	gone := filepath.Join(t.TempDir(), "gone")
	t.Setenv("TMPDIR", gone)
	t.Setenv("TMP", gone)
	if err := f.Detach(f.OpenedInfo()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Detach = %v, want the temp folder missing", err)
	}
	if row, err := f.Row(1); err != nil || row[0] != "a" {
		t.Errorf("Row(1) = %q, %v", row, err)
	}
}

// TestDetach_WaitsForReaders: a value a reader was handed aliases the old
// mapping until the reader returns.
func TestDetach_WaitsForReaders(t *testing.T) {
	f, _ := openAll(t, "h\nabc\n", Options{})
	done := make(chan error, 1)
	ok := f.FieldsFunc(1, func(_ int, value []byte) bool {
		go func() { done <- f.Detach(f.OpenedInfo()) }()
		select {
		case err := <-done:
			t.Errorf("detached (%v) under a reader", err)
			done <- err
		case <-time.After(100 * time.Millisecond):
		}
		if string(value) != "abc" {
			t.Errorf("value = %q", value)
		}
		return true
	})
	if !ok {
		t.Fatal("the row wasn't read")
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// TestDetach_CopiesOnce covers a save that keeps trying while another
// program has the file open: it detaches before each try, and copied the
// copy each time.
func TestDetach_CopiesOnce(t *testing.T) {
	f, _ := openAll(t, "h\na\n", Options{})
	if err := f.Detach(f.OpenedInfo()); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	t.Setenv("TMPDIR", gone)
	t.Setenv("TMP", gone)
	if err := f.Detach(f.OpenedInfo()); err != nil {
		t.Errorf("copied again: %v", err)
	}
	if row, err := f.Row(1); err != nil || row[0] != "a" {
		t.Errorf("Row(1) = %q, %v", row, err)
	}
}
