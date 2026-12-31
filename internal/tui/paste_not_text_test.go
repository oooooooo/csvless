package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// notText is what a clipboard can hold that isn't UTF-8 text.
var notText = map[string]string{
	"a PNG":              "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR",
	"Shift_JIS":          "\x82\xa0",
	"text cut in a rune": "あ\xe3\x81",
}

// TestPaste_NotTextIsRefused: "p" put whatever bytes the clipboard held
// into a UTF-8 file and saved it. Nothing is pasted now, as in Helix.
func TestPaste_NotTextIsRefused(t *testing.T) {
	for name, held := range notText {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("t.csv", []byte("a,b\n1,2\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
			setClipboard(t, held, nil)
			if cmd := pressClipboardKey(t, m, "p"); cmd != nil {
				runCmd(t, m, cmd)
				t.Error("the paste started a save")
			}
			if m.dirty || readFile(t, "t.csv") != "a,b\n1,2\n" {
				t.Errorf("unsaved: %v, the file %q; want neither changed", m.dirty, readFile(t, "t.csv"))
			}
			for _, width := range []int{60, 80} {
				m.width, m.height = width, 10
				screen := screenLines(m)
				if got, want := screen[len(screen)-1], "paste failed: the clipboard isn't UTF-8 text"; !strings.Contains(got, want) {
					t.Errorf("at %d columns: footer %q, want it to say %q", width, got, want)
				}
			}
		})
	}
}

// TestPaste_TextIsPasted: what is text still is, whatever it holds.
func TestPaste_TextIsPasted(t *testing.T) {
	for _, held := range []string{"日本", "", "😀", "\ufffd", "x\x00y"} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("t.csv", []byte("a,b\n1,2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
		setClipboard(t, held, nil)
		runCmd(t, m, pressClipboardKey(t, m, "p"))
		if got, want := readFile(t, "t.csv"), "a,b\n"+held+",2\n"; got != want {
			t.Errorf("%q: saved %q, want %q (%s)", held, got, want, m.statusMsg)
		}
	}
}

// TestPrompt_PasteOfNotTextIsRefused: Ctrl+V in a prompt, too.
func TestPrompt_PasteOfNotTextIsRefused(t *testing.T) {
	for _, prompt := range []string{"/", "&", "w"} {
		for name, held := range notText {
			setClipboard(t, held, nil)
			m := promptModel(t, prompt)
			m.width = 80
			m.Update(key("a"))
			m.Update(ctrlV)
			if screen := stripANSI(m.View().Content); m.input.Value() != "a" || !strings.Contains(screen, "paste failed: the clipboard isn't UTF-8 text") {
				t.Errorf("%s, %s: the prompt holds %q on\n%s", prompt, name, m.input.Value(), screen)
			}
		}
	}
}
