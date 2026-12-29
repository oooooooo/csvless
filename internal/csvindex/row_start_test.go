package csvindex

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// TestRowStart_IsRowCut covers RowStart against Row, which reads valid
// rows with encoding/csv: each field is Row's, cut to its first limit
// bytes, and a row that isn't valid CSV has the same malformed cells. Cell
// is each of Row's fields, whole. The
// rows are random, made of what a cut can fall inside of: a doubled
// quote, a CRLF, a character, a delimiter of several bytes.
func TestRowStart_IsRowCut(t *testing.T) {
	rnd := rand.New(rand.NewPCG(65, 65))
	for _, delimiter := range []string{",", "、"} {
		pieces := []string{delimiter, delimiter, `"`, `"`, `""`, "\r\n", "\r", "\n", "a", "bc", "あ", "👨‍👩‍👧", "\xff", " ", "、", ","}
		malformed, cut := 0, 0
		for range 400 {
			var b strings.Builder
			for range 100 {
				for range rnd.IntN(12) {
					b.WriteString(pieces[rnd.IntN(len(pieces))])
				}
				b.WriteString("\n")
			}
			content := strings.TrimSuffix(b.String(), "\n") // the last row has no line ending
			f, err := OpenBytes([]byte(content), Options{Delimiter: []rune(delimiter)[0]})
			if err != nil {
				t.Fatal(err)
			}
			waitIndexed(t, f)
			for i := range f.RowCount() {
				raw, _, _ := f.RawRow(i)
				whole, _ := f.Row(i)
				for c, want := range append(whole, "") { // and one past the last
					if v, err := f.Cell(i, c); err != nil || v != want {
						t.Fatalf("cell %d of row %d of %q is %q, %v; want %q", c, i, raw, v, err, want)
					}
				}
				for _, limit := range []int{1, 2, 3, 5, 1000} {
					want, wantErr := f.Row(i)
					for c, v := range want {
						if len(v) > limit {
							want[c] = v[:limit]
							cut++
						}
					}
					got, gotErr := f.RowStart(i, limit)
					if !slices.Equal(got, want) || (got == nil) != (want == nil) {
						t.Fatalf("row %d of %q to %d bytes is %q, want %q", i, raw, limit, got, want)
					}
					var wantBad, gotBad *MalformedError
					if errors.As(wantErr, &wantBad) != errors.As(gotErr, &gotBad) || (wantErr == nil) != (gotErr == nil) {
						t.Fatalf("row %d of %q: error %v, want %v", i, raw, gotErr, wantErr)
					}
					if wantBad != nil {
						malformed++
						if !slices.Equal(gotBad.Cols, wantBad.Cols) {
							t.Fatalf("row %d of %q: malformed cells %v, want %v", i, raw, gotBad.Cols, wantBad.Cols)
						}
					}
				}
			}
			_ = f.Close()
		}
		if malformed == 0 || cut == 0 {
			t.Errorf("%d malformed rows and %d cut cells: the test covers none of one", malformed, cut)
		}
	}
}
