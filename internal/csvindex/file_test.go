package csvindex

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "test.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

func waitIndexed(t *testing.T, f *File) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for indexing to finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFile_OpenAndReadRows(t *testing.T) {
	path := writeTemp(t, "name,age\nalice,30\nbob,25\n")

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()

	waitIndexed(t, f)

	if got := f.RowCount(); got != 3 {
		t.Fatalf("RowCount = %d, want 3", got)
	}

	header, err := f.Row(0)
	if err != nil {
		t.Fatalf("Row(0): %v", err)
	}
	if len(header) != 2 || header[0] != "name" || header[1] != "age" {
		t.Errorf("Row(0) = %v", header)
	}

	row1, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row1) != 2 || row1[0] != "alice" || row1[1] != "30" {
		t.Errorf("Row(1) = %v", row1)
	}
}

func TestFile_StripsLeadingUTF8BOM(t *testing.T) {
	path := writeTemp(t, "\xef\xbb\xbfname,age\nalice,30\n")

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()

	waitIndexed(t, f)

	header, err := f.Row(0)
	if err != nil {
		t.Fatalf("Row(0): %v", err)
	}
	if len(header) != 2 || header[0] != "name" || header[1] != "age" {
		t.Errorf("Row(0) = %v, want [name age] (leading BOM should not leak into the first field)", header)
	}

	row1, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row1) != 2 || row1[0] != "alice" || row1[1] != "30" {
		t.Errorf("Row(1) = %v", row1)
	}
}

func TestFile_QuickLookAvailableBeforeFullIndex(t *testing.T) {
	path := writeTemp(t, "a,b\n1,2\n3,4\n")

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()

	// Even without waiting for background indexing, the first rows must
	// already be available synchronously after Open returns.
	if f.RowCount() < 1 {
		t.Fatalf("RowCount = %d immediately after Open, want >= 1", f.RowCount())
	}
	row0, err := f.Row(0)
	if err != nil {
		t.Fatalf("Row(0): %v", err)
	}
	if row0[0] != "a" {
		t.Errorf("Row(0) = %v", row0)
	}
}

// TestFile_RowCountGrowsDuringBackgroundIndex: the rows found so far are
// there before the index is done. They used to come all at once at its
// end, so that on a file of gigabytes the cursor was stuck at row 500 for
// seconds.
func TestFile_RowCountGrowsDuringBackgroundIndex(t *testing.T) {
	const totalRows = 5*stopCheckInterval + 1
	path := writeTemp(t, strings.Repeat("a,b\n", totalRows))
	reached, goOn, _ := holdIndexAt(t, 2*stopCheckInterval)
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	defer goOn() // Close waits for the index
	reached()
	if n := f.RowCount(); n != 2*stopCheckInterval || f.Indexed() {
		t.Errorf("%d rows (indexed %v) while the index is under way, want %d", n, f.Indexed(), 2*stopCheckInterval)
	}
	goOn()
	waitIndexed(t, f)
	if got := f.RowCount(); got != totalRows {
		t.Errorf("final RowCount = %d, want %d", got, totalRows)
	}
}

func TestFile_EmptyFile(t *testing.T) {
	path := writeTemp(t, "")

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()

	waitIndexed(t, f)

	if got := f.RowCount(); got != 0 {
		t.Fatalf("RowCount = %d, want 0", got)
	}
}

// TestFile_CloseWhileRowReadsInFlight is a regression test for a real crash:
// quitting csvless while a background sort's key-extraction pass was still
// calling File.Row() raced Close's Unmap against that in-flight read,
// segfaulting inside encoding/csv's memmove over the now-unmapped mmap
// region. Close previously never took f.mu at all, so nothing serialized it
// against Row's RLock. Run with -race to catch the data race directly, not
// just rely on happening to reproduce the segfault.
func TestFile_CloseWhileRowReadsInFlight(t *testing.T) {
	var b []byte
	for range 5000 {
		b = append(b, []byte("a,b,c\n")...)
	}
	path := writeTemp(t, string(b))

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	waitIndexed(t, f)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				// Errors are expected once Close wins the race (the row
				// index is still valid, but the file is closed); the point
				// is that this must never crash the process.
				_, _ = f.Row(i % f.RowCount())
			}
		})
	}

	if err := f.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	close(stop)
	wg.Wait()
}

func TestFile_RawContains_FindsSubstringInAnyField(t *testing.T) {
	path := writeTemp(t, "a,b,c\n1,needle,3\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	if !f.RawContains(1, []byte("needle")) {
		t.Error("RawContains(1, \"needle\") = false, want true")
	}
	if f.RawContains(1, []byte("haystack")) {
		t.Error("RawContains(1, \"haystack\") = true, want false")
	}
}

func TestFile_RawContains_OutOfRangeIsFalse(t *testing.T) {
	path := writeTemp(t, "a,b\n1,2\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	if f.RawContains(-1, []byte("x")) {
		t.Error("RawContains(-1, ...) = true, want false")
	}
	if f.RawContains(f.RowCount(), []byte("x")) {
		t.Error("RawContains(RowCount(), ...) = true, want false")
	}
}

func TestFile_RawContains_NeverFalseNegativeVsRow(t *testing.T) {
	// RawContains's doc guarantees no false negatives: whenever a real
	// decoded field contains the query, the raw pre-filter must also
	// report a match, or findMatch's search would silently skip real
	// hits. Exercise this against a quoted field containing the search
	// term, a comma, and an escaped quote all at once.
	path := writeTemp(t, "a,b\n1,\"has a needle, and a \"\"quote\"\"\"\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	fields, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if !strings.Contains(fields[1], "needle") {
		t.Fatalf("test setup: decoded field %q doesn't contain %q", fields[1], "needle")
	}
	if !f.RawContains(1, []byte("needle")) {
		t.Error("RawContains(1, \"needle\") = false, want true (false negative)")
	}
}

func TestFile_AutoDetectsDelimiter(t *testing.T) {
	path := writeTemp(t, "a;b;c\n1;2;3\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	if got := f.Delimiter(); got != ';' {
		t.Errorf("Delimiter() = %q, want ';' (auto-detected)", got)
	}
	row, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row) != 3 || row[0] != "1" || row[1] != "2" || row[2] != "3" {
		t.Errorf("Row(1) = %v, want [1 2 3]", row)
	}
}

func TestFile_DelimiterOverrideSkipsDetection(t *testing.T) {
	// The content actually contains commas as data, not separators; a
	// wrong auto-detection would misparse it, so this exercises that an
	// explicit override is honored instead of DetectDelimiter's guess.
	path := writeTemp(t, "a|b\n\"x,y\"|2\n")
	f, err := Open(path, Options{Delimiter: '|'})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	if got := f.Delimiter(); got != '|' {
		t.Errorf("Delimiter() = %q, want '|' (explicit override)", got)
	}
	row, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row) != 2 || row[0] != "x,y" || row[1] != "2" {
		t.Errorf("Row(1) = %v, want [x,y 2]", row)
	}
}

// TestFile_ShiftJISHalfwidthKanaKenAllShape pins the full Open pipeline
// (detect -> decode -> scan -> Row) against the exact shape of the one
// real-world file this project keeps tripping over: KEN_ALL.CSV, Japan
// Post's postal-code table — Shift_JIS, quoted fields, and above all
// HALFWIDTH katakana, which Shift_JIS stores as single bytes in the
// 0xA1-0xDF range. Every one of those bytes is invalid UTF-8, so any
// regression that lets raw bytes through undetected fails loudly on this
// fixture where a fullwidth-only fixture (2-byte Shift_JIS, the existing
// test above) can slip through mojibake'd but structurally intact.
// csvlens (the Rust competitor) rejects this very file with "invalid
// UTF-8 in field 3" — field 3 is the halfwidth ﾎｯｶｲﾄﾞｳ below; opening it
// anyway is deliberate csvless behavior, not an accident to optimize away.
func TestFile_ShiftJISHalfwidthKanaKenAllShape(t *testing.T) {
	want := [][]string{
		{"01101", "060  ", "0600000", "ﾎｯｶｲﾄﾞｳ", "ｻｯﾎﾟﾛｼﾁｭｳｵｳｸ", "ｲｶﾆｹｲｻｲｶﾞﾅｲﾊﾞｱｲ", "北海道", "札幌市中央区", "以下に掲載がない場合"},
		{"01101", "064  ", "0640941", "ﾎｯｶｲﾄﾞｳ", "ｻｯﾎﾟﾛｼﾁｭｳｵｳｸ", "ｱｻﾋｶﾞｵｶ", "北海道", "札幌市中央区", "旭ケ丘"},
	}
	var utf8Src strings.Builder
	for _, row := range want {
		for i, f := range row {
			if i > 0 {
				utf8Src.WriteByte(',')
			}
			utf8Src.WriteByte('"')
			utf8Src.WriteString(f)
			utf8Src.WriteByte('"')
		}
		utf8Src.WriteByte('\n')
	}
	raw := encodeShiftJIS(t, utf8Src.String())
	if utf8.Valid(raw) {
		t.Fatal("fixture must not be valid UTF-8, or it no longer exercises detection")
	}
	path := writeTemp(t, string(raw))

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	if got := f.RowCount(); got != len(want) {
		t.Fatalf("RowCount = %d, want %d", got, len(want))
	}
	for i, wantRow := range want {
		row, err := f.Row(i)
		if err != nil {
			t.Fatalf("Row(%d): %v", i, err)
		}
		if len(row) != len(wantRow) {
			t.Fatalf("Row(%d) has %d fields, want %d: %v", i, len(row), len(wantRow), row)
		}
		for j, wantField := range wantRow {
			if row[j] != wantField {
				t.Errorf("Row(%d)[%d] = %q, want %q", i, j, row[j], wantField)
			}
		}
	}
}

func TestFile_EncodingAutoDetectsShiftJIS(t *testing.T) {
	want := "name,city\nさくら,東京\n"
	raw := encodeShiftJIS(t, want)
	path := writeTemp(t, string(raw))

	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	row, err := f.Row(1)
	if err != nil {
		t.Fatalf("Row(1): %v", err)
	}
	if len(row) != 2 || row[0] != "さくら" || row[1] != "東京" {
		t.Errorf("Row(1) = %v, want [さくら 東京] (decoded from Shift_JIS)", row)
	}
}
