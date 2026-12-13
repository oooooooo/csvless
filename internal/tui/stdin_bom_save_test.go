package tui

import (
	"path/filepath"
	"testing"
)

// TestSave_StdinKeepsTheBOM is `cat file.csv | csvless`, an edit, and `w`
// to a new path: the file written starts with the BOM the input started
// with, as a file opened by its path is saved and as Vim and Neovim write
// back the BOM of what they read from stdin. Input without one is saved
// without one, and bytes that only start like a BOM stay in the first
// cell. The save asked for by `q` then `w` writes the same.
func TestSave_StdinKeepsTheBOM(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"with a BOM", "\xef\xbb\xbfa,b\r\n1,2\r\n", "\xef\xbb\xbfa,b\r\n9,2\r\n"},
		{"without one", "a,b\n1,2\n", "a,b\n9,2\n"},
		{"bytes like the start of one", "\xef\xbba,b\n1,2\n", "\xef\xbba,b\n9,2\n"},
	} {
		for _, keys := range []string{"w", "qw"} {
			t.Run(tc.name+", "+keys, func(t *testing.T) {
				m, finish := newGrowingTestModel(t, tc.in)
				m.savePath = "" // piped input has no path of its own to save to
				finish()
				if cmd := edit(m, 0, 0, "1", "9"); cmd != nil {
					runCmd(t, m, cmd)
				}
				for _, k := range keys {
					m.handleKey(key(string(k)))
				}
				if m.mode != modeSavePrompt {
					t.Fatalf("mode = %v after %s, want the save prompt (%s)", m.mode, keys, m.statusMsg)
				}
				out := filepath.Join(t.TempDir(), "out.csv")
				m.input.SetValue(out)
				_, save := m.handleKey(keyEnter())
				runCmd(t, m, save)
				if got := readFile(t, out); got != tc.want {
					t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, tc.want)
				}
			})
		}
	}
}
