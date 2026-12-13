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
		// The header itself, left out: the rows after it decide.
		{"\"Qty\"x,tag\n10,a\n11,b\n", false},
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
