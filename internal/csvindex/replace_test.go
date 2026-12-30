package csvindex

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFile_CanBeReplacedWhileOpen is what a save, and another program's,
// does to the file on screen: a new file is renamed over it, and the rows
// read go on being the old ones. Windows refused it while the File kept
// its handle, so no edit was ever saved there (#76).
func TestFile_CanBeReplacedWhileOpen(t *testing.T) {
	for name, content := range map[string]string{"rows": "a,b\n1,2\n", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.csv")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := Open(path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			waitIndexed(t, f)
			for _, next := range []string{"first save\n", "second save\n"} {
				if err := os.WriteFile(path+".new", []byte(next), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path+".new", path); err != nil {
					t.Fatalf("replacing the open file: %v", err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != next {
					t.Errorf("the file holds %q (%v), want %q", got, err, next)
				}
			}
			if content == "" {
				return
			}
			if row, err := f.Row(1); err != nil || len(row) != 2 || row[0] != "1" || row[1] != "2" {
				t.Errorf("row 1 reads %q (%v) after the file was replaced, want the old one", row, err)
			}
		})
	}
}
