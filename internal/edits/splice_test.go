package edits_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

func openIndexed(t *testing.T, content string, opts csvindex.Options) *csvindex.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.csv")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := csvindex.Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for deadline := time.Now().Add(10 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for indexing")
		}
	}
	return f
}

// TestWriteCSV_EditKeepsTheOtherCellsOfItsRow is an edit in a row of valid
// CSV: every other cell of the row keeps its bytes, as in a row of
// Shift_JIS or with quotes out of place. They were decoded and written
// anew, which dropped quotes and made a CRLF inside a cell an LF.
func TestWriteCSV_EditKeepsTheOtherCellsOfItsRow(t *testing.T) {
	for _, tc := range []struct {
		name, row string
		delimiter rune
		col       int
		value     string
		want      string
	}{
		{"quotes not needed", `"3","4"`, ',', 0, "9", `9,"4"`},
		{"a line break in a cell", "1,\"a\r\nb\",\"c\"", ',', 0, "9", "9,\"a\r\nb\",\"c\""},
		{"beside quotes out of place", `"1", "2" ,"3"`, ',', 2, "9", `"1", "2" ,9`}, // the middle one isn't valid CSV
		{"doubled quotes", `1,"say ""hi""",z`, ',', 2, "9", `1,"say ""hi""",9`},
		{"the edited cell needs quotes", `"1",b`, ',', 1, "x,\"y\"\n", "\"1\",\"x,\"\"y\"\"\n\""},
		{"an empty value", `"1","2"`, ',', 1, "", `"1",`},
		{"the only cell, made empty", `"1"`, ',', 0, "", `""`},
		{"a new cell", `"1"`, ',', 2, "9", `"1",,9`},
		{"empty cells", `,,`, ',', 1, "9", `,9,`},
		{"an empty row", ``, ',', 1, "9", `,9`},
		{"a delimiter of three bytes", `"1"、"2"`, '、', 0, "a、b", `"a、b"、"2"`},
		{"a new cell after such a delimiter", `"1"`, '、', 1, "9", `"1"、9`},
		{"bytes that aren't UTF-8", "\"\xe3\x80\"、b、\xe3", '、', 1, "9", "\"\xe3\x80\"、9、\xe3"},
	} {
		for _, end := range []string{"\n", "\r\n"} {
			t.Run(tc.name, func(t *testing.T) {
				before, after := "h"+end, end+`"z"`
				f := openIndexed(t, before+tc.row+after, csvindex.Options{Delimiter: tc.delimiter, Encoding: csvindex.EncodingUTF8})
				overlay := edits.New()
				overlay.Set(0, tc.col, tc.value)
				var buf strings.Builder
				if err := edits.WriteCSV(&buf, f, 1, f.RowCount()-1, overlay); err != nil {
					t.Fatal(err)
				}
				if want := before + tc.want + after; buf.String() != want {
					t.Errorf("saved %q, want %q", buf.String(), want)
				}
			})
		}
	}
}

// TestWriteCSV_EditBesideAHugeCell is an edit of a small cell in the row
// of a huge one: the save copies the row once, as it does a row without
// edits, or twice where it checks that the row reads back as it was. It
// took several times the huge cell's size in memory (#71).
func TestWriteCSV_EditBesideAHugeCell(t *testing.T) {
	const size = 32 << 20
	huge := strings.Repeat("x", size)
	for name, tc := range map[string]struct {
		row    string
		opts   csvindex.Options
		copies float64
	}{
		"valid":                {"1," + huge + `,"q"`, csvindex.Options{Encoding: csvindex.EncodingUTF8}, 1},
		"valid, quoted":        {`1,"` + huge + `","q"`, csvindex.Options{Encoding: csvindex.EncodingUTF8}, 1},
		"quotes out of place":  {"1," + huge + `,q"`, csvindex.Options{Encoding: csvindex.EncodingUTF8}, 2},
		"Shift_JIS, halfwidth": {"1," + huge + ",\xb1", csvindex.Options{Encoding: csvindex.EncodingShiftJIS}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			tc.opts.Delimiter = ','
			f := openIndexed(t, "id,text,z\n"+tc.row+"\n", tc.opts)
			overlay := edits.New()
			overlay.Set(0, 0, "22")
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			if err := edits.WriteCSV(io.Discard, f, 1, 1, overlay); err != nil {
				t.Fatal(err)
			}
			runtime.ReadMemStats(&after)
			if got := float64(after.TotalAlloc-before.TotalAlloc) / size; got > tc.copies+0.1 {
				t.Errorf("the save allocated %.1f times the huge cell, want %v", got, tc.copies)
			}
		})
	}
}

// TestWriteCSV_RowWrittenOver is an edited row whose bytes another program
// changed in place after the file was opened. A row that is now two is
// refused: the new cell would go into the second one. One that now opens
// a quote is checked as it is now, not as it was.
func TestWriteCSV_RowWrittenOver(t *testing.T) {
	for _, tc := range []struct {
		name, before, now string
		col               int
		want              error
	}{
		{"now two rows, the last cell edited", "abc,def", "abc\ndef", 1, edits.ErrRowChanged},
		{"now two rows, the first cell edited", "abc,def", "abc\ndef", 0, edits.ErrRowChanged},
		{"now two rows after a quoted cell", `"b","def"`, "\"b\"\n\"def\"", 0, edits.ErrRowChanged},
		{"now a quote never closed", "1,abc", `1,"bc`, 2, edits.ErrQuoteNeverClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "in.csv")
			if err := os.WriteFile(path, []byte("h,i\n"+tc.before+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := csvindex.Open(path, csvindex.Options{Delimiter: ',', Encoding: csvindex.EncodingUTF8})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			for !f.Indexed() {
				time.Sleep(time.Millisecond)
			}
			w, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.WriteAt([]byte(tc.now), 4); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			overlay := edits.New()
			overlay.Set(0, tc.col, "NEW")
			var buf strings.Builder
			if err := edits.WriteCSV(&buf, f, 1, 1, overlay); !errors.Is(err, tc.want) {
				t.Errorf("error %v, saved %q; want %v", err, buf.String(), tc.want)
			}
		})
	}
}

// TestWriteCSV_NewCellInAFileNotAllUTF8 is a new cell in a row of no
// separator, in a file with bytes that aren't UTF-8 past the part its
// encoding was detected from: the delimiter written is the file's own.
func TestWriteCSV_NewCellInAFileNotAllUTF8(t *testing.T) {
	rest := strings.Repeat("p、q\n", 20000) + "\xff、2\n"
	for row, want := range map[string]string{"": "、Z", "x": "x、Z"} {
		f := openIndexed(t, "a、b\n"+row+"\n"+rest, csvindex.Options{Delimiter: '、'})
		overlay := edits.New()
		overlay.Set(0, 1, "Z")
		var buf strings.Builder
		if err := edits.WriteCSV(&buf, f, 1, f.RowCount()-1, overlay); err != nil {
			t.Errorf("row %q: %v", row, err)
		} else if want := "a、b\n" + want + "\n" + rest; buf.String() != want {
			t.Errorf("row %q saved as %.40q", row, buf.String())
		}
	}
}
