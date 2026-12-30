package csvindex

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/testenv"
)

// TestFile_CutShortWhileIndexing is a file cut to nothing by another
// program while the background indexer is still reading it. The indexer
// read past the new end and the process died of SIGBUS. Now indexing
// stops with ErrCutShort, CutShort says so, and no row reads: none is in
// the file now.
func TestFile_CutShortWhileIndexing(t *testing.T) {
	// 4,000,000 rows, 32 MB: far more than the indexer reads before the
	// cut lands right after Open returns.
	path := writeTemp(t, "h\n"+strings.Repeat("1234567\n", 4_000_000))
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := os.Truncate(path, 0); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	select {
	case <-f.CutShort():
	case <-time.After(10 * time.Second):
		t.Fatalf("no notice of the cut; indexed %v, %d rows", f.Indexed(), f.RowCount())
	}
	for deadline := time.Now().Add(5 * time.Second); f.IndexErr() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("indexing never reported the cut")
		}
	}
	if err := f.IndexErr(); !errors.Is(err, ErrCutShort) {
		t.Errorf("IndexErr = %v, want ErrCutShort", err)
	}
	for i := range f.RowCount() {
		if row, err := f.Row(i); err == nil {
			t.Fatalf("Row(%d) = %q after a cut to nothing", i, row)
		}
	}
}

// TestFile_CutShortKeepsTheRowsBeforeTheCut is a file cut to part of its
// length: the rows that end before the cut read as they were, a row
// across it or past it fails with ErrCutShort, and so does every read of
// one: FieldAt, RawRow, RawContains and FieldsFunc.
func TestFile_CutShortKeepsTheRowsBeforeTheCut(t *testing.T) {
	for _, bom := range []string{"", "\xef\xbb\xbf"} {
		t.Run(fmt.Sprintf("bom=%q", bom), func(t *testing.T) {
			// 400 KB: many pages even of 64 KiB, so the last row is
			// pages past the cut.
			var b strings.Builder
			b.WriteString("h,v\n")
			for i := range 40000 {
				fmt.Fprintf(&b, "%05d,row\n", i)
			}
			content := b.String()
			path := writeTemp(t, bom+content)
			f, err := Open(path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			// Row 1001, "01000,row", starts 4 + 1000*10 bytes into the
			// content: cut 3 bytes into it.
			cutAt := len(bom) + 4 + 1000*10 + 3
			if err := os.Truncate(path, int64(cutAt)); err != nil {
				testenv.SkipIfMapped(t, err)
				t.Fatal(err)
			}
			if _, err := f.Row(40000); !errors.Is(err, ErrCutShort) {
				t.Fatalf("Row past the cut: %v, want ErrCutShort", err)
			}
			select {
			case <-f.CutShort():
			default:
				t.Error("CutShort not closed after a read past the cut")
			}
			if row, err := f.Row(1000); err != nil || strings.Join(row, ",") != "00999,row" {
				t.Errorf("Row(1000), before the cut = %q, %v", row, err)
			}
			if raw, term, ok := f.RawRow(1000); !ok || string(raw) != "00999,row" || string(term) != "\n" {
				t.Errorf("RawRow(1000) = %q, %q, %v", raw, term, ok)
			}
			if _, err := f.Row(1001); !errors.Is(err, ErrCutShort) {
				t.Errorf("Row(1001), across the cut: %v, want ErrCutShort", err)
			}
			for _, i := range []int{1001, 40000} {
				if v, ok := f.FieldAt(i, 0); ok {
					t.Errorf("FieldAt(%d) = %q, want no value", i, v)
				}
				if _, _, ok := f.RawRow(i); ok {
					t.Errorf("RawRow(%d) gave a row", i)
				}
				if f.RawContains(i, []byte("row")) {
					t.Errorf("RawContains(%d) found the row", i)
				}
				if f.FieldsFunc(i, func(int, []byte) bool { return true }) {
					t.Errorf("FieldsFunc(%d) gave the row", i)
				}
			}
		})
	}
}

// TestFile_ReopenReadsTheFileAsItIsNow is Reopen after a cut: a new File
// of the same path, with the same options, over what the path holds now.
func TestFile_ReopenReadsTheFileAsItIsNow(t *testing.T) {
	path := writeTemp(t, "a;b\n"+strings.Repeat("1;2\n", 40000))
	f, err := Open(path, Options{Delimiter: ';'})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	// Detected rather than given, the delimiter here would be ",".
	if err := os.WriteFile(path, []byte("a,b,c;d\nx,y,z;w\n"), 0o644); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	if _, err := f.Row(40000); !errors.Is(err, ErrCutShort) {
		t.Fatalf("Row past the cut: %v, want ErrCutShort", err)
	}
	g, err := f.Reopen()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	waitIndexed(t, g)
	if row, err := g.Row(1); err != nil || strings.Join(row, "|") != "x,y,z|w" {
		t.Errorf("reopened Row(1) = %q, %v; want [x,y,z w] split at ';'", row, err)
	}
	select {
	case <-g.CutShort():
		t.Error("the reopened file says it was cut short")
	default:
	}
}

// addrPanic is a value a FieldsFunc callback panics with that has an
// Addr method, as the runtime's fault does, but is no fault.
type addrPanic struct{}

func (addrPanic) Addr() uintptr { return 1 }

// TestFile_CallbackPanicIsNotACut is a FieldsFunc callback that panics:
// the panic reaches the caller, and the file is not taken as cut short.
func TestFile_CallbackPanicIsNotACut(t *testing.T) {
	f, err := Open(writeTemp(t, "h\na\n"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	func() {
		defer func() {
			if r := recover(); r != (addrPanic{}) {
				t.Errorf("recovered %v, want the callback's panic", r)
			}
		}()
		f.FieldsFunc(1, func(int, []byte) bool { panic(addrPanic{}) })
	}()
	select {
	case <-f.CutShort():
		t.Error("the callback's panic marked the file cut short")
	default:
	}
}

// TestGrowing_CutWhileDetectingTheDelimiter is piped input whose copy on
// disk is cut short as the delimiter is detected from it, which reads
// the mapping with the file's lock held. Indexing stops with ErrCutShort,
// and reads go on rather than wait for the lock forever.
func TestGrowing_CutWhileDetectingTheDelimiter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't shorten a mapped file")
	}
	path := writeTemp(t, "h,v\n"+strings.Repeat("1,2\n", 100_000))
	detect := detectDelimiter
	t.Cleanup(func() { detectDelimiter = detect })
	detectDelimiter = func(content []byte) byte {
		if err := os.Truncate(path, 0); err != nil {
			t.Error(err)
		}
		// Past the first page, which the scan just read and may still
		// hold, the truncated file faults.
		return detect(content[64<<10:])
	}
	writerDone := make(chan struct{})
	close(writerDone)
	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for g.IndexErr() == nil && !g.Indexed() {
			time.Sleep(time.Millisecond)
		}
		_, _ = g.Row(0)
		done <- g.IndexErr()
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCutShort) {
			t.Errorf("IndexErr = %v, want ErrCutShort", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reads wait forever after the cut")
	}
	_ = g.Close()
}

// TestFile_CutBeforeTheIndexerPublishes is a file cut to nothing before
// the background indexer has published a row: the rows Open found stay
// counted, and reading one fails with ErrCutShort, not as a row the file
// never had.
func TestFile_CutBeforeTheIndexerPublishes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't shorten a mapped file")
	}
	path := writeTemp(t, "h,v\n"+strings.Repeat("1,2\n", 100_000))
	start := indexingStarts
	t.Cleanup(func() { indexingStarts = start })
	indexingStarts = func() {
		if err := os.Truncate(path, 0); err != nil {
			t.Error(err)
		}
	}
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	select {
	case <-f.CutShort():
	case <-time.After(5 * time.Second):
		t.Fatal("no notice of the cut")
	}
	for deadline := time.Now().Add(5 * time.Second); f.IndexErr() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("indexing never reported the cut")
		}
	}
	if f.RowCount() == 0 {
		t.Fatal("the rows Open found are gone")
	}
	if _, err := f.Row(0); !errors.Is(err, ErrCutShort) {
		t.Errorf("Row(0): %v, want ErrCutShort", err)
	}
}
