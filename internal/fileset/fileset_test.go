package fileset

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// waitReady polls Sheet(i) the way the TUI's tick loop does.
func waitReady(t *testing.T, s *Set, i int) (*csvindex.File, error) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		file, ready, err := s.Sheet(i)
		if ready {
			return file, err
		}
		if time.Now().After(deadline) {
			t.Fatalf("file %d never became ready", i)
		}
		time.Sleep(time.Millisecond)
	}
}

func noHeaderNever(*csvindex.File) bool { return false }

func TestOpen_FirstFileReadyRestOpenOnDemand(t *testing.T) {
	dir := t.TempDir()
	a := writeFile(t, dir, "a.csv", "h\n1\n")
	b := writeFile(t, dir, "b.csv", "h\n1\n2\n")

	s, err := Open([]string{a, b}, csvindex.Options{}, noHeaderNever)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if _, ready, err := s.Sheet(0); !ready || err != nil {
		t.Fatalf("Sheet(0) ready=%v err=%v, want ready with no error", ready, err)
	}
	file, err := waitReady(t, s, 1)
	if err != nil {
		t.Fatalf("Sheet(1): %v", err)
	}
	if got := file.RowCount(); got != 3 {
		t.Errorf("Sheet(1).RowCount() = %d, want 3", got)
	}
	if got, want := s.Names(), []string{a, b}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("Names() = %v, want %v", got, want)
	}
	if s.Path(1) != b {
		t.Errorf("Path(1) = %q, want %q", s.Path(1), b)
	}
}

// TestOpen_HeaderResolvedPerFile covers files that disagree on whether
// row 0 is a header: each file gets its own answer, unlike an xlsx
// workbook, whose sheets share one.
func TestOpen_HeaderResolvedPerFile(t *testing.T) {
	dir := t.TempDir()
	a := writeFile(t, dir, "a.csv", "name\nx\n")
	b := writeFile(t, dir, "b.csv", "1\n2\n")

	noHeader := func(f *csvindex.File) bool {
		row, _ := f.Row(0)
		return row[0] == "1"
	}
	s, err := Open([]string{a, b}, csvindex.Options{}, noHeader)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if _, err := waitReady(t, s, 1); err != nil {
		t.Fatalf("Sheet(1): %v", err)
	}
	if s.NoHeader(0) {
		t.Error("NoHeader(0) = true, want false (a.csv starts with a header)")
	}
	if !s.NoHeader(1) {
		t.Error("NoHeader(1) = false, want true (b.csv starts with data)")
	}
}

func TestOpen_FirstFileErrorFailsOpen(t *testing.T) {
	if _, err := Open([]string{filepath.Join(t.TempDir(), "missing.csv")}, csvindex.Options{}, noHeaderNever); err == nil {
		t.Fatal("Open succeeded on a missing first file")
	}
}

// TestSheet_LaterFileErrorIsReported covers a later file that fails to
// open (deleted after start, unreadable): it becomes ready with its error,
// so a switch onto it ends with a message instead of waiting forever.
func TestSheet_LaterFileErrorIsReported(t *testing.T) {
	dir := t.TempDir()
	a := writeFile(t, dir, "a.csv", "h\n1\n")
	b := writeFile(t, dir, "b.csv", "h\n1\n")

	s, err := Open([]string{a, b}, csvindex.Options{}, noHeaderNever)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}

	if _, err := waitReady(t, s, 1); err == nil {
		t.Error("Sheet(1) reported no error for a file that no longer exists")
	}
}

// TestClose_WaitsForOpenInFlight covers Close racing an on-demand open:
// Close has to wait for it and close what it opened, and a Sheet call
// after Close must not start another open nobody would ever close. Run
// with -race to catch the goroutine outliving Close.
func TestClose_WaitsForOpenInFlight(t *testing.T) {
	dir := t.TempDir()
	a := writeFile(t, dir, "a.csv", "h\n1\n")
	b := writeFile(t, dir, "b.csv", "h\n1\n")
	c := writeFile(t, dir, "c.csv", "h\n1\n")

	s, err := Open([]string{a, b, c}, csvindex.Options{}, noHeaderNever)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_, _, _ = s.Sheet(1) // start opening file 1, then close while it may still be in flight
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if file, ready, err := s.Sheet(2); file != nil || !ready || err == nil {
		t.Errorf("Sheet(2) after Close = (%v, %v, %v), want (nil, true, error)", file, ready, err)
	}
}
