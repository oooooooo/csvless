package edits_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

// TestWriteCSV_RealFileRoundTripsByteForByte proves a *csvindex.File satisfies
// edits.RawSource and that an unedited save reproduces the source exactly —
// CRLF endings, a redundantly-quoted field, and no trailing newline all
// survive, none of which a re-serialize-everything save would preserve.
func TestWriteCSV_RealFileRoundTripsByteForByte(t *testing.T) {
	content := "name,age\r\n" + `"alice",30` + "\r\n" + "bob,25"

	dir := t.TempDir()
	path := filepath.Join(dir, "in.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()

	deadline := time.Now().Add(2 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for indexing")
		}
		time.Sleep(time.Millisecond)
	}

	var buf strings.Builder
	// headerRows=1, and two data rows (file rows 1 and 2).
	if err := edits.WriteCSV(&buf, f, 1, 2, edits.New()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if buf.String() != content {
		t.Errorf("round-trip changed the file:\n got %q\nwant %q", buf.String(), content)
	}
}
