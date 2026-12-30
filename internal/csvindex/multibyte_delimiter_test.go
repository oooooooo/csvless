package csvindex

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// multibyteRows are rows written with "|" standing for the delimiter:
// plain fields, quoted fields holding the delimiter, an escaped quote, a
// quoted field with a newline, empty fields, a field with text after its
// closing quote (encoding/csv refuses the row; the grid shows its
// fields), "ぁ" (E3 81 81), which ends in the same byte as "、"
// (E3 80 81), right before a quote, and right after a closing quote,
// where it starts with the same byte as "、" but isn't one.
var multibyteRows = []string{
	`h1|h2|h3`,
	`x|MATCH|1`,
	`"a|b"|c|"d""e"`,
	`"multi
line"|plain|`,
	`|mid|`,
	`only`,
	`ぁ"x|"q|r"|"x"y`,
	`"q"z|w|v`,
	`"q"ぁ|w`,
}

// TestFile_FieldsSplitWhereTheGridDoes is issue #2: with a delimiter of
// more than one byte, FieldAt (sort and profile) and FieldsFunc (search
// and filter) split a row where Row does, and RowStart (the grid) with it
// (see TestRowStart_IsRowCut), for every column.
func TestFile_FieldsSplitWhereTheGridDoes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		delimiter rune
		encoding  Encoding
	}{
		{"comma", ',', EncodingUTF8},
		{"tab", '\t', EncodingUTF8},
		{"two bytes", 'é', EncodingUTF8},
		{"three bytes", '、', EncodingUTF8},
		{"three bytes, CJK", '界', EncodingUTF8},
		{"four bytes", '🦆', EncodingUTF8},
		{"Shift_JIS", '、', EncodingShiftJIS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := strings.ReplaceAll(strings.Join(multibyteRows, "\n")+"\n", "|", string(tc.delimiter))
			raw := []byte(content)
			if tc.encoding == EncodingShiftJIS {
				raw = encodeShiftJIS(t, content)
			}
			path := filepath.Join(t.TempDir(), "t.csv")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := Open(path, Options{Delimiter: tc.delimiter, Encoding: tc.encoding})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			waitIndexed(t, f)
			if n := f.RowCount(); n != len(multibyteRows) {
				t.Fatalf("%d rows, want %d", n, len(multibyteRows))
			}

			for i := range f.RowCount() {
				want, err := f.Row(i)
				if err != nil && !errors.Is(err, ErrMalformed) {
					t.Fatalf("Row(%d): %v", i, err)
				}
				if i == 1 && !reflect.DeepEqual(want, []string{"x", "MATCH", "1"}) {
					t.Fatalf("Row(1) = %q, the grid no longer splits the row", want)
				}

				got := []string{}
				ok := f.FieldsFunc(i, func(_ int, value []byte) bool {
					got = append(got, string(value))
					return true
				})
				if !ok || !reflect.DeepEqual(got, want) {
					t.Errorf("FieldsFunc(%d) = %q, %v; Row = %q", i, got, ok, want)
				}

				for col := range len(want) + 1 {
					v, ok := f.FieldAt(i, col)
					if ok != (col < len(want)) || ok && v != want[col] {
						t.Errorf("FieldAt(%d, %d) = %q, %v; Row = %q", i, col, v, ok, want)
					}
				}
			}
		})
	}
}

// TestField_MultibyteDelimiter is the package-level Field, FieldBytes and
// FieldsFunc on content in UTF-8, against Fields.
func TestField_MultibyteDelimiter(t *testing.T) {
	for _, delimiter := range []rune{'、', '🦆'} {
		var data []byte
		var spans []Row
		for _, r := range multibyteRows {
			r = strings.ReplaceAll(r, "|", string(delimiter))
			spans = append(spans, newRow(int64(len(data)), int64(len(r))))
			data = append(append(data, r...), '\n')
		}
		for ri, span := range spans {
			want, err := Fields(data, span, delimiter)
			if err != nil && !errors.Is(err, ErrMalformed) {
				t.Fatalf("%q row %d: Fields: %v", delimiter, ri, err)
			}
			got := []string{}
			FieldsFunc(data, span, delimiter, func(_ int, value []byte) bool {
				got = append(got, string(value))
				return true
			})
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%q row %d: FieldsFunc = %q, want %q", delimiter, ri, got, want)
			}
			for col := range len(want) + 1 {
				v, ok := Field(data, span, col, delimiter)
				b, bok := FieldBytes(data, span, col, delimiter)
				wantOK := col < len(want)
				if ok != wantOK || bok != wantOK || ok && (v != want[col] || string(b) != want[col]) {
					t.Errorf("%q row %d col %d: Field = %q, %v; FieldBytes = %q, %v; want %q",
						delimiter, ri, col, v, ok, b, bok, want)
				}
			}
		}
	}
}
