package csvindex

import (
	"runtime"
	"strings"
	"sync"
	"testing"
)

// longStretches are files whose rest, n bytes and more, holds no line
// break, or no quote after one never closed: the indexer finds no row in it.
func longStretches(n int) map[string]string {
	return map[string]string{
		"no line break":        "h,i\n1," + strings.Repeat("x", n) + "\n2,b\n",
		"a quote never closed": "h,i\n1,\"" + strings.Repeat("x,1\n", n/4),
	}
}

// openHeld opens content with its background indexer held at the start
// until index is called.
func openHeld(t *testing.T, content string) (f *File, index func()) {
	t.Helper()
	starts, held := make(chan struct{}), make(chan struct{})
	old := indexingStarts
	indexingStarts = func() { close(starts); <-held }
	index = sync.OnceFunc(func() { close(held) })
	f, err := OpenBytes([]byte(content), Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		index()
		_ = f.Close()
		indexingStarts = old
	})
	<-starts
	return f, index
}

// TestClose_StopsTheIndexInsideALongStretch closes a file whose indexer
// is asked to stop as it starts: it must do so within the stretch. It went
// on to its end, and `q` waited for it (#62).
func TestClose_StopsTheIndexInsideALongStretch(t *testing.T) {
	for name, content := range longStretches(8 << 20) {
		t.Run(name, func(t *testing.T) {
			f, index := openHeld(t, content)
			f.stopOnce.Do(func() { close(f.stop) }) // as Close does first
			index()
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if f.Indexed() {
				t.Error("the index went on to the end of the file")
			}
		})
	}
}

// TestFile_ALongStretchLetsTheWorldStop stops every goroutine, as a
// garbage collection does, over and over while a long stretch is indexed.
// Each stop waited for the indexer's whole search, so there were a few at
// most, and the screen stood still meanwhile (#62).
func TestFile_ALongStretchLetsTheWorldStop(t *testing.T) {
	for name, content := range longStretches(128 << 20) {
		t.Run(name, func(t *testing.T) {
			f, index := openHeld(t, content)
			index()
			stops := 0
			for ; !f.Indexed(); stops++ {
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
			}
			if stops < 20 {
				t.Errorf("stopped only %d times while 128 MiB were searched", stops)
			}
		})
	}
}

// TestOpen_ShowsTheRowsBeforeALongStretch opens files with a long stretch
// among the first rows, which Open reads before the first screen: it must
// return with the rows before the stretch, and leave that to the indexer.
func TestOpen_ShowsTheRowsBeforeALongStretch(t *testing.T) {
	for name, rest := range longStretches(32 << 20) {
		t.Run(name, func(t *testing.T) {
			f, index := openHeld(t, strings.Repeat("a,1\n", 100)+rest)
			if n := f.RowCount(); n != 101 {
				t.Errorf("Open returned with %d rows, want the 101 before the stretch", n)
			}
			index()
			waitIndexed(t, f)
			want := 102 // the unclosed quote's field is the rest of the file
			if name == "no line break" {
				want = 103
			}
			if n := f.RowCount(); n != want {
				t.Errorf("%d rows once indexed, want %d", n, want)
			}
		})
	}
}

// TestOpen_ReadsTwoRowsHoweverLong: whether the first row is a header is
// guessed from the next, so Open waits for that one.
func TestOpen_ReadsTwoRowsHoweverLong(t *testing.T) {
	f, _ := openHeld(t, "id,text\n1,"+strings.Repeat("x", 32<<20)+"\n2,b\n")
	if n := f.RowCount(); n < 2 {
		t.Errorf("Open returned with %d rows, want 2 or more", n)
	}
}

// TestScan_AcrossPieces has line breaks and quotes at the edges of the
// pieces a long search is made in.
func TestScan_AcrossPieces(t *testing.T) {
	for d := -3; d <= 3; d++ {
		x := strings.Repeat("x", scanPiece+d)
		for name, long := range map[string]string{
			"plain":         x,
			"quoted":        "\"" + x + "\"\"\n" + x + "\"",
			"quoted, CRLF":  "\"" + x + "\r\n\",\"" + x + "\"",
			"quote in text": x + "\"" + x,
			"next field":    x + ",\"\n" + x + "\"",
		} {
			for _, eol := range []string{"\n", "\r\n"} {
				rows := Scan([]byte(long + eol + "b" + eol))
				if len(rows) != 2 || rows[1].Offset() != int64(len(long+eol)) || rows[1].Length() != 1 {
					t.Errorf("%s, 1 MiB %+d, %q: %d rows, want 2, the second at %d", name, d, eol, len(rows), len(long+eol))
				}
			}
		}
	}
}
