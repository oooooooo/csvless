package csvindex

import (
	"bytes"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestOpenBytes_IndexIsAsLargeAsTheRows is issue #16: a file that starts
// with short rows and goes on with a long one. The index was allocated for
// as many rows as the first ones promised: 48 MB here, and more than the
// computer has, a crash, for a file of a few GB.
func TestOpenBytes_IndexIsAsLargeAsTheRows(t *testing.T) {
	content := []byte(strings.Repeat("a\n", 500) + strings.Repeat("x", 12<<20) + "\n")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f, err := OpenBytes(content, Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	runtime.ReadMemStats(&after)
	if n := f.RowCount(); n != 501 {
		t.Fatalf("%d rows, want 501", n)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 4<<20 {
		t.Errorf("indexing 501 rows allocated %d MB", got>>20)
	}
}

// TestOpenBytes_SmallFilesKeepSmallIndexes is a workbook of many small
// sheets, each a File: none keeps a whole block for its one row.
func TestOpenBytes_SmallFilesKeepSmallIndexes(t *testing.T) {
	for _, content := range []string{"a,b\n", strings.Repeat("a,b\n", rowBlockSize+1)} {
		f, err := OpenBytes([]byte(content), Options{Delimiter: ','})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		waitIndexed(t, f)
		if last := f.rows.blocks[len(f.rows.blocks)-1]; cap(last) > 8 {
			t.Errorf("%d rows: the last block keeps room for %d", f.RowCount(), cap(last))
		}
	}
}

// TestFile_RowsAcrossIndexBlocks reads every row of files whose row count
// is around a multiple of the index's block size, from a file and from
// input still being written.
func TestFile_RowsAcrossIndexBlocks(t *testing.T) {
	check := func(t *testing.T, f *File, n int) {
		t.Helper()
		waitIndexed(t, f)
		if got := f.RowCount(); got != n {
			t.Fatalf("%d rows, want %d", got, n)
		}
		for i := range n {
			if v, ok := f.FieldAt(i, 0); !ok || v != strconv.Itoa(i) {
				t.Fatalf("row %d = %q, %v", i, v, ok)
			}
		}
		if _, ok := f.FieldAt(n, 0); ok {
			t.Errorf("there is a row %d", n)
		}
	}
	for _, n := range []int{1, rowBlockSize - 1, rowBlockSize, rowBlockSize + 1, 3*rowBlockSize + 1} {
		var content bytes.Buffer
		for i := range n {
			content.WriteString(strconv.Itoa(i) + ",x\n")
		}
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f, err := OpenBytes(content.Bytes(), Options{Delimiter: ','})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			check(t, f, n)
		})
		// The last row has no line ending: it is added once the input ends.
		t.Run(strconv.Itoa(n)+" piped", func(t *testing.T) {
			path, w, writerDone := growingFile(t)
			go func() {
				b := bytes.TrimSuffix(content.Bytes(), []byte("\n"))
				half := len(b) / 2
				_, _ = w.Write(b[:half])
				time.Sleep(2 * growPollInterval)
				_, _ = w.Write(b[half:])
				close(writerDone)
			}()
			f, err := OpenGrowing(path, writerDone, Options{Delimiter: ','})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			check(t, f, n)
		})
	}
}

// TestFile_ReadWhileIndexing reads the newest rows while the indexer adds
// more to the same block, for the race detector.
func TestFile_ReadWhileIndexing(t *testing.T) {
	const n = 40 * rowBlockSize
	content := bytes.Repeat([]byte("1234567,x\n"), n)
	f, err := OpenBytes(content, Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for done := false; !done; {
				done = f.Indexed()
				last := f.RowCount() - 1
				for i := max(0, last-10); i <= last; i++ {
					if v, ok := f.FieldAt(i, 0); !ok || v != "1234567" {
						t.Errorf("row %d = %q, %v", i, v, ok)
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
