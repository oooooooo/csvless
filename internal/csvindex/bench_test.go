package csvindex

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func benchFile(b *testing.B, content string) *File {
	b.Helper()
	path := filepath.Join(b.TempDir(), "bench.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}
	f, err := Open(path, Options{})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			b.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	b.Cleanup(func() { _ = f.Close() })
	return f
}

func BenchmarkRawContains_NoMatch(b *testing.B) {
	huge := strings.Repeat("x", 280000)
	content := "a,b\n" + huge + ",tail\n"
	f := benchFile(b, content)
	query := []byte("needle")
	b.ReportAllocs()
	for b.Loop() {
		if f.RawContains(1, query) {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkRawContains_Match(b *testing.B) {
	huge := strings.Repeat("x", 280000) + "needle"
	content := "a,b\n" + huge + ",tail\n"
	f := benchFile(b, content)
	query := []byte("needle")
	b.ReportAllocs()
	for b.Loop() {
		if !f.RawContains(1, query) {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkRow_HugeCell(b *testing.B) {
	huge := strings.Repeat("x", 280000)
	content := "a,b\n" + huge + ",tail\n"
	f := benchFile(b, content)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.Row(1); err != nil {
			b.Fatalf("Row: %v", err)
		}
	}
}

func BenchmarkFieldAt_WideRow(b *testing.B) {
	var fields []string
	for i := range 50 {
		fields = append(fields, "col"+string(rune('A'+i%26)))
	}
	content := strings.Join(fields, ",") + "\n" + strings.Join(fields, ",") + "\n"
	f := benchFile(b, content)
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := f.FieldAt(1, 49); !ok {
			b.Fatal("FieldAt out of range")
		}
	}
}

// scanManyRowsCSV builds a CSV with n short, uniform rows — big enough
// (hundreds of thousands of rows) that Scan's []Row slice must grow past
// many capacity doublings, which is exactly the cost a size-based
// preallocation is meant to avoid.
func scanManyRowsCSV(n int) []byte {
	var sb strings.Builder
	sb.WriteString("id,name,dept,region\n")
	for i := range n {
		sb.WriteString("1234,employee-")
		sb.WriteString(strings.Repeat("x", i%7))
		sb.WriteString(",Engineering,West\n")
	}
	return []byte(sb.String())
}

// BenchmarkScan_ManyRows exercises Scan's own row-slice growth in isolation
// (no File, no mmap) on a CSV large enough for slice-growth reallocation to
// dominate — the shape a size-based preallocation targets.
func BenchmarkScan_ManyRows(b *testing.B) {
	data := scanManyRowsCSV(300000)
	b.ReportAllocs()
	for b.Loop() {
		rows := Scan(data)
		if len(rows) != 300001 {
			b.Fatalf("got %d rows, want 300001", len(rows))
		}
	}
}

// BenchmarkRow_SmallRows exercises the per-call overhead of Row/Fields on
// ordinary short rows — the shape WriteCSV, search confirmation, and the
// filter/sum workers hit row-by-row across whole files. With rows this
// small the csv.Reader construction cost (a fresh 4KB bufio buffer per
// call) dominates, which BenchmarkRow_HugeCell's 280KB cell hides.
func BenchmarkRow_SmallRows(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("id,name,dept,region\n")
	for i := range 1000 {
		sb.WriteString("1234,employee-")
		sb.WriteString(strings.Repeat("x", i%7))
		sb.WriteString(",Engineering,West\n")
	}
	f := benchFile(b, sb.String())
	b.ReportAllocs()
	row := 1
	for b.Loop() {
		if _, err := f.Row(row); err != nil {
			b.Fatalf("Row: %v", err)
		}
		row++
		if row > 1000 {
			row = 1
		}
	}
}

// BenchmarkField_WideRow and BenchmarkFieldBytes_WideRow isolate the one
// difference between Field and its zero-copy sibling FieldBytes: whether
// the returned unquoted field is a fresh string() copy or a direct
// sub-slice of data. Both walk the same 50-column row to the same target
// column, so any allocs/op or ns/op delta between the two is exactly the
// cost of that copy.
func BenchmarkField_WideRow(b *testing.B) {
	var fields []string
	for i := range 50 {
		fields = append(fields, "col"+string(rune('A'+i%26)))
	}
	content := strings.Join(fields, ",") + "\n"
	data := []byte(content)
	row := Scan(data)[0]
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := Field(data, row, 49, ','); !ok {
			b.Fatal("Field out of range")
		}
	}
}

func BenchmarkFieldBytes_WideRow(b *testing.B) {
	var fields []string
	for i := range 50 {
		fields = append(fields, "col"+string(rune('A'+i%26)))
	}
	content := strings.Join(fields, ",") + "\n"
	data := []byte(content)
	row := Scan(data)[0]
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := FieldBytes(data, row, 49, ','); !ok {
			b.Fatal("FieldBytes out of range")
		}
	}
}

// BenchmarkFieldsFunc_WideRow vs BenchmarkRow_WideRowScan compares the two
// ways of asking "does any field in this wide row match?" — the shape
// findMatch/filterRows use for search and filter. Row+range decodes and
// allocates a string for every one of the 50 columns before a single
// comparison happens; FieldsFunc walks the same row without ever
// materializing a []string, only paying real work per field.
func buildWideRow(cols int) (data []byte, row Row) {
	var fields []string
	for i := range cols {
		fields = append(fields, "value"+strconv.Itoa(i))
	}
	content := strings.Join(fields, ",") + "\n"
	data = []byte(content)
	return data, Scan(data)[0]
}

func BenchmarkRow_WideRowScan(b *testing.B) {
	data, row := buildWideRow(50)
	needle := "value49"
	b.ReportAllocs()
	for b.Loop() {
		fields, err := Fields(data, row, ',')
		if err != nil {
			b.Fatalf("Fields: %v", err)
		}
		found := slices.Contains(fields, needle)
		if !found {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkFieldsFunc_WideRowScan(b *testing.B) {
	data, row := buildWideRow(50)
	needle := []byte("value49")
	b.ReportAllocs()
	for b.Loop() {
		found := false
		FieldsFunc(data, row, ',', func(_ int, value []byte) bool {
			if bytes.Equal(value, needle) {
				found = true
				return false
			}
			return true
		})
		if !found {
			b.Fatal("expected match")
		}
	}
}

// BenchmarkScan_ManyShortRows exercises indexing throughput and memory
// footprint of the Row array itself: 200k short rows means 200k Row
// values held live at once, so any change to Row's size (e.g. dropping
// Length) should show up directly in B/op here even if it's a wash on
// ns/op.
func BenchmarkScan_ManyShortRows(b *testing.B) {
	var sb strings.Builder
	for i := range 200_000 {
		sb.WriteString("1234,employee,Engineering,West")
		sb.WriteByte(byte('0' + i%10))
		sb.WriteByte('\n')
	}
	data := []byte(sb.String())
	b.ReportAllocs()
	for b.Loop() {
		rows := Scan(data)
		if len(rows) != 200_000 {
			b.Fatalf("got %d rows, want 200000", len(rows))
		}
	}
}
