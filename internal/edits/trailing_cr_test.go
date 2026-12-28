package edits_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

// TestWriteCSV_RowEndingInCR is a save of an edited row whose content ends
// in a CR the grid doesn't show. The cells not edited must read back as
// they were: a CR kept before a new cell would become part of the cell
// before it.
func TestWriteCSV_RowEndingInCR(t *testing.T) {
	for _, tc := range []struct {
		name     string
		encoding csvindex.Encoding
		row      string
		col      int
		want     string
	}{
		{"valid, new column", csvindex.EncodingUTF8, "x,q\r", 2, "x,q,NEW"},
		{"nothing but the CR", csvindex.EncodingUTF8, "\r", 0, "NEW"},
		{"malformed, new column", csvindex.EncodingUTF8, "x\"y,q\r", 2, "x\"y,q,NEW"},
		{"malformed, new column after a quoted cell", csvindex.EncodingUTF8, "x\"y,\"q\"\r", 2, "x\"y,\"q\",NEW"},
		{"malformed, first column", csvindex.EncodingUTF8, "x,\"q\"y\r", 0, "NEW,\"q\"y\r"},
		{"Shift_JIS, new column", csvindex.EncodingShiftJIS, "x,q\r", 2, "x,q,NEW"},
		{"Shift_JIS, new column after a quoted cell", csvindex.EncodingShiftJIS, "x,\"q\"\r", 2, "x,\"q\",NEW"},
		{"Shift_JIS, first column", csvindex.EncodingShiftJIS, "x,q\r", 0, "NEW,q\r"},
		{"Shift_JIS, nothing but the CR", csvindex.EncodingShiftJIS, "\r", 0, "NEW"},
		{"Shift_JIS, nothing but the CR, second column", csvindex.EncodingShiftJIS, "\r", 1, ",NEW"},
	} {
		for _, rest := range []string{"", "\r\nafter,1\r\r\n"} {
			t.Run(fmt.Sprintf("%s, then %q", tc.name, rest), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "in.csv")
				if err := os.WriteFile(path, []byte("a,b\r\n"+tc.row+rest), 0o600); err != nil {
					t.Fatal(err)
				}
				f, err := csvindex.Open(path, csvindex.Options{Delimiter: ',', Encoding: tc.encoding})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = f.Close() }()
				for deadline := time.Now().Add(2 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("timed out waiting for indexing")
					}
				}
				overlay := edits.New()
				overlay.Set(0, tc.col, "NEW")
				var buf strings.Builder
				if err := edits.WriteCSV(&buf, f, 1, f.RowCount()-1, overlay); err != nil {
					t.Fatal(err)
				}
				if want := "a,b\r\n" + tc.want + rest; buf.String() != want {
					t.Errorf("saved %q, want %q", buf.String(), want)
				}
			})
		}
	}
}
