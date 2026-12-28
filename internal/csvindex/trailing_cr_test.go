package csvindex

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// TestFile_RowEndingInCR is rows whose content ends in a CR: the last row
// of a file without a final LF, and rows ending in CR CR LF. Row drops one
// CR, as encoding/csv does, and FieldAt and FieldsFunc, which search,
// filter, sort and the profile read, give the values Row gives.
func TestFile_RowEndingInCR(t *testing.T) {
	for _, tc := range []struct {
		name      string
		row       string
		want      []string
		malformed []int
	}{
		{"plain", "x,q\r", []string{"x", "q"}, nil},
		{"quoted", "x,\"q\"\r", []string{"x", "q"}, nil},
		{"quoted, with an escaped quote", "x,\"q\"\"r\"\r", []string{"x", `q"r`}, nil},
		{"CR inside the quotes", "x,\"q\r\"\r", []string{"x", "q\r"}, nil},
		{"empty last field", "x,\r", []string{"x", ""}, nil},
		{"one field", "q\r", []string{"q"}, nil},
		{"only the last CR", "x,q\r\r", []string{"x", "q\r"}, nil},
		{"CR before the delimiter", "x\r,q\r", []string{"x\r", "q"}, nil},
		{"nothing but the CR", "\r", []string{}, nil},
		{"two CRs", "\r\r", []string{"\r"}, nil},
		{"malformed, then plain", "x\"y,q\r", []string{`x"y`, "q"}, []int{0}},
		{"malformed, then quoted", "x\"y,\"q\"\r", []string{`x"y`, "q"}, []int{0}},
		{"malformed last field", "x,\"q\"y\r", []string{"x", `"q"y`}, []int{1}},
	} {
		for _, end := range []struct{ name, terminator string }{{"at the end of the file", ""}, {"before CRLF", "\r\nafter,1\r\n"}} {
			for _, encoding := range []Encoding{EncodingUTF8, EncodingShiftJIS} {
				t.Run(fmt.Sprintf("%s %s, encoding %d", tc.name, end.name, encoding), func(t *testing.T) {
					f, err := Open(writeTemp(t, "a,b\r\n"+tc.row+end.terminator), Options{Delimiter: ',', Encoding: encoding})
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = f.Close() }()
					waitIndexed(t, f)

					got, err := f.Row(1)
					var cols []int
					if malformed := (*MalformedError)(nil); errors.As(err, &malformed) {
						cols = malformed.Cols
					} else if err != nil {
						t.Fatalf("Row: %v", err)
					}
					if !slices.Equal(got, tc.want) || !slices.Equal(cols, tc.malformed) {
						t.Errorf("Row = %q, malformed columns %v; want %q, %v", got, cols, tc.want, tc.malformed)
					}
					var each []string
					f.FieldsFunc(1, func(_ int, value []byte) bool {
						each = append(each, string(value))
						return true
					})
					if !slices.Equal(each, tc.want) {
						t.Errorf("FieldsFunc = %q, want %q", each, tc.want)
					}
					for col := range len(tc.want) + 1 {
						v, ok := f.FieldAt(1, col)
						if ok != (col < len(tc.want)) || ok && v != tc.want[col] {
							t.Errorf("FieldAt(%d) = %q, %v; Row = %q", col, v, ok, tc.want)
						}
					}
				})
			}
		}
	}
}
