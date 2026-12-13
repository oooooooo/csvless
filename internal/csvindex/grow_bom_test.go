package csvindex

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

// TestOpenGrowing_BOMSplitAcrossReads is `cat file.csv | csvless` where
// the pipe hands over the BOM, or part of it, before the rows: the rows
// read as if the BOM had come with them, as soon as they arrive, with
// their delimiter detected from them, not from the bytes of the BOM.
// Bytes that start like a BOM but end differently, or end the input,
// stay in the first cell, as Python's utf-8-sig decoder and Go's x/text
// BOMOverride keep them. A save writes the BOM back only if there was
// one (Preamble).
func TestOpenGrowing_BOMSplitAcrossReads(t *testing.T) {
	const rows = "\"a\nb\";c\nd;e\n"
	for _, tc := range []struct {
		name     string
		pieces   []string
		want     []string // each row's cells, as fmt.Sprint gives them
		atTheEnd bool     // the rows show only once the input ends
		bom      bool     // the input starts with a BOM
	}{
		{"after 2 bytes", []string{"\xef\xbb", "\xbf" + rows}, []string{"[a\nb c]", "[d e]"}, false, true},
		{"after 1 byte", []string{"\xef", "\xbb\xbf" + rows}, []string{"[a\nb c]", "[d e]"}, false, true},
		{"byte by byte", []string{"\xef", "\xbb", "\xbf", rows}, []string{"[a\nb c]", "[d e]"}, false, true},
		{"the whole BOM first", []string{"\xef\xbb\xbf", rows}, []string{"[a\nb c]", "[d e]"}, false, true},
		{"not a BOM after all", []string{"\xef\xbb", "x;y\n"}, []string{"[\xef\xbbx y]"}, false, false},
		{"the input ends after 2 bytes", []string{"\xef\xbb"}, []string{"[\xef\xbb]"}, true, false},
		{"the input ends after 1 byte", []string{"\xef"}, []string{"[\xef]"}, true, false},
		{"the input is only a BOM", []string{"\xef\xbb\xbf"}, nil, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, w, writerDone := growingFile(t)
			inputEnds := make(chan struct{})
			var inputEnded atomic.Bool
			go func() {
				for _, p := range tc.pieces {
					_, _ = w.WriteString(p)
					// Long enough for OpenGrowing to poll the file
					// between the pieces.
					time.Sleep(3 * growPollInterval)
				}
				// The input ends anyway after a while: OpenGrowing returns
				// at the end of the input, so a poll that never takes the
				// rows fails the test below instead of hanging it.
				select {
				case <-inputEnds:
				case <-time.After(5 * time.Second):
				}
				inputEnded.Store(true)
				close(writerDone)
			}()
			if tc.atTheEnd {
				close(inputEnds)
			}
			g, err := OpenGrowing(path, writerDone, Options{})
			if err != nil {
				t.Fatalf("OpenGrowing: %v", err)
			}
			defer func() { _ = g.Close() }()
			for deadline := time.Now().Add(5 * time.Second); g.RowCount() < len(tc.want) || tc.atTheEnd && !g.Indexed(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d rows read before the input ends, want %d", g.RowCount(), len(tc.want))
				}
			}
			// Not g.Indexed(): the end of the input publishes its rows
			// before it marks the file indexed.
			if !tc.atTheEnd && inputEnded.Load() {
				t.Fatal("the rows were read only once the input ended")
			}
			for i, want := range tc.want {
				if got, err := g.Row(i); err != nil || fmt.Sprint(got) != want {
					t.Errorf("Row(%d) = %q, %v; want %q", i, got, err, want)
				}
			}
			if !tc.atTheEnd {
				close(inputEnds)
			}
			waitIndexed(t, g)
			if g.RowCount() != len(tc.want) {
				t.Errorf("%d rows once the input ends, want %d", g.RowCount(), len(tc.want))
			}
			if got := g.Preamble() != nil; got != tc.bom {
				t.Errorf("Preamble() = %q, want the BOM: %v", g.Preamble(), tc.bom)
			}
		})
	}
}
