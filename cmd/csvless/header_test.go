package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestResolveHeader_EmptyCellsInANumericColumn is `csvless file.csv` (and
// `cat file.csv | csvless`) with no -header flag on a file whose numeric
// column has empty cells, such as one a save of an emptied cell wrote as
// `""`. The empty cells were counted as text, so the column stopped
// telling a text first row from its numbers and that row was shown as
// data; they now count as no value, as DuckDB and qsv sniff count them.
func TestResolveHeader_EmptyCellsInANumericColumn(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		emptyRow   int // a row whose first cell must decode as one empty cell
		wantHeader bool
	}{
		{"one column, a cell emptied by a save", "label\n\"\"\n2\n", 1, true},
		{"one column, one of three emptied", "label\n1\n\"\"\n2\n", 2, true},
		{"two columns", "a,b\n1,x\n,y\n2,z\n", 2, true},
		// Under 3/4 of the cells with a value are numbers: no header.
		{"one column, too few numbers", "label\n1\n\"\"\nx\n", 2, false},
	}
	for _, tc := range cases {
		for _, stdin := range []bool{false, true} {
			name := tc.name
			if stdin {
				name += ", from stdin"
			}
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "t.csv")
				if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
				var file *csvindex.File
				var err error
				if stdin {
					// The pipe stays open until every row has been read, as
					// for a short `cat` that has written it all.
					done := make(chan struct{})
					defer close(done)
					file, err = csvindex.OpenGrowing(path, done, csvindex.Options{})
				} else {
					file, err = csvindex.Open(path, csvindex.Options{})
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = file.Close() })
				rows := strings.Count(tc.content, "\n")
				for deadline := time.Now().Add(2 * time.Second); file.RowCount() < rows; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%d of %d rows read", file.RowCount(), rows)
					}
				}
				if row, err := file.Row(tc.emptyRow); err != nil || len(row) == 0 || row[0] != "" {
					t.Fatalf("row %d = %q, %v; want its first cell empty", tc.emptyRow, row, err)
				}
				if noHeader := resolveHeader(file, false, false); noHeader == tc.wantHeader {
					t.Errorf("resolveHeader: noHeader = %v, want the first row a header: %v", noHeader, tc.wantHeader)
				}
			})
		}
	}
}

// TestResolveHeader_RowsWithQuotesOutOfPlace is `csvless file.csv` with no
// -header flag on a file with rows that aren't valid CSV, a quote where no
// field starts. Those rows are shown as written, but they are left out of
// the header detection, as when they couldn't be read: a field such as
// b"q" is text in a column of numbers only because of its quotes. The
// rows after `5" screen` were part of it, and are read now.
func TestResolveHeader_RowsWithQuotesOutOfPlace(t *testing.T) {
	for _, tc := range []struct {
		content    string
		wantHeader bool
	}{
		{"Qty,tag\n10,a\nn,b\"q\"\n", true},
		{"id\nok\nx,y,needle,bad\"quote\"field\n", false},
		{"size,name\n5\" screen,tv\n7,phone\n9,tablet\n", true},
		// In row 0, only the column of the cell is left out: here it was
		// the one that told the header.
		{"\"Qty\"x,tag\n10,a\n11,b\n", false},
		{"id,na\"me,price\n1,a,3\n2,b,4\n", true},
		// Row 1, taken for row 0, was a header beside the rows after it.
		{"1,5\" pipe,12\n2,bolt,\n3,nut,7\n4,screw,9\n5,nail,3\n", false},
		{"1,2,5\"\nx,y,z\n3,4,5\n6,7,8\n9,1,2\n", false},
		// Text in a column of numbers only because of its quote.
		{"5\",bolt\n3,nut\n4,screw\n7,nail\n", false},
		{"5\"\n3\n4\n7\n", false},
		{"a\"b,c\"d\ne,\n1,2\n3,4\n5,6\n", false},
		// Never closed, the quote takes in the rest of the file.
		{"a,\"b\nid,name\n1,2\n3,4\n", false},
	} {
		t.Run(tc.content, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.csv")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			file, err := csvindex.Open(path, csvindex.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			for deadline := time.Now().Add(2 * time.Second); !file.Indexed(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for index")
				}
			}
			if noHeader := resolveHeader(file, false, false); noHeader == tc.wantHeader {
				t.Errorf("resolveHeader: noHeader = %v, want the first row a header: %v", noHeader, tc.wantHeader)
			}
		})
	}
}

// TestResolveHeader_ManyMalformedCells is a first row of many cells with
// a quote out of place, and as many without after them: leaving their columns out takes time in proportion
// to the row, not to its square, which held up the first screen for
// seconds. The guess is the one the last column gives.
func TestResolveHeader_ManyMalformedCells(t *testing.T) {
	const cols = 20_000
	content := strings.Repeat("a\"b,", cols) + strings.Repeat("c,", cols) + "price\n" +
		strings.Repeat(strings.Repeat("x,", 2*cols)+"5\n", 20)
	file, err := csvindex.OpenBytes([]byte(content), csvindex.Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	for deadline := time.Now().Add(5 * time.Second); !file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
	}
	start := time.Now()
	if resolveHeader(file, false, false) {
		t.Error("the first row is taken for data, want a header")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the guess took %v", took)
	}
}

// TestResolveHeader_InputThatEndsAtOnce is `printf ... | csvless`: all of
// the input is there, and its end, before any row is read. The guess was
// made from no rows, and the header shown as data each time.
func TestResolveHeader_InputThatEndsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		wantHeader    bool
		rows          int
	}{
		{"a header", "id,name\n1,a\n2,b\n", true, 3},
		{"no line ending at the end", "id,name\n1,a", true, 2},
		{"no header", "1,a\n2,b\n", false, 2},
		{"one row with no line ending", "id,name", false, 1},
		{"nothing", "", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 20 {
				path := filepath.Join(t.TempDir(), "t.csv")
				if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
				ended := make(chan struct{})
				close(ended)
				start := time.Now()
				file, err := csvindex.OpenGrowing(path, ended, csvindex.Options{})
				if err != nil {
					t.Fatal(err)
				}
				took := time.Since(start)
				noHeader, rows := resolveHeader(file, false, false), file.RowCount()
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				if noHeader == tc.wantHeader || rows != tc.rows {
					t.Fatalf("header %v from %d rows, want %v from %d", !noHeader, rows, tc.wantHeader, tc.rows)
				}
				if took > 900*time.Millisecond {
					t.Fatalf("it took %v to open", took)
				}
			}
		})
	}
}
