package csvindex

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/testenv"
)

// openContent opens content as a file, every row indexed.
func openContent(t *testing.T, content []byte, opts Options) *File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	waitIndexed(t, f)
	return f
}

// everyRead is what each way of reading row i of f gives.
func everyRead(f *File, i int) string {
	var b strings.Builder
	row, err := f.Row(i)
	fmt.Fprintf(&b, "%v %q %v", f.HasRow(i), row, err)
	start, err := f.RowStart(i, 3)
	fmt.Fprintf(&b, "\n%q %v", start, err)
	cell, err := f.Cell(i, 1)
	fmt.Fprintf(&b, "\n%q %v", cell, err)
	at, ok := f.FieldAt(i, 1)
	fmt.Fprintf(&b, "\n%q %v", at, ok)
	raw, term, ok := f.RawRow(i)
	fmt.Fprintf(&b, "\n%q %q %v %v", raw, term, ok, f.RawContains(i, []byte("7")))
	ok = f.FieldsFunc(i, func(_ int, v []byte) bool { fmt.Fprintf(&b, "\n%q", v); return true })
	fmt.Fprintf(&b, " %v", ok)
	return b.String()
}

// TestThinned_ReadsAsEveryRowKept is issue #61: the index kept 8 bytes for
// every row, however many. Past maxRows it keeps some rows' places only,
// and finds the others from them.
func TestThinned_ReadsAsEveryRowKept(t *testing.T) {
	for _, n := range []int{7, 8, 9, 31, 32, 33, 63, 64, 65, 1000} {
		var content bytes.Buffer
		for i := range n {
			fmt.Fprintf(&content, "%d,x%d\n", i, i*i)
		}
		want := openContent(t, content.Bytes(), Options{Delimiter: ','})
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f := openContent(t, content.Bytes(), Options{Delimiter: ',', MaxRows: 8})
			if kept := f.rows.kept(); kept > 8 {
				t.Errorf("%d rows: places of %d kept, want 8 at most", n, kept)
			}
			sameReads(t, f, want)
		})
	}
}

// sameReads compares every way of reading every row of f, in random order,
// and one past the last, with want's.
func sameReads(t *testing.T, f, want *File) {
	t.Helper()
	if f.RowCount() != want.RowCount() {
		t.Fatalf("%d rows, want %d", f.RowCount(), want.RowCount())
	}
	for _, i := range append(rand.Perm(want.RowCount()), want.RowCount()) {
		if got, want := everyRead(f, i), everyRead(want, i); got != want {
			t.Fatalf("row %d:\n%s\nwant:\n%s", i, got, want)
		}
	}
}

// kept is how many rows' places x keeps.
func (x *rowIndex) kept() int {
	if x.thinned() {
		return min(len(x.marks.blocks)*markBlockSize, (x.n-1)>>x.marks.bits+1)
	}
	return x.n
}

// TestThinned_EveryShapeOfRow compares files put together at random from
// the shapes a row, and the end of a file, can have.
func TestThinned_EveryShapeOfRow(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	rows := []string{
		"\n", "\r\n", "\r\r\n", "a,b\n", "a,7\r\n", "\"a\nb\",\"7\"\n", "\"a\r\n\r\nb\",c\r\n",
		"\"a\"\"\n\"\"b\",c\n", "a\"b,7\"\n", "\"a\"b,c\n", ",\n", "日本,7\n", "a、7\n", "a、\"b\nc\"\n",
		long(65533) + "\n", long(65534) + "\r\n", long(65535) + "\n", long(65536) + "\r\n", "\"" + long(70000) + "\n\",7\n",
	}
	ends := []string{"", "a,7", "a\r", "\"a\nb,7", "\"a\"", long(65535), long(70000) + "\r"}
	rng := rand.New(rand.NewPCG(1, 61))
	for round := range 150 {
		var b strings.Builder
		if round%5 == 0 {
			b.WriteString("\ufeff")
		}
		for range 9 + rng.IntN(60) {
			k := rng.IntN(len(rows))
			if k >= 14 && rng.IntN(4) > 0 {
				k = rng.IntN(14)
			}
			b.WriteString(rows[k])
		}
		b.WriteString(ends[rng.IntN(len(ends))])
		opts := Options{Delimiter: []rune{',', '、'}[round%2]}
		content := []byte(b.String())
		if round%3 == 0 {
			opts.Encoding = EncodingShiftJIS
			content = encodeShiftJIS(t, strings.TrimPrefix(b.String(), "\ufeff"))
		}
		want := openContent(t, content, opts)
		opts.MaxRows = []int{4, 8}[round/2%2]
		f := openContent(t, content, opts)
		if !f.rows.thinned() {
			t.Fatal("not thinned")
		}
		sameReads(t, f, want)
	}
}

// writeOver writes content over f's file in place, from its start, and
// makes the file size long.
func writeOver(t *testing.T, f *File, content string, size int64) {
	t.Helper()
	w, err := os.OpenFile(f.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if _, err := w.WriteAt([]byte(content), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Truncate(size); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
}

// TestThinned_RowsMovedAreRefused is a file written over in place with as
// many rows, the marks still at row starts, but a row between elsewhere:
// an edit of the row that was there must not be saved into another.
func TestThinned_RowsMovedAreRefused(t *testing.T) {
	group := "abc,def\nx,yzzzz\n1,2\n3,4\n"
	moved := "abc\ndef,x,yzzzz\n1,2\n3,4\n"
	content := strings.Repeat(group, 5)
	f := openContent(t, []byte(content), Options{Delimiter: ',', MaxRows: 8})
	writeOver(t, f, moved, int64(len(content)))
	for i := range 4 {
		if _, err := f.Row(i); !errors.Is(err, ErrMoved) {
			t.Errorf("row %d: %v, want ErrMoved", i, err)
		}
		if raw, _, ok := f.RawRow(i); ok {
			t.Errorf("row %d given to a save as %q", i, raw)
		}
	}
	if err := f.LostRows(); !isClosed(f.CutShort()) || !errors.Is(err, ErrMoved) {
		t.Errorf("the notice is of %v, given: %v", err, isClosed(f.CutShort()))
	}
	if got, err := f.Row(9); err != nil || got[0] != "x" {
		t.Errorf("row 9, not written over = %q, %v", got, err)
	}
}

// TestThinned_CutShort: of a file cut short, the rows before the cut are
// read and the others refused, wherever in a page the cut is. Of a group
// cut in two, the rows before the cut may be refused too.
func TestThinned_CutShort(t *testing.T) {
	const n, width, group = 4096, 16, 16 // whole pages
	var content bytes.Buffer
	for i := range n {
		fmt.Fprintf(&content, "%07d,%07d\n", i, i)
	}
	for _, size := range []int64{0, 40, 4096, 4096 + 16, 8192 - 8, 8192, 8192 + 40, 8192 + 256, 65536 - 16} {
		t.Run(strconv.FormatInt(size, 10), func(t *testing.T) {
			for _, order := range [][2]int{{0, 1}, {n - 1, -1}} {
				f := openContent(t, content.Bytes(), Options{Delimiter: ',', MaxRows: 512})
				writeOver(t, f, "", size)
				for i := order[0]; i >= 0 && i < n; i += order[1] {
					there := int64(i+1)*width <= size
					whole := int64(i/group+1)*group*width <= size
					row, err := f.Row(i)
					right := err == nil && row[0] == fmt.Sprintf("%07d", i)
					if !right && !errors.Is(err, ErrCutShort) || whole && !right || !there && right {
						t.Fatalf("order %v, row %d = %q, %v; still there: %v, and its group: %v", order, i, row, err, there, whole)
					}
					if _, _, ok := f.RawRow(i); whole && !ok || !there && ok {
						t.Fatalf("order %v, raw row %d given: %v; still there: %v, and its group: %v", order, i, ok, there, whole)
					}
				}
				select {
				case <-f.CutShort():
				default:
					t.Error("not found cut short")
				}
			}
		})
	}
}

// TestThinned_FindsTheRowThatIsNotUTF8 is what a save names when it
// refuses a non-ASCII value.
func TestThinned_FindsTheRowThatIsNotUTF8(t *testing.T) {
	for _, bad := range []int{0, 5, 8, 9, 9996, 9999} {
		var content bytes.Buffer
		content.WriteString(strings.Repeat("a,b\n", 1<<15)) // past what is sniffed
		for i := range 10000 {
			if i == bad {
				content.WriteString("a,\xff\n")
			} else {
				content.WriteString("a,b\n")
			}
		}
		f := openContent(t, content.Bytes(), Options{Delimiter: ',', Encoding: EncodingUTF8, MaxRows: 8})
		if got, want := f.firstOtherBytesRow(), 1<<15+bad; got != want {
			t.Errorf("row %d, want %d", got, want)
		}
	}
}

// TestThinned_LongRowsAreNotScanned: a row beside one of gigabytes is found
// without a pass over it. Bytes written over inside the long row, which a
// scan would find rows in, move nothing.
func TestThinned_LongRowsAreNotScanned(t *testing.T) {
	head, long := "a,1\nb,2\n", strings.Repeat("x", 100000)
	content := head + long + "\r\n" + long + "\n" + strings.Repeat("c,3\n", 20) + long
	f := openContent(t, []byte(content), Options{Delimiter: ',', MaxRows: 8})
	writeOver(t, f, head+"\n\n\n\"", int64(len(content)))
	for i, want := range map[int]string{1: "b,2", 3: long, 4: "c,3", 23: "c,3", 24: long} {
		if raw, _, ok := f.RawRow(i); !ok || string(raw) != want {
			t.Errorf("row %d: %v, %d bytes, want %d", i, ok, len(raw), len(want))
		}
	}
}

// TestThinned_ReadWhileIndexing reads the newest rows, and some before,
// while the indexer adds rows and halves the marks: of a file, and of
// input coming in pieces that end inside rows.
func TestThinned_ReadWhileIndexing(t *testing.T) {
	const n = 60000
	var content bytes.Buffer
	for i := range n {
		fmt.Fprintf(&content, "%d,\"x\n%d\"\n", i, i)
	}
	read := func(t *testing.T, f *File) {
		var wg sync.WaitGroup
		for w := range 4 {
			wg.Go(func() {
				rng := rand.New(rand.NewPCG(uint64(w), 61))
				for done := false; !done; {
					done = f.Indexed()
					rows := f.RowCount()
					for _, i := range []int{rows - 1, max(0, rows-5), rng.IntN(max(rows, 1))} {
						if i < 0 {
							continue
						}
						if v, ok := f.FieldAt(i, 1); !ok || v != fmt.Sprintf("x\n%d", i) {
							t.Errorf("row %d of %d = %q, %v", i, rows, v, ok)
							return
						}
					}
				}
			})
		}
		wg.Wait()
		if got := f.RowCount(); got != n {
			t.Errorf("%d rows, want %d", got, n)
		}
	}
	t.Run("file", func(t *testing.T) {
		f, err := OpenBytes(content.Bytes(), Options{Delimiter: ',', MaxRows: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		read(t, f)
	})
	t.Run("piped", func(t *testing.T) {
		path, w, writerDone := growingFile(t)
		go func() {
			defer close(writerDone)
			b := bytes.TrimSuffix(content.Bytes(), []byte("\n"))
			for len(b) > 0 {
				k := min(len(b), 100003)
				_, _ = w.Write(b[:k])
				b = b[k:]
				time.Sleep(growPollInterval / 2)
			}
		}()
		f, err := OpenGrowing(path, writerDone, Options{Delimiter: ',', MaxRows: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		read(t, f)
	})
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// TestThinned_MovedAndCutShort: a cut found first must not have rows
// moved elsewhere in the file read without the check.
func TestThinned_MovedAndCutShort(t *testing.T) {
	group := "abc,def\nx,yzzzz\n1,2\n3,4\n"
	content := strings.Repeat(group, 4000)
	for name, start := range map[string]string{
		"rows moved":   "abc\ndef,x,yzzzz\n",
		"one long row": strings.Repeat("x", 1<<16) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := openContent(t, []byte(content), Options{Delimiter: ',', MaxRows: 512})
			writeOver(t, f, start, int64(len(content)-len(group)))
			if _, err := f.Row(f.RowCount() - 1); !errors.Is(err, ErrCutShort) {
				t.Fatalf("last row: %v, want ErrCutShort", err)
			}
			if row, err := f.Row(1); !errors.Is(err, ErrMoved) {
				t.Errorf("row 1 = %q, %v, want ErrMoved", row, err)
			}
			if raw, _, ok := f.RawRow(1); ok {
				t.Errorf("row 1 given to a save as %q", raw)
			}
		})
	}
	t.Run("in the group cut", func(t *testing.T) {
		f := openContent(t, []byte(content), Options{Delimiter: ',', MaxRows: 512})
		writeOver(t, f, "abc\ndef,x,yzzzz\n", int64(len(group)))
		if row, err := f.Row(1); !errors.Is(err, ErrCutShort) {
			t.Errorf("row 1 = %q, %v, want ErrCutShort", row, err)
		}
	})
}
