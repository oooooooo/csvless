package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// longCell is a cell that makes its row far longer than the most a
// csvindex.Row packs (64 KiB; it was 16 MiB, and the indexer panicked).
var longCell = strings.Repeat("x", 1<<24) + "END"

// longRowFile is a file with the long row among ordinary ones: "text,id"
// over rows c,3; a,1; the long cell,2; after,0, every line ending in eol,
// the last one too unless lastEOL is "". The id follows the long cell, so
// a read of the row cut at 16 MiB misses it.
func longRowFile(eol, lastEOL string) string {
	return "text,id" + eol + "c,3" + eol + "a,1" + eol + longCell + ",2" + eol + "after,0" + lastEOL
}

// TestLongRow_ReadsSearchesSortsAndSaves is `csvless big.csv` on a file
// with a row longer than 16 MiB: it opens with every row, the long cell
// whole and the rows after it in place; `/` finds the text past 16 MiB
// and in the row after; `s` sorts by the id after the long cell; and an
// edit to another row, or to the long row's id, saves the long cell byte
// for byte.
func TestLongRow_ReadsSearchesSortsAndSaves(t *testing.T) {
	for _, tc := range []struct{ name, bom, eol, lastEOL string }{
		{"LF", "", "\n", "\n"},
		{"CRLF after a BOM", "\ufeff", "\r\n", "\r\n"},
		{"no line ending at the end", "", "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			orig := tc.bom + longRowFile(tc.eol, tc.lastEOL)
			writeSJIS(t, "t.csv", orig)
			m := openWithOptions(t, "t.csv", csvindex.Options{}, false)

			if n := m.dataRowCount(); n != 4 {
				t.Fatalf("%d data rows, want 4", n)
			}
			if v, _ := m.cellValue(2, 0); v != longCell {
				t.Errorf("the long cell is %d bytes, want %d", len(v), len(longCell))
			}
			if v, _ := m.cellValue(2, 1); v != "2" {
				t.Errorf("the long row's id is %q, want \"2\"", v)
			}
			if v, _ := m.cellValue(3, 0); v != "after" {
				t.Errorf("the row after the long one reads %q, want \"after\"", v)
			}

			searchFor(t, m, "END")
			if m.row != 2 || m.col != 0 {
				t.Errorf("/END moved to row %d col %d, want row 2 col 0 (%s)", m.row, m.col, m.statusMsg)
			}
			searchFor(t, m, "after")
			if m.row != 3 || m.col != 0 {
				t.Errorf("/after moved to row %d col %d, want row 3 col 0 (%s)", m.row, m.col, m.statusMsg)
			}

			m.row, m.col = 0, 1
			_, sort := m.handleKey(key("s"))
			runCmd(t, m, sort)
			var ids []string
			for p := range 4 {
				v, _ := m.cellValue(m.dataRow(p), 1)
				ids = append(ids, v)
			}
			if got := strings.Join(ids, ","); got != "0,1,2,3" {
				t.Errorf("sorted by id: %s, want 0,1,2,3", got)
			}
			// Descending, then off: the rows back in file order.
			for range 2 {
				if _, cmd := m.handleKey(key("s")); cmd != nil {
					runCmd(t, m, cmd)
				}
			}
			if m.sortCol >= 0 {
				t.Fatalf("still sorted by column %d", m.sortCol)
			}

			editAndAutosave(t, m, 0, 0, "c", "z")
			want := strings.Replace(orig, "c,3", "z,3", 1)
			if got := readFile(t, "t.csv"); got != want {
				t.Fatalf("after an edit to another row the file is %d bytes, want %d (%s)", len(got), len(want), m.statusMsg)
			}
			editAndAutosave(t, m, 2, 1, "2", "9")
			want = strings.Replace(want, longCell+",2", longCell+",9", 1)
			if got := readFile(t, "t.csv"); got != want {
				t.Fatalf("after an edit to the long row's id the file is %d bytes, want %d (%s)", len(got), len(want), m.statusMsg)
			}
			reopened := openWithOptions(t, "t.csv", csvindex.Options{}, false)
			if v, _ := reopened.cellValue(2, 0); v != longCell {
				t.Errorf("reopened, the long cell is %d bytes, want %d", len(v), len(longCell))
			}
		})
	}
}

// TestLongRow_ShiftJIS is the long row in a Shift_JIS file: the row's
// length counts its bytes as decoded, and a save writes it back as the
// Shift_JIS bytes it was, after an edit to another row or to its short
// cell.
func TestLongRow_ShiftJIS(t *testing.T) {
	// あ and う are 2 bytes in Shift_JIS, 3 in UTF-8.
	t.Run("12 MiB", func(t *testing.T) { testLongRowShiftJIS(t, 1<<21) })
	// 60 KB, 90 KB once decoded: over 64 KiB only as the index counts it.
	t.Run("long only decoded", func(t *testing.T) { testLongRowShiftJIS(t, 10_000) })
}

func testLongRowShiftJIS(t *testing.T, n int) {
	t.Chdir(t.TempDir())
	sjisLong := strings.Repeat("\x82\xa0", 2*n) + "END" + strings.Repeat("\x82\xa4", n)
	orig := "id,text\n3,\x82\xa0\n2," + sjisLong + "\n0,after\n"
	writeSJIS(t, "t.csv", orig)
	m := openWithOptions(t, "t.csv", csvindex.Options{Encoding: csvindex.EncodingShiftJIS}, false)
	if n := m.dataRowCount(); n != 3 {
		t.Fatalf("%d data rows, want 3", n)
	}
	if v, _ := m.cellValue(1, 1); !strings.HasSuffix(v, "う") || len(v) != 9*n+3 {
		t.Errorf("the long cell is %d bytes, want %d ending in う", len(v), 9*n+3)
	}
	if v, _ := m.cellValue(2, 1); v != "after" {
		t.Errorf("the row after the long one reads %q, want \"after\"", v)
	}
	editAndAutosave(t, m, 0, 1, "あ", "z")
	want := strings.Replace(orig, "3,\x82\xa0", "3,z", 1)
	if got := readFile(t, "t.csv"); got != want {
		t.Fatalf("after an edit to another row the file is %d bytes, want %d (%s)", len(got), len(want), m.statusMsg)
	}
	editAndAutosave(t, m, 1, 0, "2", "9")
	want = strings.Replace(want, "2,"+sjisLong, "9,"+sjisLong, 1)
	if got := readFile(t, "t.csv"); got != want {
		t.Fatalf("after an edit to the long row's short cell the file is %d bytes, want %d (%s)", len(got), len(want), m.statusMsg)
	}
}

// TestLongRow_FromStdin is `cat big.csv | csvless`: the piped input is
// indexed as it grows. The long row, quoted across a line, arrives in
// pieces, split before the LF of its CRLF: it shows only once complete,
// whole and no more while it is the last row read and while rows follow
// it, and the rows after it read right once the pipe closes, the last
// with no line ending.
func TestLongRow_FromStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "piped.csv")
	quoted := "\"" + longCell + "\n" + longCell + "\""
	pieces := []string{"text,id\n" + quoted[:1<<23], quoted[1<<23:] + ",2\r", "\n", "after,0\nlast,"}
	if err := os.WriteFile(path, []byte(pieces[0]), 0o644); err != nil {
		t.Fatal(err)
	}
	writerDone := make(chan struct{})
	f, err := csvindex.OpenGrowing(path, writerDone, csvindex.Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	m := New(path, path, f, true, false, false, false)
	m.width, m.height = 80, 10
	waitRows := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); f.RowCount() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d rows read, want %d", f.RowCount(), n)
			}
		}
	}
	appendPiece := func(p string) {
		t.Helper()
		w, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.WriteString(p); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
	}

	appendPiece(pieces[1])
	time.Sleep(50 * time.Millisecond)
	if n := f.RowCount(); n != 1 {
		t.Fatalf("before the long row's LF, %d rows, want the header only", n)
	}
	appendPiece(pieces[2])
	waitRows(2)
	if raw, term, ok := f.RawRow(1); !ok || string(raw) != quoted+",2" || string(term) != "\r\n" {
		t.Errorf("the long row while the last one read: %d bytes, terminator %q, %v", len(raw), term, ok)
	}
	appendPiece(pieces[3])
	waitRows(3)
	if raw, term, ok := f.RawRow(1); !ok || string(raw) != quoted+",2" || string(term) != "\r\n" {
		t.Errorf("the long row with a row after it: %d bytes, terminator %q, %v", len(raw), term, ok)
	}
	if f.RawContains(1, []byte("after")) {
		t.Error("the long row reaches into the row after it")
	}

	close(writerDone)
	waitRows(4)
	for deadline := time.Now().Add(5 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the pipe's end")
		}
	}
	if n := m.dataRowCount(); n != 3 {
		t.Fatalf("%d data rows, want 3", n)
	}
	if v, _ := m.cellValue(0, 0); v != longCell+"\n"+longCell {
		t.Errorf("the long cell is %d bytes, want %d", len(v), 2*len(longCell)+1)
	}
	if v, _ := m.cellValue(0, 1); v != "2" {
		t.Errorf("the long row's id is %q, want \"2\"", v)
	}
	if v, _ := m.cellValue(1, 0); v != "after" {
		t.Errorf("the row after the long one reads %q, want \"after\"", v)
	}
	if v, ok := m.cellValue(2, 0); !ok || v != "last" {
		t.Errorf("the last row, with no line ending, reads %q, %v", v, ok)
	}
}

// TestLongRow_LastFromStdinWithNoLineEnding is a pipe that closes on the
// long row, with no line ending: the row is flushed at the end, whole.
func TestLongRow_LastFromStdinWithNoLineEnding(t *testing.T) {
	m, finish := newGrowingTestModel(t, "text,id\na,1\n"+longCell+",2")
	finish()
	if n := m.dataRowCount(); n != 2 {
		t.Fatalf("%d data rows, want 2", n)
	}
	if v, _ := m.cellValue(1, 0); v != longCell {
		t.Errorf("the long cell is %d bytes, want %d", len(v), len(longCell))
	}
	if v, _ := m.cellValue(1, 1); v != "2" {
		t.Errorf("the long row's id is %q, want \"2\"", v)
	}
}

// TestLongRow_QuoteInsideAField is a row longer than 16 MiB that isn't
// valid CSV: a quote inside its first field, then, after the ";"
// delimiter, a quoted field across a line break. The row ends after
// the quoted field, its cells read as written, and an edit to it writes
// back only the edited cell.
func TestLongRow_QuoteInsideAField(t *testing.T) {
	t.Chdir(t.TempDir())
	long := "x\"" + longCell
	orig := "text;note;id\n" + long + ";\"q\nr\";2\nafter;s;0\n"
	writeSJIS(t, "t.csv", orig)
	opts := csvindex.Options{Delimiter: ';'}
	m := openWithOptions(t, "t.csv", opts, false)
	if n := m.dataRowCount(); n != 2 {
		t.Fatalf("%d data rows, want 2", n)
	}
	for _, c := range []struct {
		row, col int
		want     string
	}{{0, 0, long}, {0, 1, "q\nr"}, {0, 2, "2"}, {1, 0, "after"}} {
		if v, _ := m.cellValue(c.row, c.col); v != c.want {
			t.Errorf("row %d col %d is %d bytes, want %d", c.row, c.col, len(v), len(c.want))
		}
	}
	editAndAutosave(t, m, 0, 2, "2", "9")
	if got, want := readFile(t, "t.csv"), strings.Replace(orig, "r\";2", "r\";9", 1); got != want {
		t.Fatalf("after an edit to the long row the file is %d bytes, want %d (%s)", len(got), len(want), m.statusMsg)
	}
	if v, _ := openWithOptions(t, "t.csv", opts, false).cellValue(0, 0); v != long {
		t.Errorf("opened again, the long cell is %d bytes, want %d", len(v), len(long))
	}
}
