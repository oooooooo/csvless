package csvindex

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// growingFile creates an empty file at path and returns it for the test to
// write to incrementally, plus the writerDone channel OpenGrowing expects
// (closed once no more data is coming, mirroring how the real stdin-copy
// goroutine signals completion).
func growingFile(t *testing.T) (path string, f *os.File, writerDone chan struct{}) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "growing.csv")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return path, f, make(chan struct{})
}

func TestOpenGrowing_IndexesRowsAsFileGrows(t *testing.T) {
	path, w, writerDone := growingFile(t)

	// OpenGrowing blocks until the first row is available, so writing has
	// to happen concurrently, in its own goroutine, exactly like the real
	// stdin-copy goroutine runStdin starts before calling OpenGrowing —
	// not sequentially after it returns, which would deadlock.
	moreRows := make(chan struct{})
	go func() {
		_, _ = w.WriteString("a,b\n")
		<-moreRows
		_, _ = w.WriteString("1,2\n3,4\n")
		close(writerDone)
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	header, err := g.Row(0)
	if err != nil || len(header) != 2 || header[0] != "a" || header[1] != "b" {
		t.Fatalf("Row(0) = %v, %v, want [a b]", header, err)
	}
	if g.Indexed() {
		t.Error("Indexed() should still be false: writerDone hasn't fired yet")
	}

	close(moreRows)
	waitIndexed(t, g)

	if got := g.RowCount(); got != 3 {
		t.Fatalf("final RowCount = %d, want 3", got)
	}
	row2, err := g.Row(2)
	if err != nil || len(row2) != 2 || row2[0] != "3" || row2[1] != "4" {
		t.Errorf("Row(2) = %v, %v, want [3 4]", row2, err)
	}
}

func TestOpenGrowing_TrailingRecordWithoutNewlineIsFlushedAtEnd(t *testing.T) {
	path, w, writerDone := growingFile(t)

	// No trailing newline on the last line — same as e.g. a file that was
	// truncated or simply doesn't end in one, which scan()'s one-shot path
	// already flushes as a final record. The growing path needs to do the
	// same, but only once writerDone confirms there's truly no more data
	// coming (a missing trailing newline mid-stream just means "not done
	// yet", not "this is the final record").
	go func() {
		_, _ = w.WriteString("a\nb\nc")
		close(writerDone)
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	waitIndexed(t, g)

	if got := g.RowCount(); got != 3 {
		t.Fatalf("RowCount = %d, want 3 (a, b, c)", got)
	}
	last, err := g.Row(2)
	if err != nil || len(last) != 1 || last[0] != "c" {
		t.Errorf("Row(2) = %v, %v, want [c]", last, err)
	}
}

func TestOpenGrowing_QuotedFieldSpanningGrowthBoundary(t *testing.T) {
	path, w, writerDone := growingFile(t)

	// Write the opening half of a quoted, multi-line field and give the
	// background poller time (comfortably longer than growPollInterval) to
	// observe the file in this mid-quote state at least once, before
	// completing the field. This is the scenario scanState exists for: a
	// naive "resume from where the last scan's data ended, quote-tracking
	// reset each time" would see the embedded newlines inside the quotes
	// as row boundaries and split this into three rows instead of one.
	go func() {
		_, _ = w.WriteString(`"line one`)
		time.Sleep(3 * growPollInterval)
		_, _ = w.WriteString("\nline two\nline three\"\nplain\n")
		close(writerDone)
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	waitIndexed(t, g)

	if got := g.RowCount(); got != 2 {
		t.Fatalf("RowCount = %d, want 2 (the quoted field must not have been split by its embedded newlines)", got)
	}
	row0, err := g.Row(0)
	if err != nil || len(row0) != 1 || row0[0] != "line one\nline two\nline three" {
		t.Fatalf("Row(0) = %v, %v, want the multi-line quoted field intact", row0, err)
	}
	row1, err := g.Row(1)
	if err != nil || len(row1) != 1 || row1[0] != "plain" {
		t.Errorf("Row(1) = %v, %v, want [plain]", row1, err)
	}
}

func TestOpenGrowing_StripsLeadingUTF8BOM(t *testing.T) {
	path, w, writerDone := growingFile(t)

	go func() {
		_, _ = w.Write([]byte("\xef\xbb\xbfname,age\n"))
		_, _ = w.WriteString("alice,30\n")
		close(writerDone)
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	waitIndexed(t, g)

	header, err := g.Row(0)
	if err != nil || len(header) != 2 || header[0] != "name" || header[1] != "age" {
		t.Errorf("Row(0) = %v, %v, want [name age] (leading BOM should not leak into the first field)", header, err)
	}
}

func TestOpenGrowing_EmptyInputMarksIndexedImmediately(t *testing.T) {
	path, _, writerDone := growingFile(t)
	// Nothing is ever written, and closing writerDone before OpenGrowing
	// is even called is fine: a closed channel is always immediately
	// readable, so OpenGrowing's wait loop returns right away.
	close(writerDone)

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	waitIndexed(t, g)

	if got := g.RowCount(); got != 0 {
		t.Errorf("RowCount = %d, want 0 for empty input", got)
	}
}

func TestOpenGrowing_CloseStopsPollingWithoutWaitingForWriter(t *testing.T) {
	path, w, writerDone := growingFile(t)
	// One row lands so OpenGrowing has something to return on, but
	// writerDone is deliberately never closed, simulating a user quitting
	// while a large stdin copy is still in flight: Close must not hang
	// waiting for it.
	if _, err := w.WriteString("a,b\n"); err != nil {
		t.Fatalf("WriteString: %v", err)
	}

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- g.Close() }()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return promptly when the writer never finished")
	}
}

// TestOpenGrowing_CloseDoesNotWaitForAnInFlightScan is a regression test for
// a quit that hung for as long as it took to scan whatever had already
// landed on disk: if the whole piped stream arrives before growAndIndex's
// first growPollInterval tick, writerDone fires almost immediately and
// growAndIndex scans everything in one synchronous pass with no
// cancellation checkpoint, unlike indexFully's already-cancellable scan of a
// static file. Close (which waits on that goroutine via f.wg) would then
// block for however long the whole scan took — multiple seconds on a file
// the size of this project's own real-world sample data — instead of
// returning as soon as the user quits.
func TestOpenGrowing_CloseDoesNotWaitForAnInFlightScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.csv")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	const n = 2_000_000
	for i := range n {
		_, _ = fmt.Fprintf(w, "%d,%d,%d\n", i, i*2, i*3)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The whole file is already on disk, so writerDone is closed up front —
	// exactly the "entire piped stream arrived before the first tick" case.
	writerDone := make(chan struct{})
	close(writerDone)

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}

	// Give growAndIndex's background scan a head start so Close is
	// guaranteed to land while it's actually in flight, not before it's
	// even been scheduled.
	time.Sleep(15 * time.Millisecond)

	done := make(chan error, 1)
	go func() { done <- g.Close() }()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Close did not return promptly while a large scan was still in flight")
	}
}

func TestOpenGrowing_SurfacesMidGrowthError(t *testing.T) {
	path, w, writerDone := growingFile(t)
	go func() {
		_, _ = w.WriteString("a,b\n")
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()

	if g.IndexErr() != nil {
		t.Fatalf("IndexErr before any failure = %v, want nil", g.IndexErr())
	}

	// Sabotage the next remapAndScan: close the descriptor the growth
	// poller Stats, then grow the on-disk file past the mapped size so the
	// poller actually reaches that Stat. The scanner must record the
	// failure where callers can see it rather than silently stopping —
	// the UI otherwise keeps waiting on an index that will never finish.
	_ = g.osFile.Close()
	if err := os.WriteFile(path, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for g.IndexErr() == nil {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for IndexErr")
		}
		time.Sleep(time.Millisecond)
	}
	if g.Indexed() {
		t.Error("Indexed() should stay false after a mid-growth failure")
	}
}

// TestOpenGrowing_QuoteRightAfterAGrowthBoundary is piped input that
// arrives in pieces cut right after a ";" delimiter and right before a
// quote inside a field. Where the index resumes, a quote opens a quoted
// section only after the delimiter that ended the previous piece, and a
// quote inside a field stays a character of it, as in one piece.
func TestOpenGrowing_QuoteRightAfterAGrowthBoundary(t *testing.T) {
	path, w, writerDone := growingFile(t)
	go func() {
		for _, piece := range []string{"a;b\n7;", "\"q\nr\"\n5", "\" x;tv\n"} {
			_, _ = w.WriteString(piece)
			time.Sleep(3 * growPollInterval)
		}
		close(writerDone)
	}()

	g, err := OpenGrowing(path, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()
	waitIndexed(t, g)

	want := []struct {
		fields    []string
		malformed bool
	}{{[]string{"a", "b"}, false}, {[]string{"7", "q\nr"}, false}, {[]string{`5" x`, "tv"}, true}}
	if got := g.RowCount(); got != len(want) {
		t.Fatalf("RowCount = %d, want %d", got, len(want))
	}
	for i, w := range want {
		row, err := g.Row(i)
		if !slices.Equal(row, w.fields) || errors.Is(err, ErrMalformed) != w.malformed || (err != nil) != w.malformed {
			t.Errorf("Row(%d) = %q, %v; want %q, malformed %v", i, row, err, w.fields, w.malformed)
		}
	}
}

// TestOpenGrowingFile_ContextEndsTheWaitForTheFirstRow: piped input that
// never comes kept a signal from ending csvless, which waited here for
// its first row.
func TestOpenGrowingFile_ContextEndsTheWaitForTheFirstRow(t *testing.T) {
	path, _, writerDone := growingFile(t)
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		g, err := OpenGrowingFile(ctx, src, writerDone, Options{})
		if g != nil {
			_ = g.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("OpenGrowingFile = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenGrowingFile still waits after its context ended")
	}
}

// TestOpenGrowingFile_ReadsAFileWhoseNameIsGone: piped input's temp file
// is removed once open, so nothing is left behind however csvless ends.
func TestOpenGrowingFile_ReadsAFileWhoseNameIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot remove an open file")
	}
	path, w, writerDone := growingFile(t)
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = w.WriteString("a,b\n1,2\n")
		close(writerDone)
	}()
	g, err := OpenGrowingFile(context.Background(), src, writerDone, Options{})
	if err != nil {
		t.Fatalf("OpenGrowingFile: %v", err)
	}
	defer func() { _ = g.Close() }()
	waitIndexed(t, g)
	if row, err := g.Row(1); err != nil || len(row) != 2 || row[0] != "1" {
		t.Errorf("Row(1) = %v, %v, want [1 2]", row, err)
	}
}

// TestOpenGrowing_LargeInputThatHasEnded is a large file piped in at once:
// it opens with its first rows, for the header to be told from, while the
// rest is still being read. The rows were given only once all of them had
// been found, seconds later for a file of gigabytes.
func TestOpenGrowing_LargeInputThatHasEnded(t *testing.T) {
	const rows = 100_000
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, []byte("id,name\n"+strings.Repeat("1,a\n", rows)), 0o644); err != nil {
		t.Fatal(err)
	}
	// The index stops at the first rows it gives until goOn is closed.
	goOn := make(chan struct{})
	old := rowsPublished
	rowsPublished = func(int) { <-goOn }
	release := sync.OnceFunc(func() { close(goOn) })
	ended := make(chan struct{})
	close(ended)
	f, err := OpenGrowing(path, ended, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		release()
		_ = f.Close() // waits for the index, which reads rowsPublished
		rowsPublished = old
	})
	if n := f.RowCount(); n != initialRowTarget {
		t.Errorf("opened with %d rows of %d, want the first %d", n, rows+1, initialRowTarget)
	}
	if row, err := f.Row(0); err != nil || strings.Join(row, "|") != "id|name" {
		t.Errorf("row 0 is %q, %v", row, err)
	}
	release()
	waitIndexed(t, f)
	if n := f.RowCount(); n != rows+1 {
		t.Errorf("%d rows in the end, want %d", n, rows+1)
	}
	if row, err := f.Row(rows); err != nil || strings.Join(row, "|") != "1|a" {
		t.Errorf("the last row is %q, %v", row, err)
	}
}
