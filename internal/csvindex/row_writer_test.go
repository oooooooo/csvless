package csvindex

import (
	"bytes"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeRows is f's rows as RowWriter writes them.
func writeRows(t *testing.T, f *File, w io.Writer) {
	t.Helper()
	write := f.RowWriter()
	for i := range f.RowCount() {
		if ok, err := write(w, i); !ok || err != nil {
			t.Fatalf("row %d: %v, %v", i, ok, err)
		}
	}
}

func openIndexed(t *testing.T, path string, opts Options) *File {
	t.Helper()
	f, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for deadline := time.Now().Add(20 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never indexed")
		}
	}
	return f
}

func TestRowWriter_WritesTheFile(t *testing.T) {
	for _, length := range []int{0, 1, rowPiece - 1, rowPiece, rowPiece + 1, 2 * rowPiece, 2*rowPiece + 7} {
		for _, eol := range []string{"\n", "\r\n"} {
			for _, end := range []string{"", eol} {
				long := `"` + strings.Repeat("xy\n", length/3) + strings.Repeat("z", length%3) + `"`
				content := "a,b" + eol + "\"q\"\"\",1" + eol + "\r" + eol + long + ",2" + eol + eol + "last\x00,1" + end
				for _, opts := range []Options{{}, {MaxRows: 4}} {
					f := openIndexed(t, writeTemp(t, "\xef\xbb\xbf"+content), opts)
					var out bytes.Buffer
					writeRows(t, f, &out)
					if out.String() != content {
						t.Errorf("a %d byte cell, %q, end %q, %+v: %d bytes came out, not the %d of the file", length, eol, end, opts, out.Len(), len(content))
					}
				}
			}
		}
	}
}

func TestRowWriter_ShiftJIS(t *testing.T) {
	content := "a,b\r\n\x93\x8c\x8b\x9e,1\r\n\x81\x60,2\n"
	f := openIndexed(t, writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
	var out bytes.Buffer
	writeRows(t, f, &out)
	if out.String() != content {
		t.Errorf("wrote %q, want %q", out.String(), content)
	}
}

// TestRowWriter_TakesNoMemoryForALongRow: each row was copied whole.
func TestRowWriter_TakesNoMemoryForALongRow(t *testing.T) {
	f := openIndexed(t, writeTemp(t, "a\n"+strings.Repeat("x", 64<<20)+"\n"), Options{Delimiter: ','})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	writeRows(t, f, io.Discard)
	runtime.ReadMemStats(&after)
	if took := after.TotalAlloc - before.TotalAlloc; took > 4*rowPiece {
		t.Errorf("writing took %d bytes of memory", took)
	}
}

// interrupted runs do before the second piece is written.
type interrupted struct {
	bytes.Buffer
	n  int
	do func()
}

func (w *interrupted) Write(p []byte) (int, error) {
	if w.n++; w.n == 2 {
		w.do()
	}
	return w.Buffer.Write(p)
}

// TestRowWriter_BetweenPieces: what happens to the file between two pieces
// of a row is seen by the next.
func TestRowWriter_BetweenPieces(t *testing.T) {
	content := strings.Repeat("0123456789abcde\t", rowPiece/16*4) + "\n"
	f := openIndexed(t, writeTemp(t, content), Options{Delimiter: ','})
	w := &interrupted{do: func() {
		if err := f.Detach(f.OpenedInfo()); err != nil {
			t.Error(err)
		}
	}}
	if ok, err := f.RowWriter()(w, 0); !ok || err != nil || w.String() != content {
		t.Errorf("detached: %v, %v, %d bytes, want %d", ok, err, w.Len(), len(content))
	}

	f = openIndexed(t, writeTemp(t, content), Options{Delimiter: ','})
	w = &interrupted{do: func() { _ = f.Close() }}
	if ok, err := f.RowWriter()(w, 0); ok || err != nil {
		t.Errorf("closed: %v, %v, want a row that can't be read", ok, err)
	}

	full := errors.New("disk full")
	f = openIndexed(t, writeTemp(t, content), Options{Delimiter: ','})
	if ok, err := f.RowWriter()(failingWriter{full}, 0); !ok || !errors.Is(err, full) {
		t.Errorf("failing: %v, %v, want the write's error", ok, err)
	}
	if ok, _ := f.RowWriter()(io.Discard, 1); ok {
		t.Error("wrote a row that isn't there")
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// TestRowWriter_CutBetweenPieces: the zeros of a cut file's last page, and
// the pages past it, are never written as the row.
func TestRowWriter_CutBetweenPieces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't cut a mapped file")
	}
	content := strings.Repeat("0123456789abcde\t", rowPiece/16*4) + "\n"
	for _, cut := range []int{0, rowPiece, rowPiece + 100, 2*rowPiece - 100, 2 * rowPiece, len(content) - 100, len(content) - 1} {
		path := writeTemp(t, content)
		f := openIndexed(t, path, Options{Delimiter: ','})
		w := &interrupted{do: func() {
			if err := os.Truncate(path, int64(cut)); err != nil {
				t.Fatal(err)
			}
		}}
		ok, err := f.RowWriter()(w, 0)
		if ok || err != nil {
			t.Errorf("cut to %d: %v, %v, want a row that can't be read", cut, ok, err)
		}
		if bytes.IndexByte(w.Bytes(), 0) >= 0 {
			t.Errorf("cut to %d: wrote zeros the file never had", cut)
		}
	}
}
