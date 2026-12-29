//go:build linux && (amd64 || arm64)

package csvindex

import (
	"strings"
	"syscall"
	"testing"
)

// TestFile_RowsPastOneTiB reads rows that start past 1 TiB, where the
// indexer panicked (#5): a short one, one too long for a Row to hold its
// length, and the last, with no line ending. The bytes before them are
// address space only: the scan is resumed just before the rows, so
// nothing else is read or takes memory.
func TestFile_RowsPastOneTiB(t *testing.T) {
	const start = 1 << 40
	long := strings.Repeat("x", 1<<24) + "END"
	tail := "a,1\nb,\"2\n3\"\r\n" + long + ",4\nc,5"
	data, err := syscall.Mmap(-1, 0, start+len(tail), syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON|syscall.MAP_NORESERVE)
	if err != nil {
		t.Skipf("no 1 TiB of address space here: %v", err)
	}
	defer func() { _ = syscall.Munmap(data) }()
	copy(data[start:], tail)

	f := &File{content: data, delimiter: ','}
	add := func(r Row) bool {
		f.rows.add(r)
		return true
	}
	st := scanFrom(data, []byte{','}, scanState{pos: start, recordStart: start}, add, f.rows.noteEnd)
	flushTail(data, st, add, f.rows.noteEnd)

	want := [][2]string{{"a", "1"}, {"b", "2\n3"}, {long, "4"}, {"c", "5"}}
	wantRaw := [][2]string{{"a,1", "\n"}, {"b,\"2\n3\"", "\r\n"}, {long + ",4", "\n"}, {"c,5", ""}}
	if n := f.RowCount(); n != len(want) {
		t.Fatalf("%d rows, want %d", n, len(want))
	}
	for i, w := range want {
		got, err := f.Row(i)
		if err != nil || len(got) != 2 || got[0] != w[0] || got[1] != w[1] {
			t.Errorf("row %d: %d cells, %v", i, len(got), err)
		}
		if raw, end, ok := f.RawRow(i); !ok || string(raw) != wantRaw[i][0] || string(end) != wantRaw[i][1] {
			t.Errorf("RawRow(%d) is %d bytes, line ending %q, %v", i, len(raw), end, ok)
		}
		if v, ok := f.FieldAt(i, 1); !ok || v != w[1] {
			t.Errorf("FieldAt(%d, 1) = %q, %v; want %q", i, v, ok, w[1])
		}
	}
}
