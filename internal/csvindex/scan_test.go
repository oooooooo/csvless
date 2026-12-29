package csvindex

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func rowBytes(data []byte, r Row) string {
	return string(data[r.Offset() : r.Offset()+r.Length()])
}

func TestScan_Simple(t *testing.T) {
	data := []byte("a,b,c\n1,2,3\n")
	rows := Scan(data)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if got := rowBytes(data, rows[0]); got != "a,b,c" {
		t.Errorf("row0 = %q, want %q", got, "a,b,c")
	}
	if got := rowBytes(data, rows[1]); got != "1,2,3" {
		t.Errorf("row1 = %q, want %q", got, "1,2,3")
	}
}

func TestScan_NoTrailingNewline(t *testing.T) {
	data := []byte("a,b\n1,2")
	rows := Scan(data)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if got := rowBytes(data, rows[1]); got != "1,2" {
		t.Errorf("row1 = %q, want %q", got, "1,2")
	}
}

func TestScan_QuotedEmbeddedNewline(t *testing.T) {
	data := []byte("\"a,b\nc\",d\n1,2\n")
	rows := Scan(data)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	want0 := "\"a,b\nc\",d"
	if got := rowBytes(data, rows[0]); got != want0 {
		t.Errorf("row0 = %q, want %q", got, want0)
	}
	if got := rowBytes(data, rows[1]); got != "1,2" {
		t.Errorf("row1 = %q, want %q", got, "1,2")
	}
}

func TestScan_EscapedQuote(t *testing.T) {
	data := []byte("\"He said \"\"hi\"\"\",2\nx,y\n")
	rows := Scan(data)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	want0 := "\"He said \"\"hi\"\"\",2"
	if got := rowBytes(data, rows[0]); got != want0 {
		t.Errorf("row0 = %q, want %q", got, want0)
	}
}

func TestScan_CRLF(t *testing.T) {
	data := []byte("a,b\r\n1,2\r\n")
	rows := Scan(data)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	// trailing \r must not leak into the row span
	if got := rowBytes(data, rows[0]); got != "a,b" {
		t.Errorf("row0 = %q, want %q", got, "a,b")
	}
	if got := rowBytes(data, rows[1]); got != "1,2" {
		t.Errorf("row1 = %q, want %q", got, "1,2")
	}
}

func TestScan_BlankLineIsEmptyRow(t *testing.T) {
	data := []byte("a,b\n\n1,2\n")
	rows := Scan(data)

	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(rows), rows)
	}
	if rows[1].Length() != 0 {
		t.Errorf("row1 length = %d, want 0", rows[1].Length())
	}
}

func TestScan_EmptyInput(t *testing.T) {
	rows := Scan([]byte{})
	if len(rows) != 0 {
		t.Fatalf("got %d rows, want 0", len(rows))
	}
}

// TestScan_ManyQuoteFreeRowsStaysFast guards against a real regression
// caught during development of scanFrom's bytes.IndexByte-based scan:
// an early version searched the *entire remaining* data for a '"' on every
// row, unbounded, so a quote-free file (the common case for real CSVs) made
// the whole scan O(n²) instead of O(n) — a 300K-row file that should take
// milliseconds instead timed out under a 5s deadline. This deliberately
// mirrors internal/layout's TestWrap_HugeCellStaysFast: a generous wall-clock
// bound (comfortably clears on a correct near-linear scan, but would badly
// miss it under quadratic blowup) rather than asserting on parsed content
// alone, since content-only assertions can't tell "fast" from "slow" apart.
func TestScan_ManyQuoteFreeRowsStaysFast(t *testing.T) {
	const rows = 200000
	var b strings.Builder
	for i := range rows {
		b.WriteString(strconv.Itoa(i))
		b.WriteString(",x\n")
	}
	data := []byte(b.String())

	start := time.Now()
	got := Scan(data)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Errorf("Scan of %d quote-free rows took %v, want it near-linear in size", rows, elapsed)
	}
	if len(got) != rows {
		t.Fatalf("got %d rows, want %d", len(got), rows)
	}
}

func TestScan_OffsetsAreCorrect(t *testing.T) {
	data := []byte("aa,bb\nccc,d\n")
	rows := Scan(data)

	want := []Row{
		newRow(0, 5),
		newRow(6, 5),
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v, want %+v", rows, want)
	}
}

func TestRow_Size(t *testing.T) {
	if got := unsafe.Sizeof(Row(0)); got != 8 {
		t.Errorf("unsafe.Sizeof(Row) = %d, want 8", got)
	}
}

func TestNewRow_RoundTripsAtPackedLimits(t *testing.T) {
	for _, tc := range []struct {
		name           string
		offset, length int64
	}{
		{"zero", 0, 0},
		{"maxLength", 0, maxRowLength},
		{"1 TiB", 1 << 40, 5}, // panicked (#5)
		{"maxOffset", maxRowOffset, 0},
		{"both maxed", maxRowOffset, maxRowLength},
	} {
		r := newRow(tc.offset, tc.length)
		if got := r.Offset(); got != tc.offset {
			t.Errorf("%s: Offset() = %d, want %d", tc.name, got, tc.offset)
		}
		if got := r.Length(); got != tc.length {
			t.Errorf("%s: Length() = %d, want %d", tc.name, got, tc.length)
		}
	}
}

func TestNewRow_PanicsOnOffsetOverflow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected newRow to panic when offset exceeds the packed limit")
		}
	}()
	newRow(maxRowOffset+1, 0)
}
