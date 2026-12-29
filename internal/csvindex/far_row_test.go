package csvindex

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/edsrzf/mmap-go"
)

// TestFile_RowsPastOneTiB reads rows that start past 1 TiB, where the
// indexer panicked (#5): a short one, one too long for a Row to hold its
// length, and the last, with no line ending. The file is sparse, and the
// scan is resumed just before the rows, so the test reads only them.
func TestFile_RowsPastOneTiB(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a file may not be sparse there, and fill the disk")
	}
	const start = 1 << 40
	long := strings.Repeat("x", 1<<24) + "END"
	osFile, err := os.Create(filepath.Join(t.TempDir(), "far.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = osFile.Close() }()
	if _, err := osFile.WriteAt([]byte("a,1\nb,\"2\n3\"\r\n"+long+",4\nc,5"), start); err != nil {
		t.Skipf("no file of 1 TiB here: %v", err)
	}
	data, err := mmap.Map(osFile, mmap.RDONLY, 0)
	if err != nil {
		t.Skipf("can't map 1 TiB here: %v", err)
	}
	defer func() { _ = data.Unmap() }()

	f := &File{content: data, delimiter: ','}
	add := func(r Row) bool {
		f.rows.add(r)
		return true
	}
	st := scanFrom(data, []byte{','}, scanState{pos: start, recordStart: start}, add, f.noteEnd)
	flushTail(data, st, add, f.noteEnd)

	want := [][2]string{{"a", "1"}, {"b", "2\n3"}, {long, "4"}, {"c", "5"}}
	if n := f.RowCount(); n != len(want) {
		t.Fatalf("%d rows, want %d", n, len(want))
	}
	for i, w := range want {
		got, err := f.Row(i)
		if err != nil || len(got) != 2 || got[0] != w[0] || got[1] != w[1] {
			t.Errorf("row %d: %d cells, %v", i, len(got), err)
		}
		if raw, _, ok := f.RawRow(i); !ok || !strings.HasPrefix(string(raw), w[0]) {
			t.Errorf("RawRow(%d) is %d bytes, %v", i, len(raw), ok)
		}
		if v, ok := f.FieldAt(i, 1); !ok || v != w[1] {
			t.Errorf("FieldAt(%d, 1) = %q, %v; want %q", i, v, ok, w[1])
		}
	}
}
