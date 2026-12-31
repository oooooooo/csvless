package csvindex

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// found is what a scan gave: its rows, and the ends of the long ones.
type found struct {
	rows []Row
	ends []longEnd
}

func (f *found) visit(r Row) bool        { f.rows = append(f.rows, r); return true }
func (f *found) noteLong(r Row, end int) { f.ends = append(f.ends, longEnd{r.Offset(), int64(end)}) }

func goOn() bool { return true }

// TestScanAhead_FindsWhatScanFinds compares it with one scan from start to
// end, over content made of what a guess can go wrong at, cut into pieces
// at every kind of place.
func TestScanAhead_FindsWhatScanFinds(t *testing.T) {
	old := aheadRows
	defer func() { aheadRows = old }()
	rnd := rand.New(rand.NewPCG(3, 5))
	parts := []string{"a", "1", ",", ",", "\n", "\n", "\r\n", "\r", `"`, `"`, `""`, `"x,` + "\n" + `y"`, "、", "", strings.Repeat("z", 40)}
	for range 3000 {
		var b bytes.Buffer
		for range rnd.IntN(60) {
			b.WriteString(parts[rnd.IntN(len(parts))])
		}
		data := b.Bytes()
		delimiter := []byte(",")
		if rnd.IntN(4) == 0 {
			delimiter = []byte("、")
		}
		var want found
		scan(data, delimiter, want.visit, want.noteLong, goOn)
		for _, piece := range []int{1, 2, 7, 32, 1000} {
			for _, workers := range []int{1, 4} {
				aheadRows = []int{1, 3, old}[rnd.IntN(3)]
				var got found
				scanAhead(data, delimiter, piece, workers, got.visit, got.noteLong, goOn)
				if !slices.Equal(got.rows, want.rows) {
					t.Fatalf("%q in pieces of %d, %d workers: rows %v; want %v", data, piece, workers, got.rows, want.rows)
				}
			}
		}
	}
}

// TestScanAhead_LongRows: rows longer than a Row can say, longer than a
// piece, and with line breaks in quotes.
func TestScanAhead_LongRows(t *testing.T) {
	for _, most := range []int{1, 2, aheadRows} {
		t.Run(strconv.Itoa(most), func(t *testing.T) {
			defer func(old int) { aheadRows = old }(aheadRows)
			aheadRows = most
			testLongRows(t)
		})
	}
}

func testLongRows(t *testing.T) {
	t.Helper()
	long := strings.Repeat("0123456789", 7000)
	data := []byte("h,i\n" + long + ",1\r\n" + strings.Repeat("a,b\n", 9000) + `"` + strings.ReplaceAll(long, "9", "\n") + `",2` + "\n1,2\n" + long)
	var want found
	scan(data, []byte(","), want.visit, want.noteLong, goOn)
	if len(want.ends) != 3 {
		t.Fatalf("%d long rows; want 3", len(want.ends))
	}
	for _, piece := range []int{100, 5000, 1 << 16, 1 << 20} {
		var got found
		scanAhead(data, []byte(","), piece, 3, got.visit, got.noteLong, goOn)
		if !slices.Equal(got.rows, want.rows) || !slices.Equal(got.ends, want.ends) {
			t.Errorf("pieces of %d: %d rows, ends %v; want %d rows, ends %v", piece, len(got.rows), got.ends, len(want.rows), want.ends)
		}
	}
}

// TestScanAhead_Stops: when visit or more says so, with no row after it,
// and with no goroutine left reading, for Close unmaps the data next.
func TestScanAhead_Stops(t *testing.T) {
	data := []byte(strings.Repeat("a,b\n", 100_000))
	before := runtime.NumGoroutine()
	rows := 0
	scanAhead(data, []byte(","), 1000, 4, func(Row) bool { rows++; return rows < 777 }, nil, goOn)
	if rows != 777 {
		t.Errorf("visit said no at row 777; it was given %d", rows)
	}
	var got found
	asked := 0
	scanAhead(data, []byte(","), 1000, 4, got.visit, nil, func() bool { asked++; return asked < 5 })
	if len(got.rows) > 4*1000/4 {
		t.Errorf("%d rows after more said no at the 5th piece", len(got.rows))
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines are left", after-before)
	}
}

// TestIndexFully_InPieces: a file large enough is indexed as a small one
// is, with its progress published as before.
func TestIndexFully_InPieces(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(3)) // two goroutines scan ahead
	var b bytes.Buffer
	for i := 0; b.Len() < 3*aheadAtLeast; i++ {
		if i%50 == 0 {
			fmt.Fprintf(&b, "%d,\"two\nlines, \"\"%d\"\"\"\n", i, i)
			continue
		}
		fmt.Fprintf(&b, "%d,plain\n", i)
	}
	want := Scan(b.Bytes())
	f := openContent(t, b.Bytes(), Options{Delimiter: ','})
	if got := f.RowCount(); got != len(want) {
		t.Fatalf("%d rows; want %d", got, len(want))
	}
	for i, r := range want {
		if got := f.rows.at(i); got != r {
			t.Fatalf("row %d is %v; want %v", i, got, r)
		}
	}
}

// TestIndexFully_CutShortInPieces: a large file cut by another program as
// it is indexed keeps the rows before the cut, and says so.
func TestIndexFully_CutShortInPieces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't shorten a mapped file")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(3)) // two goroutines scan ahead
	const row = "1234567\n"
	n := 3 * aheadAtLeast / len(row)
	path := writeTemp(t, strings.Repeat(row, n))
	old := indexingStarts
	t.Cleanup(func() { indexingStarts = old })
	indexingStarts = func() {
		if err := os.Truncate(path, int64(n/2*len(row))); err != nil {
			t.Error(err)
		}
	}
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for deadline := time.Now().Add(10 * time.Second); f.IndexErr() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("indexing never reported the cut")
		}
	}
	if err := f.IndexErr(); !errors.Is(err, ErrCutShort) {
		t.Errorf("IndexErr = %v, want ErrCutShort", err)
	}
	if got := f.RowCount(); got < n/2-1 {
		t.Errorf("%d rows are left of the %d before the cut", got, n/2)
	}
	if row, err := f.Row(n/2 - 2); err != nil || row[0] != "1234567" {
		t.Errorf("the row before the cut: %q, %v", row, err)
	}
}

// TestScanAhead_LineBreaksInALongCell: each one looks like a row to a
// goroutine that guessed wrong. Their places took 8 bytes a line break,
// for two pieces a CPU: over 100 MB with 28 CPUs.
func TestScanAhead_LineBreaksInALongCell(t *testing.T) {
	data := []byte("h\n\"" + strings.Repeat("\n", 32<<20) + "\"\nlast\n")
	var got found
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	scanAhead(data, []byte(","), aheadPiece, 8, got.visit, got.noteLong, goOn)
	runtime.ReadMemStats(&after)
	if len(got.rows) != 3 {
		t.Errorf("%d rows; want 3", len(got.rows))
	}
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 60 { // 161 with every line break kept
		t.Errorf("%d MB allocated for 3 rows", mb)
	}
}
