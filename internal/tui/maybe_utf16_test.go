package tui

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
)

// maybeUTF16 are texts that, in UTF-16 without a BOM, aren't told from a
// file that holds NULs.
var maybeUTF16 = map[string]string{
	"a NUL in a cell":     "a,b\n1,\x00\n2,3\n",
	"long rows":           strings.Repeat(strings.Repeat("ひらがなの文", 20)+",東\n", 5),
	"上, whose byte is 0A": strings.Repeat("上野駅の公園口を出て上へ上へと歩いた上の人", 8) + ",上\n上,b\n",
	"no line break":       "上,上野の上,東京",
}

func iconvOrder(order binary.AppendByteOrder) string {
	if order == binary.AppendByteOrder(binary.BigEndian) {
		return "UTF-16BE"
	}
	return "UTF-16LE"
}

// TestSave_MaybeUTF16IsRefused: an edit of a file in UTF-16 taken as UTF-8
// or Shift_JIS put all after it a byte out of step. Any edit is refused, and
// the footer gives the command that converts the file.
func TestSave_MaybeUTF16IsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("another command there: see csvindex.ConvertCommand")
	}
	for name, text := range maybeUTF16 {
		for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
			for _, value := range []string{"xyz", "大阪", ""} {
				t.Run(name+"/"+iconvOrder(order)+"/"+value, func(t *testing.T) {
					raw := inUTF16(order, text)
					m := openBytes(t, raw, csvindex.EncodingAuto)
					editAndAutosave(t, m, 0, 0, "\x01", value)
					if got := readFile(t, "t.csv"); got != raw || !m.dirty {
						t.Errorf("the file changed (unsaved: %v)", m.dirty)
					}
					command := "iconv -f " + iconvOrder(order) + " -t UTF-8 t.csv > utf8.csv"
					if footer := footerNow(m); !strings.Contains(footer, "not saved") || !strings.Contains(footer, command) {
						t.Fatalf("footer %q, want it to say %q", footer, command)
					}
					if _, err := exec.LookPath("iconv"); err != nil {
						return
					}
					if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
						t.Fatalf("%s: %v: %s", command, err, out)
					}
					if got := readFile(t, "utf8.csv"); got != text {
						t.Errorf("converted to %q, want %q", got, text)
					}
				})
			}
		}
	}
}

// TestSave_MaybeUTF16AtEveryWidth: the command is whole or not there: one
// cut short would do something else.
func TestSave_MaybeUTF16AtEveryWidth(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("another command there")
	}
	for _, dir := range []string{"", strings.Repeat("長い名前", 10)} {
		m := openBytes(t, inUTF16(binary.LittleEndian, maybeUTF16["a NUL in a cell"]), csvindex.EncodingAuto)
		if dir != "" {
			path := filepath.Join(dir, "t.csv")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename("t.csv", path); err != nil {
				t.Fatal(err)
			}
			m = openWithOptions(t, path, csvindex.Options{}, true)
			m.height = 10
		}
		editAndAutosave(t, m, 0, 0, "\x01", "x")
		for width := 1; width <= 200; width++ {
			m.width = width
			footer := strings.TrimRight(footerNow(m), " ")
			if w := layout.Width(footer); w > width {
				t.Errorf("at %d columns the footer takes %d: %q", width, w, footer)
			}
			if strings.Contains(footer, "iconv") && !strings.Contains(footer, "> utf8.csv") {
				t.Errorf("at %d columns: %q", width, footer)
			}
			if width >= 53 && !strings.Contains(footer, "iconv -f UTF-16LE -t UTF-8 ") {
				t.Errorf("at %d columns: %q has no command", width, footer)
			}
			if width >= 36 && !strings.Contains(footer, "not saved") {
				t.Errorf("at %d columns: %q", width, footer)
			}
		}
		if footer := footerNow(m); !strings.Contains(footer, "-encoding=utf8") || !strings.Contains(footer, filepath.Join(dir, "t.csv")) {
			t.Errorf("at 200 columns: %q", footer)
		}
		// The next key clears it; w says it again, over a profile too.
		m.width = 80
		m.Update(key("j"))
		if footer := footerNow(m); strings.Contains(footer, "iconv") {
			t.Errorf("after a key: %q", footer)
		}
		pressSave(t, m, "w")
		if footer := footerNow(m); !strings.Contains(footer, "iconv") {
			t.Errorf("after w: %q", footer)
		}
	}
}

// TestSave_MaybeUTF16QuotesTheName: the command is one to paste into a shell.
func TestSave_MaybeUTF16QuotesTheName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("another command there")
	}
	for name, want := range map[string]string{
		"a b.csv":  "UTF-8 'a b.csv' > utf8.csv",
		"it's.csv": `UTF-8 'it'\''s.csv' > utf8.csv`,
		"$(x).csv": "UTF-8 '$(x).csv' > utf8.csv",
		"-x.csv":   "UTF-8 ./-x.csv > utf8.csv",
		"表.csv":    "UTF-8 表.csv > utf8.csv",
		"utf8.csv": "UTF-8 utf8.csv > utf8-2.csv",
	} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile(name, []byte(inUTF16(binary.LittleEndian, "a,\x00\nb,c\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		m := openWithOptions(t, name, csvindex.Options{}, true)
		m.width, m.height = 80, 10
		editAndAutosave(t, m, 0, 0, "\x01", "x")
		if footer := footerNow(m); !strings.Contains(footer, want) {
			t.Errorf("%s: footer %q, want it to say %q", name, footer, want)
		}
	}
}

// TestSave_NamedEncodingIsNotAsked: with -encoding the user has said it.
func TestSave_NamedEncodingIsNotAsked(t *testing.T) {
	content := "a,\x00\nb,\x00\nc,\x00\n" // may be UTF-16BE
	m := openBytes(t, content, csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 0, "a", "x")
	if got := readFile(t, "t.csv"); got != content {
		t.Errorf("saved %q", got)
	}
	m = openBytes(t, content, csvindex.EncodingUTF8)
	editAndAutosave(t, m, 0, 0, "a", "x")
	if got, want := readFile(t, "t.csv"), "x"+content[1:]; got != want {
		t.Errorf("-encoding=utf8: saved %q, want %q (%s)", got, want, m.statusMsg)
	}
}

// TestSave_OddBytesAreNotUTF16: a file of an odd number of bytes was taken
// for UTF-16 if it was short enough, and saved as that.
func TestSave_OddBytesAreNotUTF16(t *testing.T) {
	m := openBytes(t, "\x00\n\n", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 0, "\x01", "x")
	if got := readFile(t, "t.csv"); got != "\x00\n\n" && got != "x\n\n" {
		t.Errorf("saved %q", got)
	}
}
