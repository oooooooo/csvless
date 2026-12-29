package csvindex

import (
	"fmt"
	"strings"
	"testing"
)

// TestFile_RowsLongerThanThePackedLength covers a record whose length is
// at or past maxRowLength, the most a Row packs: each read of it (Row,
// FieldAt, FieldsFunc, RawRow, RawContains) must see the record whole and
// no more, wherever it sits (before another record, or last, with or
// without a line ending), with LF or CRLF, and quoted across lines.
func TestFile_RowsLongerThanThePackedLength(t *testing.T) {
	cell := func(n int) string { return strings.Repeat("x", n-3) + "END" }
	quoted := "\"" + strings.Repeat("x", 1<<24) + "\"\"\n\r\nEND\""
	cases := []struct {
		name    string
		content string
		row     int
		want    []string // the row's cells
		raw     string   // RawRow's raw bytes
		term    string   // RawRow's terminator
		rows    int
	}{
		{"one under the limit", "h\n" + cell(int(maxRowLength)-1) + "\nb\n", 1, []string{cell(int(maxRowLength) - 1)}, cell(int(maxRowLength) - 1), "\n", 3},
		{"at the limit", "h\n" + cell(int(maxRowLength)) + "\nb\n", 1, []string{cell(int(maxRowLength))}, cell(int(maxRowLength)), "\n", 3},
		{"one past the limit", "h\n" + cell(int(maxRowLength)+1) + "\nb\n", 1, []string{cell(int(maxRowLength) + 1)}, cell(int(maxRowLength) + 1), "\n", 3},
		{"CRLF", "h\r\n" + cell(1<<25) + "\r\nb\r\n", 1, []string{cell(1 << 25)}, cell(1 << 25), "\r\n", 3},
		{"two cells", "h,i\n7," + cell(1<<24) + "\nb,c\n", 1, []string{"7", cell(1 << 24)}, "7," + cell(1<<24), "\n", 3},
		{"last, with a line ending", "h\n" + cell(1<<24) + "\n", 1, []string{cell(1 << 24)}, cell(1 << 24), "\n", 2},
		{"last, with no line ending", "h\n" + cell(1<<24), 1, []string{cell(1 << 24)}, cell(1 << 24), "", 2},
		// A bare CR at the very end is the record's, not a line ending,
		// but no cell shows it, as for a short row.
		{"last, ending in a bare CR", "h\n" + cell(1<<24) + "\r", 1, []string{cell(1 << 24)}, cell(1<<24) + "\r", "", 2},
		// The quoted CRLF reads as LF, as encoding/csv reads it.
		{"quoted across lines", "h\n" + quoted + "\nb\n", 1, []string{strings.Repeat("x", 1<<24) + "\"\n\nEND"}, quoted, "\n", 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := OpenBytes([]byte(tc.content), Options{Delimiter: ','})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			waitIndexed(t, f)
			if n := f.RowCount(); n != tc.rows {
				t.Fatalf("%d rows, want %d", n, tc.rows)
			}
			got, err := f.Row(tc.row)
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("Row = %d cells, %v; want %d", len(got), err, len(tc.want))
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("Row cell %d is %d bytes, want %d", i, len(got[i]), len(tc.want[i]))
				}
				if v, ok := f.FieldAt(tc.row, i); !ok || v != tc.want[i] {
					t.Errorf("FieldAt(%d) is %d bytes, %v; want %d", i, len(v), ok, len(tc.want[i]))
				}
			}
			var cells int
			f.FieldsFunc(tc.row, func(col int, value []byte) bool {
				if col >= len(tc.want) {
					t.Errorf("FieldsFunc gave a cell %d", col)
					return false
				}
				if string(value) != tc.want[col] {
					t.Errorf("FieldsFunc cell %d is %d bytes, want %d", col, len(value), len(tc.want[col]))
				}
				cells++
				return true
			})
			if cells != len(tc.want) {
				t.Errorf("FieldsFunc gave %d cells, want %d", cells, len(tc.want))
			}
			raw, term, ok := f.RawRow(tc.row)
			if !ok || string(raw) != tc.raw || string(term) != tc.term {
				t.Errorf("RawRow = %d bytes, terminator %q, %v; want %d, %q", len(raw), term, ok, len(tc.raw), tc.term)
			}
			if !f.RawContains(tc.row, []byte("END")) {
				t.Error("RawContains misses the text past the packed length")
			}
			if tc.rows == 3 {
				wantNext := "[b]"
				if len(tc.want) == 2 {
					wantNext = "[b c]"
				}
				if next, err := f.Row(2); err != nil || fmt.Sprint(next) != wantNext {
					t.Errorf("the next row reads %q, %v; want %s", next, err, wantNext)
				}
				if f.RawContains(1, []byte("b")) {
					t.Error("RawContains of the long row reaches into the next one")
				}
			}
		})
	}
}

// TestScan_RowsLongerThanThePackedLength is Scan, the index without a
// File, read with the package's functions: the long record, quoted
// across a line, is whole and the next one starts where it should.
func TestScan_RowsLongerThanThePackedLength(t *testing.T) {
	long := strings.Repeat("x", 1<<24) + "\nEND"
	data := []byte("h,i\n\"" + long + "\",tail\r\nb,c")
	rows := Scan(data)
	if len(rows) != 3 {
		t.Fatalf("%d rows, want 3", len(rows))
	}
	if got, err := Fields(data, rows[1], ','); err != nil || len(got) != 2 || got[0] != long || got[1] != "tail" {
		t.Errorf("Fields of the long row: %d cells, %v", len(got), err)
	}
	if v, ok := Field(data, rows[1], 1, ','); !ok || v != "tail" {
		t.Errorf("Field 1 = %q, %v; want \"tail\"", v, ok)
	}
	if v, ok := FieldBytes(data, rows[1], 0, ','); !ok || string(v) != long {
		t.Errorf("FieldBytes 0 is %d bytes, %v; want %d", len(v), ok, len(long))
	}
	var cells []string
	FieldsFunc(data, rows[1], ',', func(_ int, value []byte) bool {
		cells = append(cells, string(value))
		return true
	})
	if len(cells) != 2 || cells[0] != long || cells[1] != "tail" {
		t.Errorf("FieldsFunc gave %d cells", len(cells))
	}
	if got, err := Fields(data, rows[2], ','); err != nil || fmt.Sprint(got) != "[b c]" {
		t.Errorf("the next row is %q, %v", got, err)
	}
}

// TestFile_LongRowFoundByTheFullIndex is the long row past the rows Open
// reads before it returns: only the background index finds it.
func TestFile_LongRowFoundByTheFullIndex(t *testing.T) {
	long := strings.Repeat("x", 1<<24) + "END"
	data := []byte("h,i\n" + strings.Repeat("a,1\n", 1500) + long + ",2\r\nb,3\n")
	f, err := OpenBytes(data, Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if n := f.RowCount(); n != 1503 {
		t.Fatalf("%d rows, want 1503", n)
	}
	if v, ok := f.FieldAt(1501, 1); !ok || v != "2" {
		t.Errorf("FieldAt(1501, 1) = %q, %v; want \"2\"", v, ok)
	}
	if raw, term, ok := f.RawRow(1501); !ok || string(raw) != long+",2" || string(term) != "\r\n" {
		t.Errorf("RawRow(1501) is %d bytes, terminator %q, %v", len(raw), term, ok)
	}
	if got, err := f.Row(1502); err != nil || fmt.Sprint(got) != "[b 3]" {
		t.Errorf("Row(1502) = %q, %v", got, err)
	}
}

// TestFile_LongShiftJISRowWithExceptions is a long Shift_JIS row of
// NEC-selected codes (EE EF), which don't decode to what Windows writes
// back, read back raw both from the recorded exceptions and from the copy
// of the file Open keeps when there are too many. The codes decode to 12
// MiB, and ASCII follows them.
func TestFile_LongShiftJISRowWithExceptions(t *testing.T) {
	long := strings.Repeat("\xee\xef", 1<<22) + strings.Repeat("x", 1<<22) + "END"
	content := "h,i\n" + long + ",2\nb,3\n"
	for name, limit := range map[string]int{"exceptions": 1 << 30, "copy of the file": 0} {
		t.Run(name, func(t *testing.T) {
			withSJISExceptionLimit(t, func(int) int { return limit })
			f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			if copied := f.sjisRaw != nil; copied != (limit == 0) {
				t.Fatalf("copy of %d bytes, %d exceptions", len(f.sjisRaw), len(f.sjisExceptions))
			}
			if !f.rows.at(1).long() {
				t.Fatalf("the row is %d bytes decoded, not past the limit", f.rows.at(1).Length())
			}
			if raw, term, ok := f.RawRow(1); !ok || string(raw) != long+",2" || string(term) != "\n" {
				t.Errorf("RawRow(1) is %d bytes, terminator %q, %v; want %d", len(raw), term, ok, len(long)+2)
			}
			if raw, _, ok := f.RawRow(2); !ok || string(raw) != "b,3" {
				t.Errorf("RawRow(2) = %q, %v", raw, ok)
			}
			if v, ok := f.FieldAt(1, 1); !ok || v != "2" {
				t.Errorf("FieldAt(1, 1) = %q, %v", v, ok)
			}
		})
	}
}

// TestFile_LongRowsReadWhileIndexing reads the last row found so far, over
// and over, in a file whose every other row is too long for a Row to hold
// its length: its end is there as soon as the row is.
func TestFile_LongRowsReadWhileIndexing(t *testing.T) {
	long := strings.Repeat("x", int(maxRowLength))
	data := []byte("h,i\n" + strings.Repeat("a,1\n"+long+",2\n", 1500))
	f, err := OpenBytes(data, Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for done := false; !done; {
		done = f.Indexed()
		i := f.RowCount() - 1
		want := [2]string{"a", "1"}
		if i%2 == 0 {
			want = [2]string{long, "2"}
		}
		if got, err := f.Row(i); err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("row %d: %d cells, %v", i, len(got), err)
		}
	}
	if n := f.RowCount(); n != 3001 {
		t.Errorf("%d rows, want 3001", n)
	}
}
