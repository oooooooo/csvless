package csvindex

import (
	"strings"
	"testing"
)

// TestRawContains_FindsWhateverAFieldHolds checks that the raw pre-filter
// never misses: it goes through every content of up to six of the bytes
// decoding treats differently, valid CSV or not, and looks for every part
// of every field in the row the field came from.
func TestRawContains_FindsWhateverAFieldHolds(t *testing.T) {
	const alphabet = "a\",\r\n"
	comma := delimiterBytes(',')
	checked := 0
	var content []byte
	var visit func(left int)
	visit = func(left int) {
		for _, row := range Scan(content) {
			span := rowSpan(content, row, comma)
			fieldsFuncOf(span, comma, func(col int, value []byte) bool {
				for from := range value {
					for to := from + 1; to <= len(value); to++ {
						checked++
						if part := value[from:to]; !rawContains(span, part) {
							t.Fatalf("row %q, field %d %q: %q isn't found", span, col, value, part)
						}
					}
				}
				return true
			})
		}
		if left == 0 {
			return
		}
		for _, c := range []byte(alphabet) {
			content = append(content, c)
			visit(left - 1)
			content = content[:len(content)-1]
		}
	}
	visit(6)
	if checked < 10000 {
		t.Errorf("only %d parts checked", checked)
	}
}

// TestFile_RawContains_QuoteOrLineBreak is RawContains of a query with a
// byte that decoding changes. It still turns down a row that can't hold
// the query, which is what it is for.
func TestFile_RawContains_QuoteOrLineBreak(t *testing.T) {
	f, err := OpenBytes([]byte("h,i\nx,\"a\"\"b\r\nc\"\n"), Options{Delimiter: ','})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	for query, want := range map[string]bool{
		"":             true,
		`a"b`:          true,
		`"b`:           true,
		"b\nc":         true,
		"a\"b\nc":      true,
		`a"z`:          false,
		`z"b`:          false,
		"b\nz":         false,
		"c\nb":         false,
		"\n\nz":        false,
		"no such text": false,
	} {
		if got := f.RawContains(1, []byte(query)); got != want {
			t.Errorf("RawContains(%q) = %v, want %v", query, got, want)
		}
	}
	if f.RawContains(0, []byte(`"`)) {
		t.Error("RawContains finds a quote in a row without one")
	}
}

func BenchmarkRawContains_ShortRow(b *testing.B) {
	f, err := OpenBytes([]byte("h,i\nalice,"+strings.Repeat("x", 40)+"\n"), Options{Delimiter: ','})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	query := []byte("needle")
	b.ReportAllocs()
	for b.Loop() {
		if f.RawContains(1, query) {
			b.Fatal("unexpected match")
		}
	}
}
