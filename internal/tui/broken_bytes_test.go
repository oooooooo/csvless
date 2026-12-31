package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

const (
	utf8Rows = "東京都,確認済み\nりんご,カタカナ\n"
	sjisHint = "needs -encoding=sjis/utf8"
)

// sjisText is utf8Rows in Shift_JIS.
const sjisText = "\x93\x8c\x8b\x9e\x93\x73,\x8a\x6d\x94\x46\x8d\xcf\x82\xdd\n\x82\xe8\x82\xf1\x82\xb2,\x83\x4a\x83\x5e\x83\x4a\x83\x69\n"

// openBytes is content opened as a file named t.csv, every row a data row.
func openBytes(t *testing.T, content string, enc csvindex.Encoding) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("t.csv", []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := openWithOptions(t, "t.csv", csvindex.Options{Encoding: enc}, true)
	m.width, m.height = 80, 10
	return m
}

// TestOpen_UTF8WithBrokenBytesIsUTF8: one byte that isn't UTF-8 near the
// top of a UTF-8 file had all of it read as Shift_JIS, and a value typed
// into it was saved as that, beside the UTF-8. It is UTF-8, shown as that,
// and a value that isn't ASCII is refused until the user says which.
func TestOpen_UTF8WithBrokenBytesIsUTF8(t *testing.T) {
	many := strings.Repeat(utf8Rows, 30)
	for name, content := range map[string]string{
		"a Latin-1 é":             utf8Rows + many + "caf\xe9 x,1\n",
		"a rune cut short":        utf8Rows + many + "確\xe8\xaa,1\n",
		"several":                 utf8Rows + strings.Repeat(many+"caf\xe9,na\xefve\n", 5),
		"a BOM":                   "\xef\xbb\xbf" + utf8Rows + many + "caf\xe9 x,1\n",
		"a BOM, most broken":      "\xef\xbb\xbf" + utf8Rows + strings.Repeat("caf\xe9 x,1\n", 9),
		"a sample ending mid-row": utf8Rows + "caf\xe9 x,1\n" + strings.Repeat(utf8Rows, 3000),
	} {
		t.Run(name, func(t *testing.T) {
			m := openBytes(t, content, csvindex.EncodingAuto)
			if screen := strings.Join(screenLines(m), "\n"); !strings.Contains(screen, "東京都") || !strings.Contains(screen, "カタカナ") {
				t.Errorf("the screen is\n%s", screen)
			}
			editAndAutosave(t, m, 0, 1, "確認済み", "大阪")
			if got := readFile(t, "t.csv"); got != content || !m.dirty {
				t.Errorf("the file changed (unsaved: %v)", m.dirty)
			}
			if footer := footerNow(m); !strings.Contains(footer, sjisHint) {
				t.Errorf("footer %q, want it to say %q", footer, sjisHint)
			}
			// What is ASCII reads the same in both.
			editAndAutosave(t, m, 0, 1, "大阪", "ok")
			if got, want := readFile(t, "t.csv"), strings.Replace(content, "確認済み", "ok", 1); got != want || m.dirty {
				t.Errorf("status %q, unsaved: %v", m.statusMsg, m.dirty)
			}
			// Named, it saves.
			m = openBytes(t, content, csvindex.EncodingUTF8)
			editAndAutosave(t, m, 0, 1, "確認済み", "大阪")
			if got, want := readFile(t, "t.csv"), strings.Replace(content, "確認済み", "大阪", 1); got != want {
				t.Errorf("-encoding=utf8: status %q", m.statusMsg)
			}
		})
	}
}

func footerNow(m *Model) string {
	screen := screenLines(m)
	return screen[len(screen)-1]
}

// TestOpen_ShiftJISStaysShiftJIS: what is Shift_JIS throughout is read and
// saved as that, user-defined characters (F0 40 to F9 FC) and all.
func TestOpen_ShiftJISStaysShiftJIS(t *testing.T) {
	for name, content := range map[string]string{
		"text":               sjisText,
		"much":               sjisText + strings.Repeat(sjisText, 3000),
		"half-width kana":    sjisText + strings.Repeat("\xc3\xbd\xc4,\xb1\xb2\xb3\n", 50),
		"user-defined":       sjisText + "\xf0\x40\xf9\xfc,x\n",
		"past the sample":    sjisText + strings.Repeat("\x8c\xa9,def\n", 12000) + "\xf0\x40,x\n",
		"few that are UTF-8": "\x93\x8c,\xc3\xbd\n" + "\xc3\xbd,x\n",
	} {
		t.Run(name, func(t *testing.T) {
			m := openBytes(t, content, csvindex.EncodingAuto)
			editAndAutosave(t, m, 0, 1, "\x00", "大阪")
			first, rest, _ := strings.Cut(content, "\n")
			cell, _, _ := strings.Cut(first, ",")
			if got, want := readFile(t, "t.csv"), cell+",\x91\xe5\x8d\xe3\n"+rest; got != want {
				t.Errorf("status %q, saved % .40x, want % .40x", m.statusMsg, got, want)
			}
		})
	}
}

// TestSave_NotShiftJISEitherRefusesANonASCIIEdit: a file that is neither
// was taken as Shift_JIS, and a value typed saved in it.
func TestSave_NotShiftJISEitherRefusesANonASCIIEdit(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		row     string
	}{
		"Latin-1":                {"x,y\ncaf\xe9,na\xefve\n", "row 2"},
		"UTF-8, as many broken":  {"東,y\ncaf\xe9 x,1\n", "row 2"},
		"Shift_JIS, one broken":  {sjisText + "a,b\n\x82,x\n", "row 4"},
		"broken past the sample": {sjisText + strings.Repeat("\x8c\xa9,def\n", 12000) + "\xff,x\n", "row 12003"},
		"more than are recorded": {sjisText + strings.Repeat("\xff,x\n", 5000), "row 3"},
	} {
		t.Run(name, func(t *testing.T) {
			m := openBytes(t, tc.content, csvindex.EncodingAuto)
			editAndAutosave(t, m, 0, 1, "\x00", "大阪")
			if got := readFile(t, "t.csv"); got != tc.content || !m.dirty {
				t.Errorf("the file changed (unsaved: %v)", m.dirty)
			}
			if footer := footerNow(m); !strings.Contains(footer, sjisHint) {
				t.Errorf("footer %q, want it to say %q", footer, sjisHint)
			}
			if want := "cell B1: " + tc.row + " has bytes that aren't Shift_JIS"; !strings.Contains(m.statusMsg, want) {
				t.Errorf("status %q, want it to say %q", m.statusMsg, want)
			}
			editAndAutosave(t, m, 0, 1, "大阪", "ok")
			first, rest, _ := strings.Cut(tc.content, "\n")
			cell, _, _ := strings.Cut(first, ",")
			if got, want := readFile(t, "t.csv"), cell+",ok\n"+rest; got != want {
				t.Errorf("an ASCII edit: status %q, saved % .40x", m.statusMsg, got)
			}
			m = openBytes(t, tc.content, csvindex.EncodingShiftJIS)
			editAndAutosave(t, m, 0, 1, "\x00", "大阪")
			if got, want := readFile(t, "t.csv"), cell+",\x91\xe5\x8d\xe3\n"+rest; got != want {
				t.Errorf("-encoding=sjis: status %q, saved % .40x", m.statusMsg, got)
			}
		})
	}
}
