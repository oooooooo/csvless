package csvindex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRead_WhileTheFileIsWrittenOver is a cell read while another program
// writes over the file in place, as rsync --inplace does: the bytes change
// under the read, which gives one value or another but must not panic. A
// panic there ended csvless with its unsaved edits.
func TestRead_WhileTheFileIsWrittenOver(t *testing.T) {
	const pairs = 1 << 18
	for name, pair := range map[string]string{"doubled quotes": `""`, "CRLFs": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.csv")
			one := "id,text\n1,\"" + strings.Repeat(pair, pairs) + "\"\n"
			other := "id,text\n1,\"" + strings.Repeat("xx", pairs) + "\"\n"
			if err := os.WriteFile(path, []byte(one), 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := Open(path, Options{Delimiter: ','})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			waitIndexed(t, f)

			w, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			stop, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					content := one
					if i%2 == 0 {
						content = other
					}
					if _, err := w.WriteAt([]byte(content), 0); err != nil {
						return // the values read are checked by nobody
					}
				}
			}()
			defer func() { close(stop); <-stopped; _ = w.Close() }()

			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
				f.FieldAt(1, 1)
				if _, err := f.RowStart(1, pairs); err != nil {
					continue // a quote is out of place for a moment
				}
			}
		})
	}
}

// TestRowStart_OfARecordMoved is the bytes of a record after another
// program moved the file's rows: they run into the next record. The
// fields end at the line break, one inside quotes aside, and Cell gives
// the same ones.
func TestRowStart_OfARecordMoved(t *testing.T) {
	for _, tc := range []struct {
		span string
		want []string
		bad  []int
	}{
		{"a,410\n10", []string{"a", "410"}, nil},
		{"a,410\r\n10,b", []string{"a", "410"}, nil},
		{"a,\n10,b", []string{"a", ""}, nil},
		{"\"a\nb\",\"c\"\n10,b", []string{"a\nb", "c"}, nil},
		{"\"a\nb\",\"c\"\r\n10,b", []string{"a\nb", "c"}, nil},
		{"a,\"b\"c\n10,b", []string{"a", "\"b\"c"}, []int{1}},
	} {
		got, err := fieldStartsOf([]byte(tc.span), ',', 100)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q is drawn as %q, want %q", tc.span, got, tc.want)
		}
		if malformed := (*MalformedError)(nil); errors.As(err, &malformed) != (tc.bad != nil) || malformed != nil && !slices.Equal(malformed.Cols, tc.bad) {
			t.Errorf("%q: %v, want malformed cells %v", tc.span, err, tc.bad)
		}
		for c, want := range append(tc.want, "") {
			if v := cellOf([]byte(tc.span), c, ','); v != want {
				t.Errorf("cell %d of %q is %q, want %q", c, tc.span, v, want)
			}
		}
	}
}
