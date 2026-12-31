package csvindex

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/testenv"
)

// withSJISExceptionLimit runs the test with limit as the most exceptions
// Open records before it keeps a copy of the file's bytes instead.
func withSJISExceptionLimit(t *testing.T, limit func(rawLen int) int) {
	t.Helper()
	old := sjisExceptionLimit
	sjisExceptionLimit = limit
	t.Cleanup(func() { sjisExceptionLimit = old })
}

// TestFile_ShiftJISWindowsFilesRecordNothing is a file as Windows and
// Excel write Shift_JIS: IBM extension characters at FA-FC (ⅰ, 髙, 﨑),
// NEC specials (㈱ ≒), 0x80 and half-width kana. Each reads back as
// Windows writes it, so Open records no exceptions and keeps no copy.
func TestFile_ShiftJISWindowsFilesRecordNothing(t *testing.T) {
	line := "\xfa\x40,\xfb\xfc,\xfa\xb1,\x87\x8a,\x81\xe0,\x80,\xb1,\x82\xa0\n"
	f, err := Open(writeTemp(t, strings.Repeat(line, 1000)), Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if f.encoding != EncodingShiftJIS {
		t.Fatalf("encoding = %v, want Shift_JIS", f.encoding)
	}
	if len(f.sjisExceptions) != 0 || f.sjisRaw != nil {
		t.Errorf("%d exceptions, copy of %d bytes; want neither", len(f.sjisExceptions), len(f.sjisRaw))
	}
	raw, _, ok := f.RawRow(999)
	if !ok || string(raw)+"\n" != line {
		t.Errorf("RawRow(999) = % x, %v", raw, ok)
	}
}

// TestFile_ShiftJISEveryCodeReadsBack is a file with every one- and
// two-byte Shift_JIS code on a line of its own, decodable or not, read
// back with exceptions recorded and with a copy of the file's bytes: each
// row is its line, byte for byte.
func TestFile_ShiftJISEveryCodeReadsBack(t *testing.T) {
	var lines []string
	for c := 0x80; c < 0x100; c++ {
		if !isSJISLead(byte(c)) {
			lines = append(lines, string([]byte{byte(c)}))
		}
	}
	for lead := 0x81; lead < 0xfd; lead++ {
		if !isSJISLead(byte(lead)) {
			continue
		}
		for trail := 0x40; trail < 0x100; trail++ {
			if trail != 0x7f {
				lines = append(lines, string([]byte{byte(lead), byte(trail)}))
			}
		}
	}
	content := strings.Join(lines, "\n") + "\n"
	for name, limit := range map[string]func(int) int{
		"exceptions":       func(int) int { return 1 << 30 },
		"copy of the file": func(int) int { return 0 },
	} {
		t.Run(name, func(t *testing.T) {
			withSJISExceptionLimit(t, limit)
			f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			if copied := f.sjisRaw != nil; copied != (name == "copy of the file") || copied == (len(f.sjisExceptions) > 0) {
				t.Fatalf("%d exceptions, copy of %d bytes", len(f.sjisExceptions), len(f.sjisRaw))
			}
			if f.RowCount() != len(lines) {
				t.Fatalf("%d rows, want %d", f.RowCount(), len(lines))
			}
			for i, line := range lines {
				if raw, _, ok := f.RawRow(i); !ok || string(raw) != line {
					t.Errorf("RawRow(%d) = % x, %v; want % x", i, raw, ok, line)
				}
			}
		})
	}
}

// TestFile_ShiftJISRawRowsAreTheFileEitherWay is TestFile_ShiftJISRawRowsAreTheFile
// with a copy of every file kept rather than exceptions, so the random
// files go through both ways RawRow can give back the bytes.
func TestFile_ShiftJISRawRowsAreTheFileEitherWay(t *testing.T) {
	withSJISExceptionLimit(t, func(int) int { return 0 })
	TestFile_ShiftJISRawRowsAreTheFile(t)
}

// TestOpen_ShiftJISMemoryStaysNearTheFileSize opens Shift_JIS files dense
// with characters that don't decode to what Windows writes back: all
// "ⅰ" as Windows writes it (FA 40), all bytes that are no character
// (as a UTF-8 file with a broken byte past the detection sample reads),
// and all NEC-selected codes (EE EF). What Open allocates beyond twice
// the decoded text stays within 6 times the file's size, and what it
// keeps beyond the decoded text within twice the file's size, where a
// record per character allocated 80 times the file and kept 17 times. A
// file as Windows writes it keeps an eighth of its size at most.
func TestOpen_ShiftJISMemoryStaysNearTheFileSize(t *testing.T) {
	// The tables Open builds once per process are not what this measures.
	warm, err := Open(writeTemp(t, "\xfa\x40,\xee\xef\n"), Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = warm.RawRow(0)
	_ = warm.Close()
	for name, tc := range map[string]struct {
		unit       string
		keptPerRaw float64
	}{
		"IBM extension as Windows writes it": {"\xfa\x40", 0.125},
		"bytes that are no character":        {"\xfd\xfe", 2}, // not FF FE, which is UTF-16's BOM
		"NEC-selected IBM extension":         {"\xee\xef", 2},
	} {
		t.Run(name, func(t *testing.T) {
			unit := tc.unit
			line := strings.Repeat(unit, 32<<10) + "\n"
			content := strings.Repeat(line, 64) // 4 MiB
			path := writeTemp(t, content)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			f, err := Open(path, Options{Encoding: EncodingShiftJIS})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			runtime.ReadMemStats(&after)
			extra := int(after.TotalAlloc-before.TotalAlloc) - 2*len(f.content)
			if limit := 6 * len(content); extra > limit {
				t.Errorf("Open allocated %d bytes beyond twice the decoded text, want at most %d", extra, limit)
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			kept := int(after.HeapAlloc) - int(before.HeapAlloc) - len(f.content)
			if limit := int(tc.keptPerRaw * float64(len(content))); kept > limit {
				t.Errorf("Open keeps %d bytes beyond the decoded text, want at most %d", kept, limit)
			}
			raw, _, ok := f.RawRow(63)
			if !ok || string(raw)+"\n" != line {
				t.Errorf("RawRow(63) is not the line (%v)", ok)
			}
		})
	}
}

// TestFile_ShiftJISCopyOfTheFileSurvivesTheFileShrinking is
// TestFile_ShiftJISRawRowSurvivesTheFileShrinking for a file Open keeps
// a copy of: every row is still as it was opened after the file is cut.
func TestFile_ShiftJISCopyOfTheFileSurvivesTheFileShrinking(t *testing.T) {
	line := "\xfd\xfe,\x85\x40,\xee\xef,\x82\xa0"
	path := writeTemp(t, strings.Repeat(line+"\n", 4096))
	f, err := Open(path, Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if f.sjisRaw == nil {
		t.Fatal("Open kept no copy of a file this dense with exceptions")
	}
	if err := os.Truncate(path, 0); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	for i := range f.RowCount() {
		if raw, _, ok := f.RawRow(i); !ok || !bytes.Equal(raw, []byte(line)) {
			t.Fatalf("RawRow(%d) = % x, %v", i, raw, ok)
		}
	}
}

// TestFile_ShiftJISExceptionLimit is a file with exactly as many
// exceptions as the limit, and with one more: the first keeps the
// records and no copy, the second a copy and no records, and both give
// every row back as it was.
func TestFile_ShiftJISExceptionLimit(t *testing.T) {
	content := strings.Repeat("\xee\xef,a\n", 10)
	for limit, copied := range map[int]bool{10: false, 9: true} {
		withSJISExceptionLimit(t, func(int) int { return limit })
		f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		waitIndexed(t, f)
		if want := map[bool]int{false: 10, true: 0}[copied]; (f.sjisRaw != nil) != copied || len(f.sjisExceptions) != want {
			t.Errorf("limit %d: %d exceptions, copy of %d bytes", limit, len(f.sjisExceptions), len(f.sjisRaw))
		}
		for i := range f.RowCount() {
			if raw, _, ok := f.RawRow(i); !ok || string(raw) != "\xee\xef,a" {
				t.Errorf("limit %d: RawRow(%d) = % x, %v", limit, i, raw, ok)
			}
		}
		_ = f.Close()
	}
}

// TestFile_ShiftJISCopyOfTheFileFindsEveryRow is a large file Open keeps
// a copy of, each row different, with two-byte characters, bytes that
// are no character, CRLF and a quoted line break among them: RawRow
// gives each row its own bytes, asked for from the last row to the
// first, and finding them all takes time in proportion to the file, not
// to its size times its rows.
func TestFile_ShiftJISCopyOfTheFileFindsEveryRow(t *testing.T) {
	var lines []string
	var b strings.Builder
	for i := range 40000 {
		line := fmt.Sprintf("%d,\xff\xee\xef\x85\x40,\x82\xa0%s", i, strings.Repeat("\xfa\x40", i%97))
		switch i % 5 {
		case 1:
			line += ",\"q\r\n\xee\xef\""
		case 2:
			line += ",\x82" // a lone lead byte before the line ends
		}
		lines = append(lines, line)
		b.WriteString(line)
		if i%3 == 0 {
			b.WriteString("\r\n")
		} else {
			b.WriteString("\n")
		}
	}
	f, err := Open(writeTemp(t, b.String()), Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if f.sjisRaw == nil {
		t.Fatal("Open kept no copy of a file this dense with exceptions")
	}
	if f.RowCount() != len(lines) {
		t.Fatalf("%d rows, want %d", f.RowCount(), len(lines))
	}
	start := time.Now()
	for i := len(lines) - 1; i >= 0; i-- {
		if raw, _, ok := f.RawRow(i); !ok || string(raw) != lines[i] {
			t.Fatalf("RawRow(%d) = % x, %v; want % x", i, raw, ok, lines[i])
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("RawRow over %d rows took %v", len(lines), d)
	}
}

// TestFile_ShiftJISSmallFileRecordsExceptions is a small file with as
// many exceptions as the 4096 Open always allows, and one more: the
// first keeps the records, the second a copy, by the default limit.
func TestFile_ShiftJISSmallFileRecordsExceptions(t *testing.T) {
	for n, copied := range map[int]bool{4096: false, 4097: true} {
		f, err := Open(writeTemp(t, strings.Repeat("\xee\xef\n", n)), Options{Encoding: EncodingShiftJIS})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		waitIndexed(t, f)
		if (f.sjisRaw != nil) != copied || len(f.sjisExceptions) != map[bool]int{false: n, true: 0}[copied] {
			t.Errorf("%d exceptions in %d bytes: %d recorded, copy of %d bytes", n, 3*n, len(f.sjisExceptions), len(f.sjisRaw))
		}
		if raw, _, ok := f.RawRow(n - 1); !ok || string(raw) != "\xee\xef" {
			t.Errorf("RawRow(%d) = % x, %v", n-1, raw, ok)
		}
		_ = f.Close()
	}
}

// shortRows is a Shift_JIS file of n short rows dense with exceptions,
// so Open keeps a copy and one checkpoint covers hundreds of rows, each
// row unique and some with CRLF, a quoted line break or a lone lead byte.
// Every 997th row is 4,095 bytes long, so rows start just before, on and
// after checkpoints; the file starts with a BOM and ends in a lone lead
// byte with no line break. It returns the file and its rows with their
// terminators.
func shortRows(n int) (content string, rows, terms []string) {
	var b strings.Builder
	b.WriteString("\xef\xbb\xbf")
	for i := range n {
		row := fmt.Sprintf("%d\xee\xef", i)
		switch i % 7 {
		case 2:
			// A quote opens a quoted section only where a field starts.
			row += ",\"\xee\r\n\xef\""
		case 3:
			row += "\x82"
		case 4:
			row += "\xff\xfa\x40"
		}
		if i%997 == 0 {
			row += strings.Repeat("a", 4095-len(row))
		}
		term := "\n"
		switch {
		case i == n-1:
			row, term = row+"\x82", ""
		case i%5 == 0:
			term = "\r\n"
		}
		rows, terms = append(rows, row), append(terms, term)
		b.WriteString(row + term)
	}
	return b.String(), rows, terms
}

// TestFile_ShiftJISRawRowsInAnyOrder is RawRows, the reader with a cursor
// of its own a save reads rows through, from a copy of the file and from
// one with exceptions recorded. It is asked for the last row first, then
// rows past either end, then every row forward, then back past where it
// was and forward again. Each row is its own bytes and terminator, and
// the rows read forward put together are the file. A row it returned and
// the caller changed is read again as it was.
func TestFile_ShiftJISRawRowsInAnyOrder(t *testing.T) {
	content, rows, terms := shortRows(20000)
	for name, limit := range map[string]func(int) int{
		"exceptions":       func(int) int { return 1 << 30 },
		"copy of the file": func(int) int { return 0 },
	} {
		t.Run(name, func(t *testing.T) {
			withSJISExceptionLimit(t, limit)
			f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			if (f.sjisRaw != nil) != (name == "copy of the file") || f.RowCount() != len(rows) {
				t.Fatalf("copy of %d bytes, %d rows", len(f.sjisRaw), f.RowCount())
			}
			rawRow := f.RawRows()
			check := func(i int) []byte {
				t.Helper()
				raw, term, ok := rawRow(i)
				if !ok || string(raw) != rows[i] || string(term) != terms[i] {
					t.Fatalf("row %d = % x, % x, %v; want % x, % x", i, raw, term, ok, rows[i], terms[i])
				}
				return raw
			}
			check(len(rows) - 1)
			for _, i := range []int{-1, len(rows)} {
				if _, _, ok := rawRow(i); ok {
					t.Errorf("row %d: ok", i)
				}
			}
			all := []byte("\xef\xbb\xbf")
			for i := range rows {
				raw := check(i)
				all = append(append(all, raw...), terms[i]...)
			}
			if string(all) != content {
				t.Error("the rows put together are not the file")
			}
			for _, i := range []int{19999, 5, 6, 997, 996, 998, 1994, 3, 10000, 10001, 0, 1, 19998} {
				check(i)
			}
			raw := check(7)
			raw[0] = 'X'
			check(7)
		})
	}
}

// TestFile_ShiftJISRawRowsAtTheSameTime is two RawRows of one file read
// at once, one forward and one backward: each gets every row as it is.
func TestFile_ShiftJISRawRowsAtTheSameTime(t *testing.T) {
	content, rows, _ := shortRows(20000)
	f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if f.sjisRaw == nil {
		t.Fatal("Open kept no copy")
	}
	errs := make(chan error, 2)
	for _, backward := range []bool{false, true} {
		go func() {
			rawRow := f.RawRows()
			for k := range rows {
				i := k
				if backward {
					i = len(rows) - 1 - k
				}
				if raw, _, ok := rawRow(i); !ok || string(raw) != rows[i] {
					errs <- fmt.Errorf("backward %v: row %d = % x, %v", backward, i, raw, ok)
					return
				}
			}
			errs <- nil
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// TestFile_ShiftJISRawRowsRefuses is RawRows where RawRow gives nothing:
// after the file is closed, and when Open's walk read the file
// differently from the decoder (sjisExact false), which no file is known
// to cause.
func TestFile_ShiftJISRawRowsRefuses(t *testing.T) {
	content, _, _ := shortRows(100)
	f, err := Open(writeTemp(t, content), Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	waitIndexed(t, f)
	rawRow := f.RawRows()
	f.mu.Lock()
	f.sjisExact = false
	f.mu.Unlock()
	if _, _, ok := rawRow(1); ok {
		t.Error("row 1 given although the walk didn't match the decoding")
	}
	f.mu.Lock()
	f.sjisExact = true
	f.mu.Unlock()
	if _, _, ok := rawRow(1); !ok {
		t.Fatal("row 1 not given")
	}
	_ = f.Close()
	if _, _, ok := rawRow(2); ok {
		t.Error("row 2 given after Close")
	}
}

// TestFile_ShiftJISRawRowsReadInOrderInTime is RawRows over two million
// short rows in order, as a save reads them, from a copy of the file:
// each row is found from where the last one ended, so it takes about as
// long as reading the same file with its exceptions recorded, where
// finding each row from its checkpoint took 40 times as long.
func TestFile_ShiftJISRawRowsReadInOrderInTime(t *testing.T) {
	path := writeTemp(t, strings.Repeat("\xee\xef\n", 2_000_000))
	read := func(limit func(int) int, copied bool) time.Duration {
		withSJISExceptionLimit(t, limit)
		f, err := Open(path, Options{Encoding: EncodingShiftJIS})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = f.Close() }()
		waitIndexed(t, f)
		if (f.sjisRaw != nil) != copied || f.RowCount() != 2_000_000 {
			t.Fatalf("copy of %d bytes, %d rows", len(f.sjisRaw), f.RowCount())
		}
		// The fastest of three reads, so a pause elsewhere doesn't count.
		var fastest time.Duration
		for range 3 {
			start := time.Now()
			rawRow := f.RawRows()
			for i := range f.RowCount() {
				if raw, _, ok := rawRow(i); !ok || string(raw) != "\xee\xef" {
					t.Fatalf("row %d = % x, %v", i, raw, ok)
				}
			}
			if d := time.Since(start); fastest == 0 || d < fastest {
				fastest = d
			}
		}
		return fastest
	}
	recorded := read(func(int) int { return 1 << 30 }, false)
	copied := read(func(int) int { return 0 }, true)
	if copied > 5*recorded {
		t.Errorf("reading the rows in order took %v from a copy, %v with exceptions recorded", copied, recorded)
	}
}
