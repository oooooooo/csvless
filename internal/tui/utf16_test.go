package tui

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/oooooooo/csvless/internal/csvindex"
)

var utf16Orders = map[string]binary.AppendByteOrder{"LE": binary.LittleEndian, "BE": binary.BigEndian}

// inUTF16 is s in UTF-16, without a BOM.
func inUTF16(order binary.AppendByteOrder, s string) string {
	var out []byte
	for _, u := range utf16.Encode([]rune(s)) {
		out = order.AppendUint16(out, u)
	}
	return string(out)
}

// TestSave_UTF16StaysUTF16: Excel's "Unicode Text" is UTF-16 with a BOM,
// which was taken for Shift_JIS: the grid showed garbage, and one edit
// rewrote the file without its BOM and a byte out of step.
func TestSave_UTF16StaysUTF16(t *testing.T) {
	for name, order := range utf16Orders {
		for _, nl := range []string{"\r\n", "\n"} {
			t.Run(name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				text := "\ufeff名前\t値" + nl + "りんご\t100" + nl + "😀\t\"a\tb\"" + nl
				if err := os.WriteFile("t.txt", []byte(inUTF16(order, text)), 0o600); err != nil {
					t.Fatal(err)
				}
				m := openWith(t, "t.txt", csvindex.EncodingAuto)
				m.width = 60
				if got, want := gridRows(m, 3), "名前 値\nりんご 100\n😀 a b"; got != want {
					t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
				}
				goTo(m, 0, 1)
				cmd := typeCell(t, m, "漢字😀")
				if cmd == nil {
					t.Fatal("no autosave")
				}
				m.Update(cmd())
				want := inUTF16(order, strings.Replace(text, "100", "漢字😀", 1))
				if got := readFile(t, "t.txt"); got != want {
					t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
				}
			})
		}
	}
}

// saveUTF16 opens text in UTF-16 as t.csv, edits data row row, column col
// to value and returns the file saved.
func saveUTF16(t *testing.T, order binary.AppendByteOrder, raw string, row, col int, value string) (*Model, string) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("t.csv", []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	editAndAutosave(t, m, row, col, "\x00", value)
	return m, readFile(t, "t.csv")
}

// TestSave_UTF16NewColumnAfterACR: a CR at the end of the last row isn't
// part of its last cell, and goes when a cell comes after it, both of its
// bytes.
func TestSave_UTF16NewColumnAfterACR(t *testing.T) {
	for name, order := range utf16Orders {
		t.Run(name, func(t *testing.T) {
			m, got := saveUTF16(t, order, inUTF16(order, "\ufeffa,b\nx\r"), 0, 1, "y")
			if want := inUTF16(order, "\ufeffa,b\nx,y"); got != want {
				t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
			}
		})
	}
}

// TestSave_UTF16KeepsWhatIsNotValid: half a surrogate pair, and the last
// byte of a file cut inside a character, are written back as they were.
func TestSave_UTF16KeepsWhatIsNotValid(t *testing.T) {
	for name, order := range utf16Orders {
		unit := func(u uint16) string { return string(order.AppendUint16(nil, u)) }
		in := func(s string) string { return inUTF16(order, s) }
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct{ name, before, after string }{
				{"high half", unit(0xfeff) + in("a,b\nx,") + unit(0xd83d) + in("z\n"), in("1,2\n")},
				{"low half", unit(0xfeff) + in("a,b\nx,") + unit(0xde00) + in("\n"), in("1,2\n")},
				{"halves swapped", unit(0xfeff) + in("a,b\n") + unit(0xde00) + unit(0xd83d) + in(",y\n"), in("1,2\n")},
				{"odd byte after a row", unit(0xfeff) + in("a,b\nx,y\n"), in("1,2\n") + "\x00"},
				{"odd byte in the row edited", unit(0xfeff) + in("a,b\nx,y\n"), in("1,2") + "\xff"},
			} {
				row := 1
				raw := tc.before + tc.after
				m, got := saveUTF16(t, order, raw, row, 0, "9")
				if want := tc.before + strings.Replace(tc.after, in("1"), in("9"), 1); got != want {
					t.Errorf("%s: status %q\n got % x\nwant % x", tc.name, m.statusMsg, got, want)
				}
			}
		})
	}
}

// TestOpen_UTF16WithoutABOM: told by its ASCII characters, as csvi does,
// and saved without a BOM as well.
func TestOpen_UTF16WithoutABOM(t *testing.T) {
	long := strings.Repeat("東京都千代田区,上海,一二三\r\n", 9000) // past the sample
	for name, order := range utf16Orders {
		for _, text := range []string{"a,b\n1,2\n", "a,b\n1,2", "会社名称一覧表,値\n上野,100\n", "h,i\n" + long} {
			t.Run(name, func(t *testing.T) {
				m, got := saveUTF16(t, order, inUTF16(order, text), 0, 1, "漢")
				lines := strings.SplitAfterN(text, "\n", 3)
				_, end, _ := strings.Cut(lines[1], ",")
				old, _, _ := strings.Cut(strings.TrimRight(end, "\r\n"), ",")
				lines[1] = strings.Replace(lines[1], ","+old, ",漢", 1)
				if want := inUTF16(order, strings.Join(lines, "")); got != want {
					t.Errorf("%.20q: status %q\n got % .60x\nwant % .60x", text, m.statusMsg, got, want)
				}
			})
		}
	}
}

// TestOpen_NULsAreNotUTF16: a UTF-8 or Shift_JIS file that holds a NUL is
// still one, wherever the NUL is, unless every line break is where UTF-16
// would have it (see TestSave_NamedEncodingIsNotAsked).
func TestOpen_NULsAreNotUTF16(t *testing.T) {
	for _, text := range []string{
		"a\x00b,c\nd,e\n", "ab,c\n\x00d,e\n", "\x00a,b\nc,d\n", "a,b\n1,\x00\x00\n",
		strings.Repeat("ab,cd,ef\n", 40) + "\x00,x\n", "\x82\xa0,b\n" + strings.Repeat("\x82\xa0,\x82\xa2\n", 40) + "\x00,\x82\xa2\n",
	} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("t.csv", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		m := openWithOptions(t, "t.csv", csvindex.Options{}, true)
		editAndAutosave(t, m, 0, 1, "\x00", "z")
		first, rest, _ := strings.Cut(text, "\n")
		cell, _, _ := strings.Cut(first, ",")
		want := cell + ",z"
		if n := strings.Count(first, ","); n > 1 {
			want += "," + strings.SplitN(first, ",", 3)[2]
		}
		if got := readFile(t, "t.csv"); got != want+"\n"+rest {
			t.Errorf("%q: status %q, saved %q, want %q", text, m.statusMsg, got, want+"\n"+rest)
		}
	}
}

// TestNewFiles_OneInUTF16: each file is read, and saved, in its own
// encoding.
func TestNewFiles_OneInUTF16(t *testing.T) {
	paths, m := newTestFilesModel(t, "h,i\na,b\n", inUTF16(binary.LittleEndian, "\ufeffh\ti\nあ\tい\n"))
	m.width, m.height = 60, 10
	m.switchSheet(1, 1)
	if got, want := gridRows(m, 2), "h i\nあ い"; got != want {
		t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
	}
	goTo(m, 0, 0)
	runCmd(t, m, typeCell(t, m, "う"))
	if got, want := readFile(t, paths[1]), inUTF16(binary.LittleEndian, "\ufeffh\ti\nう\tい\n"); got != want {
		t.Errorf("saved % x, want % x", got, want)
	}
	m.switchSheet(-1, 1)
	goTo(m, 0, 0)
	runCmd(t, m, typeCell(t, m, "う"))
	if got, want := readFile(t, paths[0]), "h,i\nう,b\n"; got != want {
		t.Errorf("saved %q, want %q", got, want)
	}
}

// TestSave_UTF16RefusesWhatIsNotText: a value pasted that isn't UTF-8 has
// no place in the file, and the save says which cell.
func TestSave_UTF16RefusesWhatIsNotText(t *testing.T) {
	raw := inUTF16(binary.LittleEndian, "\ufeffa,b\n1,2\n")
	// FC 80 is what the odd last byte of a file is decoded to: two of them
	// make an even number of bytes, but no characters.
	for _, value := range []string{"x\xffy", "\xfc\x80", "\xfc\x80\xfc\x80", "a\xfc\x80b\xfc\x80"} {
		t.Run(fmt.Sprintf("%x", value), func(t *testing.T) {
			m, got := saveUTF16(t, binary.LittleEndian, raw, 0, 1, value)
			if got != raw || !m.dirty {
				t.Errorf("saved % x (unsaved: %v), want the file as it was", got, m.dirty)
			}
			if want := "cell B2: it has bytes that aren't UTF-8"; !strings.Contains(m.statusMsg, want) {
				t.Errorf("status %q, want it to say %q", m.statusMsg, want)
			}
		})
	}
}
