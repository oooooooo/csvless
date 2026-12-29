package csvindex

import (
	"os"
	"path/filepath"
	"testing"
)

// TestEmptyFile_HasADelimiter: a file with nothing to detect the delimiter
// from had 0 for it, which the footer showed as "\\x00". It has the comma
// DetectDelimiter falls back to, or the one asked for.
func TestEmptyFile_HasADelimiter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.csv")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)
	for name, open := range map[string]func(Options) (*File, error){
		"Open":        func(o Options) (*File, error) { return Open(path, o) },
		"OpenGrowing": func(o Options) (*File, error) { return OpenGrowing(path, done, o) },
	} {
		for asked, want := range map[rune]rune{0: ',', ';': ';'} {
			f, err := open(Options{Delimiter: asked})
			if err != nil {
				t.Fatal(err)
			}
			if got := f.Delimiter(); got != want {
				t.Errorf("%s, asked for %q: the delimiter is %q, want %q", name, asked, got, want)
			}
			_ = f.Close()
		}
	}
}
