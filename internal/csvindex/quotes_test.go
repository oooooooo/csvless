package csvindex

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFile_RowThatIsNotCSV is Row of rows encoding/csv refuses: their
// fields come back split where a quote opens only at the start of a
// field, a quoted field decoded, a malformed one as its bytes, along with
// ErrMalformed, which names the malformed fields. A quoted field's CRLF
// comes back as LF, as encoding/csv decodes it. A valid row comes back as
// encoding/csv decodes it, and a delimiter encoding/csv can't split on is
// still that error.
func TestFile_RowThatIsNotCSV(t *testing.T) {
	path := writeTemp(t, "h\nbad\"q,\"a\"\"b\r\nc\",\"x\"\"z\"y,,\n\"3\",\"4\"\n\"x\"tail\",1\n\"\"\"\n")
	f, err := Open(path, Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	for _, tc := range []struct {
		row       int
		want      []string
		malformed []int
	}{
		{1, []string{`bad"q`, "a\"b\nc", `"x""z"y`, "", ""}, []int{0, 2}},
		{2, []string{"3", "4"}, nil},
		// Quotes at both ends, but text after the first closing one.
		{3, []string{`"x"tail"`, "1"}, []int{0}},
		// An escaped quote, then no closing one: the field runs on to the
		// end of the file.
		{4, []string{"\"\"\"\n"}, []int{0}},
	} {
		got, err := f.Row(tc.row)
		var malformed *MalformedError
		errors.As(err, &malformed)
		var cols []int
		if malformed != nil {
			cols = malformed.Cols
		}
		if !slices.Equal(got, tc.want) || !slices.Equal(cols, tc.malformed) || errors.Is(err, ErrMalformed) != (tc.malformed != nil) || (err != nil) != (tc.malformed != nil) {
			t.Errorf("Row(%d) = %q, %v (columns %v); want %q, malformed columns %v", tc.row, got, err, cols, tc.want, tc.malformed)
		}
	}

	q, err := Open(writeTemp(t, "a\"b\n1\"2\n"), Options{Delimiter: '"'})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = q.Close() }()
	if _, err := q.Row(0); err == nil || errors.Is(err, ErrMalformed) {
		t.Errorf("Row(0) split on a quote: %v, want encoding/csv's refusal", err)
	}
}

// TestFile_QuoteAfterACharacterEndingLikeTheDelimiter is "-d 、" on a
// row where "ぁ" (E3 81 81), which ends in the same byte as "、" (E3 80
// 81), comes before a quote: the quote is inside the field, not at the
// start of one.
func TestFile_QuoteAfterACharacterEndingLikeTheDelimiter(t *testing.T) {
	f, err := Open(writeTemp(t, "a、b、c\nぁ\"x、\"q、r\"、\"x\"y\nz、\"1\n2\"、3\n"), Options{Delimiter: '、'})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if n := f.RowCount(); n != 3 {
		t.Fatalf("%d rows, want 3", n)
	}
	if got, err := f.Row(1); !slices.Equal(got, []string{`ぁ"x`, "q、r", `"x"y`}) || !errors.Is(err, ErrMalformed) {
		t.Errorf("Row(1) = %q, %v", got, err)
	}
	if got, err := f.Row(2); !slices.Equal(got, []string{"z", "1\n2", "3"}) || err != nil {
		t.Errorf("Row(2) = %q, %v", got, err)
	}
}

// TestOpen_RowsReadBeforeOpenReturns is the rows Open reads before it
// returns, while the rest of the file is still being indexed: a quote
// inside a field stays in it, and a quote after the delimiter Open
// detected opens a quoted section.
func TestOpen_RowsReadBeforeOpenReturns(t *testing.T) {
	content := "a;b\n5\" x;tv\n7;\"q\nr\"\n" + strings.Repeat("9;z\n", 200000)
	f, err := Open(writeTemp(t, content), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if got, err := f.Row(1); !slices.Equal(got, []string{`5" x`, "tv"}) || !errors.Is(err, ErrMalformed) {
		t.Errorf("Row(1) = %q, %v", got, err)
	}
	if got, err := f.Row(2); !slices.Equal(got, []string{"7", "q\nr"}) || err != nil {
		t.Errorf("Row(2) = %q, %v", got, err)
	}
	waitIndexed(t, f)
	if n := f.RowCount(); n != 200003 {
		t.Errorf("%d rows, want 200003", n)
	}
}

// TestScan_LongRowWithAQuoteInsideAField is Scan and the package's
// functions on a row longer than the packed length whose first field
// has a quote inside it, then a quoted line break: they find its end
// by reading it again, as Scan did.
func TestScan_LongRowWithAQuoteInsideAField(t *testing.T) {
	long := "x\"" + strings.Repeat("x", 1<<24)
	data := []byte(long + ",\"q\nr\",2\nafter,s,0\n")
	rows := Scan(data)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2", len(rows))
	}
	if got, err := Fields(data, rows[0], ','); len(got) != 3 || got[0] != long || got[1] != "q\nr" || got[2] != "2" || !errors.Is(err, ErrMalformed) {
		t.Errorf("Fields of the long row: %d cells, %v", len(got), err)
	}
	if got, err := Fields(data, rows[1], ','); !slices.Equal(got, []string{"after", "s", "0"}) || err != nil {
		t.Errorf("the next row is %q, %v", got, err)
	}
}

// TestOpenGrowing_QuoteAtTheEndOfAPiece is piped input in pieces cut
// between the two quotes of an escaped quote and inside the two-byte
// delimiter "、": where the index resumes, the escaped quote stays one
// quote inside the quoted field, and the last row, with no line break,
// is read when the input ends.
func TestOpenGrowing_QuoteAtTheEndOfAPiece(t *testing.T) {
	path, w, writerDone := growingFile(t)
	go func() {
		for _, piece := range []string{"a、b\n7、\"q\"", "\"r\ns\"\n5\"x\xe3\x80", "\x81tv"} {
			_, _ = w.WriteString(piece)
			time.Sleep(3 * growPollInterval)
		}
		close(writerDone)
	}()
	g, err := OpenGrowing(path, writerDone, Options{Delimiter: '、'})
	if err != nil {
		t.Fatalf("OpenGrowing: %v", err)
	}
	defer func() { _ = g.Close() }()
	waitIndexed(t, g)
	if got := g.RowCount(); got != 3 {
		t.Fatalf("RowCount = %d, want 3", got)
	}
	if got, err := g.Row(1); !slices.Equal(got, []string{"7", "q\"r\ns"}) || err != nil {
		t.Errorf("Row(1) = %q, %v", got, err)
	}
	if got, err := g.Row(2); !slices.Equal(got, []string{`5"x`, "tv"}) || !errors.Is(err, ErrMalformed) {
		t.Errorf("Row(2) = %q, %v", got, err)
	}
}
