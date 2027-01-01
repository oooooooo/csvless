package tui

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/testenv"
)

// openWith opens path as `csvless path` does with -encoding set to enc.
func openWith(t *testing.T, path string, enc csvindex.Encoding) *Model {
	t.Helper()
	return openWithOptions(t, path, csvindex.Options{Encoding: enc}, false)
}

// openWithOptions opens path as `csvless path` does with opts (-d,
// -encoding) and, if noHeader, -header=false.
func openWithOptions(t *testing.T, path string, opts csvindex.Options, noHeader bool) *Model {
	t.Helper()
	f, err := csvindex.Open(path, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	deadline := time.Now().Add(2 * time.Second * raceSlowdown)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	m := New(path, path, f, true, false, noHeader, false)
	m.width, m.height = 400, 10
	return m
}

// writeSJIS writes content to path in the working directory.
func writeSJIS(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sjisRows are the kinds of Shift_JIS bytes a file can carry in a row
// the user doesn't edit. A save decoded the file to UTF-8 and encoded
// every row back, so a character with more than one Shift_JIS code came
// back as another code (an IBM extension "ⅰ", FA 40, as the NEC-selected
// EE EF), and bytes that are no character at all failed the save.
var sjisRows = []struct{ name, row string }{
	{"plain", "\x82\xa0,\x82\xa4"},                      // あ,う
	{"half-width kana", "\xb1,\xb2"},                    // ｱ,ｲ
	{"NEC special", "\x87\x40,\x87\x8a"},                // ①,㈱
	{"NEC-selected IBM extension", "\xed\x40,\xee\xef"}, // 纊,ⅰ
	{"IBM extension", "\xfa\x40,\xfa\x5b"},              // ⅰ,∵
	{"unmapped pair", "\x85\x40,x"},                     // no character
	{"user-defined area", "\xf0\x40,x"},                 // U+FFFD to x/text, U+E000 to CP932
	{"lone lead byte", "x,\x82"},                        // cut off before the line ends
	{"quoted, across lines", "\"\x82\xa0\n\xfa\x40\",x"},
	{"0x80 and FD to FF", "\x80,\xfd\xfe\xff"},
	{"IBM duplicates of NEC specials", "\xfa\x58,\xfa\x4a\xfa\x54"}, // ㈱,Ⅰ￢
}

// TestSave_ShiftJISKeepsUneditedRowsByteForByte is a Shift_JIS file,
// detected or named with -encoding=sjis, saved after an edit to another
// row: every row the user didn't edit, the header included, must be on
// disk exactly as it was, with either line ending.
func TestSave_ShiftJISKeepsUneditedRowsByteForByte(t *testing.T) {
	encodings := map[string]csvindex.Encoding{"auto": csvindex.EncodingAuto, "sjis": csvindex.EncodingShiftJIS}
	for encName, enc := range encodings {
		for _, nl := range []string{"\n", "\r\n"} {
			for _, r := range sjisRows {
				t.Run(r.name+"/"+map[string]string{"\n": "LF", "\r\n": "CRLF"}[nl]+"/"+encName, func(t *testing.T) {
					t.Chdir(t.TempDir())
					header := "\x8c\xa9,\xfa\x40" // 見,ⅰ
					orig := header + nl + r.row + nl + "\x82\xa2,b" + nl
					if err := os.WriteFile("t.csv", []byte(orig), 0o644); err != nil {
						t.Fatal(err)
					}
					m := openWith(t, "t.csv", enc)
					last := m.file.RowCount() - m.headerRows - 1
					editAndAutosave(t, m, last, 1, "b", "c")
					want := header + nl + r.row + nl + "\x82\xa2,c" + nl
					if got := readFile(t, "t.csv"); got != want {
						t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
					}
					if m.dirty {
						t.Errorf("the edit is still unsaved: %s", m.statusMsg)
					}
				})
			}
		}
	}
}

// TestSave_ShiftJISEditedRowIsShiftJIS is the row the user edited: it is
// written in Shift_JIS, the new value included, and never as UTF-8.
func TestSave_ShiftJISEditedRowIsShiftJIS(t *testing.T) {
	t.Chdir(t.TempDir())
	orig := "h,x\n\x82\xa0,b\n"
	if err := os.WriteFile("t.csv", []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "t.csv")
	editAndAutosave(t, m, 0, 1, "b", "漢字")
	if got, want := readFile(t, "t.csv"), "h,x\n\x82\xa0,\x8a\xbf\x8e\x9a\n"; got != want {
		t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
	}
}

// TestSave_ShiftJISCannotHoldTheEdit is an edit Shift_JIS has no code
// for: the save is refused, the file stays as it was, the footer says
// which cell, and the edit stays unsaved rather than being lost or
// written as something else.
func TestSave_ShiftJISCannotHoldTheEdit(t *testing.T) {
	t.Chdir(t.TempDir())
	orig := "h,x\n\x82\xa0,b\n"
	if err := os.WriteFile("t.csv", []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, "t.csv")
	editAndAutosave(t, m, 0, 1, "b", "😀")
	if got := readFile(t, "t.csv"); got != orig {
		t.Errorf("the file changed:\n got % x\nwant % x", got, orig)
	}
	if !m.dirty {
		t.Error("the edit counts as saved")
	}
	for _, want := range []string{"B2", "U+1F600", "Shift_JIS"} {
		if !strings.Contains(m.statusMsg, want) {
			t.Errorf("status = %q, want it to say %q", m.statusMsg, want)
		}
	}
	if v, ok := m.overlay.Get(0, 1); !ok || v != "😀" {
		t.Errorf("the edit = %q, %v; want it kept", v, ok)
	}
	if !bytes.Contains([]byte(stripANSI(m.View().Content)), []byte("B2")) {
		t.Errorf("the footer doesn't show the cell:\n%s", stripANSI(m.View().Content))
	}
}

// TestSave_ShiftJISKeepsTheFramingAroundTheRows covers the starting
// states around the rows: a last row with no line ending that ends in a
// lone lead byte, line endings mixed in one file, a UTF-8 BOM in front
// of Shift_JIS, and -header=false (every row is data, so the edited row
// is the first one).
func TestSave_ShiftJISKeepsTheFramingAroundTheRows(t *testing.T) {
	cases := []struct {
		name          string
		orig, want    string
		row, col      int
		before, after string
		noHeader      bool
		enc           csvindex.Encoding
	}{
		{"last row ends in a lead byte", "h,x\n\x82\xa2,b\nx,\x82", "h,x\n\x82\xa2,c\nx,\x82", 0, 1, "b", "c", false, csvindex.EncodingAuto},
		{"mixed line endings", "h,x\r\n\x82\xa2,b\n\xfa\x40,y\r\n", "h,x\r\n\x82\xa2,c\n\xfa\x40,y\r\n", 0, 1, "b", "c", false, csvindex.EncodingAuto},
		{"BOM in front", "\xef\xbb\xbfh,\xfa\x40\n\x82\xa2,b\n", "\xef\xbb\xbfh,\xfa\x40\n\x82\xa2,c\n", 0, 1, "b", "c", false, csvindex.EncodingAuto},
		{"-encoding=utf8 on a Shift_JIS file", "h,x\n\x82\xa2,b\n\xfa\x40,\x85\x40\n", "h,x\n\x82\xa2,c\n\xfa\x40,\x85\x40\n", 0, 1, "b", "c", false, csvindex.EncodingUTF8},
		{"-header=false", "\x82\xa2,b\n\xfa\x40,\x85\x40\n", "\x82\xa2,c\n\xfa\x40,\x85\x40\n", 0, 1, "b", "c", true, csvindex.EncodingAuto},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", tc.orig)
			m := openWithOptions(t, "t.csv", csvindex.Options{Encoding: tc.enc}, tc.noHeader)
			editAndAutosave(t, m, tc.row, tc.col, tc.before, tc.after)
			if got := readFile(t, "t.csv"); got != tc.want {
				t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, tc.want)
			}
		})
	}
}

// TestSave_ShiftJISEditedRowKeepsItsOtherCells is the row the user
// edited: its other cells keep their bytes (an IBM extension, bytes that
// are no character, a quoted cell with a doubled quote, "ポ" whose second
// byte is the '|' delimiter), and only the edited cell is new, quoted if
// it needs to be and written as Windows writes Shift_JIS.
func TestSave_ShiftJISEditedRowKeepsItsOtherCells(t *testing.T) {
	cases := []struct {
		name      string
		delimiter rune
		row       string
		col       int
		before    string
		after     string
		want      string
	}{
		{"IBM extension and bytes that are no character", ',', "\xfa\x40,\x85\x40,b", 2, "b", "c", "\xfa\x40,\x85\x40,c"},
		{"quoted cell", ',', "\"\x82\xa0,\"\"q\"\"\",b", 1, "b", "c", "\"\x82\xa0,\"\"q\"\"\",c"},
		{"pipe inside a character", '|', "\x83\x7c|\x83\x7c\x83\x7c|b", 2, "b", "c", "\x83\x7c|\x83\x7c\x83\x7c|c"},
		{"new value needs quotes", ',', "\xfa\x40,b", 1, "b", "x,\"y\"", "\xfa\x40,\"x,\"\"y\"\"\""},
		{"new value is an IBM extension", ',', "\xfa\x40,b", 1, "b", "ⅰ∵", "\xfa\x40,\xfa\x40\x81\xe6"},
		{"new value has NEC specials", ',', "\x87\x8a,b", 0, "㈱", "㈱x∵Ⅰ№℡￢", "\x87\x8ax\x81\xe6\x87\x54\x87\x82\x87\x84\x81\xca,b"},
		{"first cell edited", ',', "b,\xfa\x40", 0, "b", "", ",\xfa\x40"},
		{"new value has a newline and a leading space", ',', "\xfa\x40,b", 1, "b", " x\ny", "\xfa\x40,\" x\ny\""},
		{"edit past the row's end", ',', "\xfa\x40", 2, "", "z", "\xfa\x40,,z"},
		{"new value keeps a 0x80 byte", ',', "\x80,\xfa\x40", 0, "\u0080", "\u0080x", "\x80x,\xfa\x40"},
		{"a kept cell of a megabyte", ',', strings.Repeat("\xfa\x40\x85\x40\x80", 200000) + ",b", 1, "b", "c", strings.Repeat("\xfa\x40\x85\x40\x80", 200000) + ",c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			d := string(tc.delimiter)
			writeSJIS(t, "t.csv", "h"+d+"x"+d+"y\n"+tc.row+"\n\x82\xa2"+d+"z"+d+"w\n")
			m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: tc.delimiter}, false)
			editAndAutosave(t, m, 0, tc.col, tc.before, tc.after)
			want := "h" + d + "x" + d + "y\n" + tc.want + "\n\x82\xa2" + d + "z" + d + "w\n"
			if got := readFile(t, "t.csv"); got != want {
				t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
			}
		})
	}
}

// TestSave_ShiftJISRefusedEditCanBeUndone is a refused edit taken back
// with U: the next save goes through and the file is as it was, byte for
// byte. It also covers rewriting a cell that held bytes that are no
// character: the editor shows them as U+FFFD, which has no Shift_JIS code.
func TestSave_ShiftJISRefusedEditCanBeUndone(t *testing.T) {
	for name, edit := range map[string][2]string{
		"¥":                      {"b", "¥"},
		"a cell of no character": {"\ufffd", "\ufffdX"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			orig := "h,x\n\xfa\x40,b\n\xfa\x40,\x85\x40\n"
			writeSJIS(t, "t.csv", orig)
			m := openWith(t, "t.csv", csvindex.EncodingAuto)
			row, ref := 0, "B2"
			if edit[0] != "b" {
				row, ref = 1, "B3"
			}
			editAndAutosave(t, m, row, 1, edit[0], edit[1])
			if got := readFile(t, "t.csv"); got != orig {
				t.Fatalf("the refused save changed the file:\n got % x\nwant % x", got, orig)
			}
			if !strings.Contains(m.statusMsg, ref) {
				t.Errorf("status = %q, want it to name %s", m.statusMsg, ref)
			}
			m.row, m.col = row, 1
			_, cmd := m.handleKey(key("U"))
			runCmd(t, m, cmd)
			if got := readFile(t, "t.csv"); got != orig {
				t.Errorf("after U: status %q\n got % x\nwant % x", m.statusMsg, got, orig)
			}
			if m.dirty || !strings.HasPrefix(m.statusMsg, "saved") {
				t.Errorf("after U, dirty = %v and status %q; want the file saved", m.dirty, m.statusMsg)
			}
		})
	}
}

// TestSave_ShiftJISLaterSavesKeepTheFile covers saves after the first in
// one session, and a save while a filter hides rows: each writes every
// row in the file's order, the unedited ones as they were.
func TestSave_ShiftJISLaterSavesKeepTheFile(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h,x\n\xfa\x40,a\n\x85\x40,b\n\x82\xa0,c\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 1, "a", "A")
	editAndAutosave(t, m, 2, 1, "c", "C")
	if got, want := readFile(t, "t.csv"), "h,x\n\xfa\x40,A\n\x85\x40,b\n\x82\xa0,C\n"; got != want {
		t.Errorf("after two saves\n got % x\nwant % x", got, want)
	}
	filterFor(t, m, "b")
	// v edits the data row under the cursor, the second one of the file.
	editAndAutosave(t, m, m.dataRow(0), 1, "b", "B")
	if got, want := readFile(t, "t.csv"), "h,x\n\xfa\x40,A\n\x85\x40,B\n\x82\xa0,C\n"; got != want {
		t.Errorf("saved while filtered\n got % x\nwant % x", got, want)
	}
}

// TestSave_ShiftJISCopyKeepsTheBytes is "c" after a refusal: the copy
// holds the session's version with the unedited rows' bytes as they were.
func TestSave_ShiftJISCopyKeepsTheBytes(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h,x\n\xfa\x40,b\n\x85\x40,\xee\xef\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	replaceFile(t, "t.csv", "h,x\nOTHER,b\n")
	editAndAutosave(t, m, 0, 1, "b", "c")
	m.handleKey(key("w"))
	m.handleKey(key("c"))
	if m.mode != modeSavePrompt {
		t.Fatalf("mode = %v after c, want the save prompt", m.mode)
	}
	m.input.SetValue("copy-out.csv")
	_, save := m.handleKey(keyEnter())
	runCmd(t, m, save)
	if got, want := readFile(t, "copy-out.csv"), "h,x\n\xfa\x40,c\n\x85\x40,\xee\xef\n"; got != want {
		t.Errorf("copy: status %q\n got % x\nwant % x", m.statusMsg, got, want)
	}
	if got, want := readFile(t, "t.csv"), "h,x\nOTHER,b\n"; got != want {
		t.Errorf("the changed file = %q, want it left as it is", got)
	}
	if !m.dirty {
		t.Error("the edit counts as saved after a copy")
	}
}

// TestSave_ShiftJISAndUTF8FilesInOneSession is a Shift_JIS file and a
// UTF-8 one opened together: each is saved in its own encoding, with its
// unedited rows as they were.
func TestSave_ShiftJISAndUTF8FilesInOneSession(t *testing.T) {
	paths, m := newTestFilesModel(t, "h,x\n\xfa\x40,b\n", "h,x\nⅰ,b\n")
	editAndAutosave(t, m, 0, 1, "b", "c")
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.sheetIndex != 1 {
		t.Fatalf("gt didn't switch files (sheet %d)", m.sheetIndex)
	}
	_, cmd := m.Update(editorFinishedMsg{sheet: 1, row: 0, col: 1, original: "b", value: "d"})
	runCmd(t, m, cmd)
	if got, want := readFile(t, paths[0]), "h,x\n\xfa\x40,c\n"; got != want {
		t.Errorf("%s\n got % x\nwant % x", paths[0], got, want)
	}
	if got, want := readFile(t, paths[1]), "h,x\nⅰ,d\n"; got != want {
		t.Errorf("%s = %q, want %q", paths[1], got, want)
	}
}

// TestSave_UTF8KeepsItsBOM is a UTF-8 file that starts with a BOM: the
// save writes it back in front of the rows.
func TestSave_UTF8KeepsItsBOM(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "\xef\xbb\xbfh,x\nあ,b\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 1, "b", "c")
	if got, want := readFile(t, "t.csv"), "\xef\xbb\xbfh,x\nあ,c\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestSave_ShiftJISRowsTheSplicingCantKeep covers edited rows whose other
// cells take more than copying: an empty row, written as a whole row; a
// delimiter of two bytes ("、" 81 41), which the row's bytes are split on
// by character, so the other cells ("ⅰ≒" as EE EF 87 90, or bytes that
// are no character) keep their bytes; and a cell ending in a lone lead
// byte (82) with a new '|' (7C) after it, which together would read back
// as one character and shift every column, so the save is refused and
// names the cell.
func TestSave_ShiftJISRowsTheSplicingCantKeep(t *testing.T) {
	cases := []struct {
		name          string
		delimiter     rune
		orig          string
		row, col      int
		before, after string
		want          string // "" if the save is refused
		refusedAt     string
	}{
		{"empty row", 0, "h,x\n\n\x82\xa0,b\n", 0, 0, "", "z", "h,x\nz\n\x82\xa0,b\n", ""},
		{"delimiter of two bytes", '、', "h\x81\x41x\n\xee\xef\x87\x90\x81\x41b\n", 0, 1, "b", "c", "h\x81\x41x\n\xee\xef\x87\x90\x81\x41c\n", ""},
		{"delimiter of two bytes, a cell of no character", '、', "h\x81\x41x\n\x85\x40\x81\x41b\n", 0, 1, "b", "c", "h\x81\x41x\n\x85\x40\x81\x41c\n", ""},
		{"lone lead byte before a new pipe", '|', "h|x\n\x82\n", 0, 1, "", "z", "", `cell A2: its last byte reads as one character with the new "|" after it`},
		{"lone lead byte in the second cell before a new pipe", '|', "h|x|y\na|\x82\n", 0, 2, "", "z", "", `cell B2: its last byte reads as one character with the new "|" after it`},
		{"lone lead byte before two new columns", '|', "h|x|y\n\x82\n", 0, 2, "", "z", "", `cell A2: its last byte reads as one character with the new "|" after it`},
		{"lone lead byte before a new pipe, CRLF", '|', "h|x\r\n\x82\r\n", 0, 1, "", "z", "", `cell A2: its last byte reads as one character with the new "|" after it`},
		// The delimiter "x" is also what a check of the cell next to a
		// new one must not take for one more separator.
		{"lone lead byte before a new x", 'x', "hxyxz\nax\x82\n", 0, 2, "", "z", "", `cell B2: its last byte reads as one character with the new "x" after it`},
		// Dense enough with bytes that are no character that Open keeps a
		// copy of the file rather than recording them.
		{"lone lead byte before a new pipe, in a copy of the file", '|', "h|x\n" + strings.Repeat("\xff|y\n", 5000) + "\x82\n", 5000, 1, "", "z", "", `cell A5002: its last byte reads as one character with the new "|" after it`},
		// -d names a delimiter Shift_JIS has no code for, so no row has it
		// and every row is one cell: an edit to that cell is written, one
		// past it would need the delimiter and is refused naming it.
		{"delimiter with no Shift_JIS code", '😀', "h\n\xfa\x40\n\x82\xa0\n", 1, 0, "\u3042", "z", "h\n\xfa\x40\nz\n", ""},
		// "ⅰ" has two codes, FA 40 and EE EF: each separator of an edited
		// row keeps the code it had, and one for a new column takes the
		// code of the separator before it.
		{"delimiter with two codes", 'ⅰ', "h\xee\xefx\xee\xefy\n\xfa\x5b\xee\xef\x85\x40\xee\xefb\n", 0, 2, "b", "c", "h\xee\xefx\xee\xefy\n\xfa\x5b\xee\xef\x85\x40\xee\xefc\n", ""},
		{"delimiter with two codes, both in one row", 'ⅰ', "h\xfa\x40x\xee\xefy\n\xfa\x5b\xfa\x40\x85\x40\xee\xefb\n", 0, 2, "b", "c", "h\xfa\x40x\xee\xefy\n\xfa\x5b\xfa\x40\x85\x40\xee\xefc\n", ""},
		{"delimiter with two codes, one inside quotes", 'ⅰ', "h\xee\xefx\n\"\xfa\x5b\xee\xef\x85\x40\"\xee\xefb\n", 0, 1, "b", "c", "h\xee\xefx\n\"\xfa\x5b\xee\xef\x85\x40\"\xee\xefc\n", ""},
		{"delimiter with two codes, two new columns", 'ⅰ', "h\xfa\x40x\xee\xefy\xee\xefz\xee\xefw\xee\xefv\n\x85\x40\xfa\x40b\xee\xefc\n", 0, 4, "", "z", "h\xfa\x40x\xee\xefy\xee\xefz\xee\xefw\xee\xefv\n\x85\x40\xfa\x40b\xee\xefc\xee\xef\xee\xefz\n", ""},
		{"delimiter with two codes, a new column in a row of one cell", 'ⅰ', "h\xee\xefx\n\x85\x40\n", 0, 1, "", "z", "h\xee\xefx\n\x85\x40\xfa\x40z\n", ""},
		{"delimiter with two codes, a new column", 'ⅰ', "h\xee\xefx\xee\xefy\n\x85\x40\xee\xefb\n", 0, 2, "", "z", "h\xee\xefx\xee\xefy\n\x85\x40\xee\xefb\xee\xefz\n", ""},
		{"delimiter of a half-width kana", 'ｱ', "h\xb1x\n\xfa\x40\xb1b\n", 0, 1, "b", "c", "h\xb1x\n\xfa\x40\xb1c\n", ""},
		{"delimiter of 0x80", '\u0080', "h\x80x\n\xfa\x40\x80\x85\x40\x80b\n", 0, 2, "b", "c", "h\x80x\n\xfa\x40\x80\x85\x40\x80c\n", ""},
		{"delimiter with no Shift_JIS code, a new column", '😀', "h\n\x82\xa0\n", 0, 1, "", "z", "", "U+1F600"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", tc.orig)
			m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: tc.delimiter, Encoding: csvindex.EncodingShiftJIS}, false)
			editAndAutosave(t, m, tc.row, tc.col, tc.before, tc.after)
			got := readFile(t, "t.csv")
			if tc.want == "" {
				if got != tc.orig || !m.dirty || !strings.Contains(m.statusMsg, tc.refusedAt) {
					t.Errorf("status %q, dirty %v\n got % x\nwant the file as it was and %s named", m.statusMsg, m.dirty, got, tc.refusedAt)
				}
				if v, ok := m.overlay.Get(tc.row, tc.col); !ok || v != tc.after {
					t.Errorf("the edit = %q, %v; want %q kept", v, ok, tc.after)
				}
				return
			}
			if got != tc.want {
				t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, tc.want)
			}
		})
	}
}

// TestSave_ShiftJISAfterTheFileWasCutShort is a Shift_JIS file another
// program cuts short in place (": > t.csv") after csvless opened it. The
// save read the opened file's bytes again and the process died of
// SIGBUS; now it is refused as changed on disk with the edit kept, and
// "o" then writes this session's version, the unedited rows as they were.
// A rewrite in place that keeps the length is the same case: "o" must
// write what the screen showed, not what the other program wrote.
//
// The rows are either sparse enough with bytes that are no character for
// Open to record them, or so dense that it keeps a copy of the file.
func TestSave_ShiftJISAfterTheFileWasCutShort(t *testing.T) {
	for kind, row := range map[string]string{
		"recorded": "\xfa\x40,\x85\x40\n",
		"copied":   "\xff\xfe,\x85\x40\n",
	} {
		t.Run(kind, func(t *testing.T) {
			testSaveAfterTheFileWasCutShort(t, row)
		})
	}
}

func testSaveAfterTheFileWasCutShort(t *testing.T, row string) {
	orig := "h,x\n" + strings.Repeat(row, 4096) + "\x82\xa2,b\n"
	want := "h,x\n" + strings.Repeat(row, 4096) + "\x82\xa2,c\n"
	for name, spoil := range map[string]func(t *testing.T){
		"cut short": func(t *testing.T) {
			if err := os.Truncate("t.csv", 0); err != nil {
				testenv.SkipIfMapped(t, err)
				t.Fatal(err)
			}
		},
		"rewritten in place": func(t *testing.T) {
			f, err := os.OpenFile("t.csv", os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if _, err := f.WriteAt([]byte("Z,Z"), 4); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", orig)
			m := openWith(t, "t.csv", csvindex.EncodingAuto)
			spoil(t)
			spoiled := readFile(t, "t.csv")
			editAndAutosave(t, m, 4096, 1, "b", "c")
			if !m.dirty || !strings.Contains(m.statusMsg, "changed on disk") || readFile(t, "t.csv") != spoiled {
				t.Fatalf("dirty %v, status %q; want the save refused and the other program's file left", m.dirty, m.statusMsg)
			}
			if v, ok := m.overlay.Get(4096, 1); !ok || v != "c" {
				t.Errorf("the edit = %q, %v; want it kept", v, ok)
			}
			m.handleKey(key("w"))
			_, cmd := m.handleKey(key("o"))
			runCmd(t, m, cmd)
			if got := readFile(t, "t.csv"); got != want {
				t.Errorf("after o: status %q\n got %d bytes, want %d", m.statusMsg, len(got), len(want))
			}
		})
	}
}

// TestSave_ShiftJISRefusalPastTheLastExcelColumn is a refused value in
// column 16385, past XFD, the last column an A1 reference can name: the
// footer names the cell by row and column number instead.
func TestSave_ShiftJISRefusalPastTheLastExcelColumn(t *testing.T) {
	t.Chdir(t.TempDir())
	orig := "h" + strings.Repeat(",h", 16384) + "\n\x82\xa0" + strings.Repeat(",b", 16384) + "\n"
	writeSJIS(t, "t.csv", orig)
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 16384, "b", "😀")
	if got := readFile(t, "t.csv"); got != orig {
		t.Error("the file changed")
	}
	if !m.dirty || !strings.Contains(m.statusMsg, "row 2, column 16385") || !strings.Contains(m.statusMsg, "U+1F600") {
		t.Errorf("dirty %v, status %q; want the edit kept and row 2, column 16385 named", m.dirty, m.statusMsg)
	}
	if v, ok := m.overlay.Get(0, 16384); !ok || v != "😀" {
		t.Errorf("the edit = %q, %v; want it kept", v, ok)
	}
}

// TestSave_ShiftJISPasteWhileFiltered is "p" on a row a filter left on
// screen: the paste lands on that row of the file, and a value with no
// Shift_JIS code is refused naming the cell, keeping it.
func TestSave_ShiftJISPasteWhileFiltered(t *testing.T) {
	t.Chdir(t.TempDir())
	orig := "h,x\n\xfa\x40,a\n\x85\x40,b\n\xee\xef,c\n"
	writeSJIS(t, "t.csv", orig)
	m := openWith(t, "t.csv", csvindex.EncodingShiftJIS) // named: 85 40 is no character
	old := clipboardRead
	t.Cleanup(func() { clipboardRead = old })
	filterFor(t, m, "c")
	paste := func(value string) {
		t.Helper()
		clipboardRead = func(context.Context) (string, error) { return value, nil }
		m.row, m.col = 0, 1
		cmd := pressClipboardKey(t, m, "p")
		if cmd == nil {
			t.Fatalf("the paste of %q started no save: %s", value, m.statusMsg)
		}
		runCmd(t, m, cmd)
	}
	paste("😀")
	if got := readFile(t, "t.csv"); got != orig || !m.dirty || !strings.Contains(m.statusMsg, "B4") {
		t.Errorf("status %q, dirty %v\n got % x\nwant the file as it was and B4 named", m.statusMsg, m.dirty, got)
	}
	if v, ok := m.overlay.Get(2, 1); !ok || v != "😀" {
		t.Errorf("the paste = %q, %v; want it kept on the third data row", v, ok)
	}
	paste("ⅰ")
	if got, want := readFile(t, "t.csv"), "h,x\n\xfa\x40,a\n\x85\x40,b\n\xee\xef,\xfa\x40\n"; got != want {
		t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
	}
}

// TestSave_ShiftJISRowEditedTwiceThenUndoneAndReopened covers two edits
// in one row, "U" on one of them after it was saved, and an edit after
// the saved file is opened again: each save keeps every byte the user
// didn't change.
func TestSave_ShiftJISRowEditedTwiceThenUndoneAndReopened(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h,x,y\n\xfa\x40,a,b\n\x85\x40,\xee\xef,c\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 1, "a", "A")
	editAndAutosave(t, m, 0, 2, "b", "B")
	if got, want := readFile(t, "t.csv"), "h,x,y\n\xfa\x40,A,B\n\x85\x40,\xee\xef,c\n"; got != want {
		t.Errorf("after two edits in a row\n got % x\nwant % x", got, want)
	}
	m.row, m.col = 0, 1
	_, cmd := m.handleKey(key("U"))
	runCmd(t, m, cmd)
	if got, want := readFile(t, "t.csv"), "h,x,y\n\xfa\x40,a,B\n\x85\x40,\xee\xef,c\n"; got != want {
		t.Errorf("after U\n got % x\nwant % x", got, want)
	}
	m = openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 1, 2, "c", "C")
	if got, want := readFile(t, "t.csv"), "h,x,y\n\xfa\x40,a,B\n\x85\x40,\xee\xef,C\n"; got != want {
		t.Errorf("after reopening\n got % x\nwant % x", got, want)
	}
}

// TestSave_ShiftJISRowThatIsNotCSV is an edit to a Shift_JIS row with
// quotes inside a field. The save was refused as "not valid RFC 4180
// CSV"; it writes the edit now, with the cell of quotes as it was.
func TestSave_ShiftJISRowThatIsNotCSV(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h,x\n\xfa\x40 \"q\" 1,b\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	editAndAutosave(t, m, 0, 1, "b", "c")
	if got, want := readFile(t, "t.csv"), "h,x\n\xfa\x40 \"q\" 1,c\n"; got != want || m.dirty {
		t.Errorf("status %q, dirty %v\n got % x\nwant % x", m.statusMsg, m.dirty, got, want)
	}
}

// TestSave_ShiftJISWKey is "w" on a Shift_JIS file with an edit that is
// not saved yet: it writes the edit with the other bytes as they were,
// and a value with no Shift_JIS code is refused naming the cell.
func TestSave_ShiftJISWKey(t *testing.T) {
	for _, tc := range []struct{ value, want, refusedAt string }{
		{"c", "h,x\n\xfa\x40,c\n\x85\x40,\xee\xef\n", ""},
		{"😀", "", "B2"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Chdir(t.TempDir())
			orig := "h,x\n\xfa\x40,b\n\x85\x40,\xee\xef\n"
			writeSJIS(t, "t.csv", orig)
			m := openWith(t, "t.csv", csvindex.EncodingAuto)
			// The edit as it stands when its autosave hasn't run.
			m.overlay.Set(0, 1, tc.value)
			m.dirty = true
			_, cmd := m.handleKey(key("w"))
			if cmd == nil {
				t.Fatalf("w started no save: %s", m.statusMsg)
			}
			runCmd(t, m, cmd)
			got := readFile(t, "t.csv")
			if tc.refusedAt != "" {
				if got != orig || !m.dirty || !strings.Contains(m.statusMsg, tc.refusedAt) {
					t.Errorf("status %q, dirty %v\n got % x\nwant the file as it was and %s named", m.statusMsg, m.dirty, got, tc.refusedAt)
				}
				return
			}
			if got != tc.want || m.dirty {
				t.Errorf("status %q, dirty %v\n got % x\nwant % x", m.statusMsg, m.dirty, got, tc.want)
			}
		})
	}
}

// TestSave_ShiftJISCannotHoldTheEditOfAChangedFile is a value Shift_JIS
// has no code for, saved to a file another program changed: the refusal
// names the cell, not the change, since the rows are written before the
// file on disk is compared, so "w" then saves again rather than asking
// "o"/"c", and a copy can't be asked for with the value in it. The file
// and the edit stay as they are.
func TestSave_ShiftJISCannotHoldTheEditOfAChangedFile(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h,x\n\xfa\x40,b\n")
	m := openWith(t, "t.csv", csvindex.EncodingAuto)
	replaceFile(t, "t.csv", "h,x\nOTHER,b\n")
	editAndAutosave(t, m, 0, 1, "b", "😀")
	for _, step := range []string{"the autosave", "w"} {
		if step == "w" {
			_, cmd := m.handleKey(key("w"))
			if m.mode != modeNormal || cmd == nil {
				t.Fatalf("w: mode %v, cmd %v; want a save, not a question", m.mode, cmd != nil)
			}
			runCmd(t, m, cmd)
		}
		if !strings.Contains(m.statusMsg, "B2") {
			t.Errorf("after %s: status = %q, want it to name B2", step, m.statusMsg)
		}
		if got := readFile(t, "t.csv"); got != "h,x\nOTHER,b\n" {
			t.Errorf("after %s: the changed file = %q, want it left as it is", step, got)
		}
		if v, ok := m.overlay.Get(0, 1); !ok || v != "😀" || !m.dirty {
			t.Errorf("after %s: the edit = %q, %v, dirty %v; want it kept", step, v, ok, m.dirty)
		}
	}
}

// TestSave_ShiftJISFileOfMostlyBytesThatAreNoCharacter is a file most of
// whose bytes decode to no character, as a UTF-8 file with a broken byte
// past the detection sample reads, or NEC-selected codes: Open keeps a
// copy of its bytes rather than a record per character, and a save still
// writes every byte the user didn't change as it was, in an unedited row
// and in the edited one.
func TestSave_ShiftJISFileOfMostlyBytesThatAreNoCharacter(t *testing.T) {
	t.Chdir(t.TempDir())
	rows := strings.Repeat("\xff\xfe,\xee\xef\x85\x40\n", 4096)
	writeSJIS(t, "t.csv", "h,x\n"+rows+"\xff\xfe,b\n")
	m := openWith(t, "t.csv", csvindex.EncodingShiftJIS)
	editAndAutosave(t, m, 4096, 1, "b", "c")
	if got, want := readFile(t, "t.csv"), "h,x\n"+rows+"\xff\xfe,c\n"; got != want {
		t.Errorf("status %q: the saved file differs from the edit alone (%d bytes, want %d)", m.statusMsg, len(got), len(want))
	}
}

// TestSave_ShiftJISShortRowsSaveInTime is a Shift_JIS file of two million
// short rows dense with NEC-selected codes, so Open keeps a copy of it,
// edited in its last row and then its first: each save writes the edit
// with every other byte as it was, and takes time in proportion to the
// file. Finding each row from a checkpoint a thousand rows back took 6 s
// a save here (130 s with -race).
func TestSave_ShiftJISShortRowsSaveInTime(t *testing.T) {
	t.Chdir(t.TempDir())
	rows := strings.Repeat("\xee\xef\n", 2_000_000)
	writeSJIS(t, "t.csv", "h\n"+rows+"\xff,b\n")
	m := openWith(t, "t.csv", csvindex.EncodingShiftJIS)
	for _, step := range []struct {
		row         int
		before, now string
		want        string
	}{
		{2_000_000, "", "c", "h\n" + rows + "\xff,c\n"},
		{0, "ⅰ", "x", "h\nx\n" + rows[3:] + "\xff,c\n"},
	} {
		col := 0
		if step.row == 2_000_000 {
			col = 1
			step.before = "b"
		}
		start := time.Now()
		editAndAutosave(t, m, step.row, col, step.before, step.now)
		if d, limit := time.Since(start), 2*time.Second*raceSlowdown; d > limit {
			t.Errorf("the save of row %d took %v", step.row, d)
		}
		if got := readFile(t, "t.csv"); got != step.want {
			t.Errorf("row %d: status %q: the saved file differs from the edit alone (%d bytes, want %d)", step.row, m.statusMsg, len(got), len(step.want))
		}
	}
}

// TestSave_ShiftJISWritesWhatWindowsWritesForLookAlikes covers characters
// no Shift_JIS code reads back as, typed on Linux (mozc) or macOS: "〜"
// U+301C where Windows has "～" U+FF5E. The save refused them; Windows
// (CP932, as iconv writes it; Python's cp932 lacks "—") writes each as the code of
// its full-width look-alike, and the file reads back as that look-alike.
// "¥" and "‾" are still refused: the one-byte codes WHATWG gives them
// read back as "\" and "~", another character, not a look-alike. Each
// edit goes through both ways an edited row is written: spliced into the
// row's other cells, and as a whole row (an empty row).
func TestSave_ShiftJISWritesWhatWindowsWritesForLookAlikes(t *testing.T) {
	cases := []struct {
		char     string
		code     string // "" if the save is refused
		readBack string
		refused  string
	}{
		{"〜", "\x81\x60", "～", ""},
		{"−", "\x81\x7c", "－", ""},
		{"‖", "\x81\x61", "∥", ""},
		{"—", "\x81\x5c", "―", ""},
		{"¢", "\x81\x91", "￠", ""},
		{"£", "\x81\x92", "￡", ""},
		{"¬", "\x81\xca", "￢", ""},
		{"¥", "", "", "U+00A5"},
		{"‾", "", "", "U+203E"},
	}
	rows := []struct {
		name, orig string
		row, col   int
		before     string
		want       func(code string) string
	}{
		{"spliced into the row", "h,x\n\x82\xa0,b\n", 0, 1, "b",
			func(code string) string { return "h,x\n\x82\xa0,10" + code + "20\n" }},
		{"as a whole row", "h,x\n\n\x82\xa0,b\n", 0, 0, "",
			func(code string) string { return "h,x\n10" + code + "20\n\x82\xa0,b\n" }},
	}
	for _, c := range cases {
		for _, r := range rows {
			t.Run(c.char+"/"+r.name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				writeSJIS(t, "t.csv", r.orig)
				m := openWith(t, "t.csv", csvindex.EncodingShiftJIS)
				value := "10" + c.char + "20"
				editAndAutosave(t, m, r.row, r.col, r.before, value)
				got := readFile(t, "t.csv")
				if c.code == "" {
					if got != r.orig || !m.dirty || !strings.Contains(m.statusMsg, c.refused) {
						t.Errorf("status %q, dirty %v\n got % x\nwant the file as it was and %s named", m.statusMsg, m.dirty, got, c.refused)
					}
					return
				}
				if want := r.want(c.code); got != want {
					t.Fatalf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
				}
				if m.dirty {
					t.Errorf("the edit is still unsaved: %s", m.statusMsg)
				}
				reopened := openWith(t, "t.csv", csvindex.EncodingShiftJIS)
				if v, _ := reopened.cellValue(r.row, r.col); v != "10"+c.readBack+"20" {
					t.Errorf("reopened, the cell is %q, want %q", v, "10"+c.readBack+"20")
				}
			})
		}
	}
}

// TestSave_ShiftJISLookAlikeOfTheDelimiter covers -d naming the
// look-alike an edited character is written as: "〜" goes to disk as
// "～" (81 60), the delimiter's code, so the cell must be quoted as one
// holding "～" is, or it splits in two. -d naming the character itself
// ("〜") matches nothing in the file, which reads back as "～": a new
// column written with it would not be one, so it is refused as a
// delimiter with no code of its own.
func TestSave_ShiftJISLookAlikeOfTheDelimiter(t *testing.T) {
	cases := []struct {
		name      string
		delimiter rune
		orig      string
		row, col  int
		before    string
		after     string
		want      string // "" if the save is refused
		readBack  []string
	}{
		{"spliced into the row", '～', "h\x81\x60x\n\x82\xa0\x81\x60b\n", 0, 1, "b", "10〜20",
			"h\x81\x60x\n\x82\xa0\x81\x60\"10\x81\x6020\"\n", []string{"あ", "10～20"}},
		{"as a whole row", '～', "h\x81\x60x\n\n\x82\xa0\x81\x60b\n", 0, 0, "", "10〜20",
			"h\x81\x60x\n\"10\x81\x6020\"\n\x82\xa0\x81\x60b\n", []string{"10～20"}},
		{"-d names the character, a new column", '〜', "h\n\x82\xa0\n", 0, 1, "", "z", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", tc.orig)
			opts := csvindex.Options{Delimiter: tc.delimiter, Encoding: csvindex.EncodingShiftJIS}
			m := openWithOptions(t, "t.csv", opts, false)
			editAndAutosave(t, m, tc.row, tc.col, tc.before, tc.after)
			got := readFile(t, "t.csv")
			if tc.want == "" {
				if got != tc.orig || !m.dirty || !strings.Contains(m.statusMsg, "the delimiter") {
					t.Errorf("status %q, dirty %v\n got % x\nwant the file as it was and the delimiter named", m.statusMsg, m.dirty, got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("status %q\n got % x\nwant % x", m.statusMsg, got, tc.want)
			}
			reopened := openWithOptions(t, "t.csv", opts, false)
			for col, want := range tc.readBack {
				if v, _ := reopened.cellValue(tc.row, col); v != want {
					t.Errorf("reopened, column %d is %q, want %q", col, v, want)
				}
			}
			if v, ok := reopened.cellValue(tc.row, len(tc.readBack)); ok && v != "" {
				t.Errorf("reopened, the row has another column %q: the cell was split", v)
			}
		})
	}
}

// TestSave_ShiftJISLoneLeadByteReasonFromEveryEdit covers the other ways
// to edit the cell next to a lone lead byte: "p" pastes into it and "w"
// saves; each is refused naming the cell with the lone lead byte and why.
func TestSave_ShiftJISLoneLeadByteReasonFromEveryEdit(t *testing.T) {
	const orig = "h|x\n\x82\n"
	const want = `cell A2: its last byte reads as one character with the new "|" after it`
	for name, edit := range map[string]func(m *Model){
		"p": func(m *Model) {
			old := clipboardRead
			t.Cleanup(func() { clipboardRead = old })
			clipboardRead = func(context.Context) (string, error) { return "z", nil }
			m.row, m.col = 0, 1
			runCmd(t, m, pressClipboardKey(t, m, "p"))
		},
		"w": func(m *Model) {
			// An edit not yet saved, as one made before the index was
			// built is, for "w" to save.
			m.overlay.Set(0, 1, "z")
			_, cmd := m.handleKey(key("w"))
			runCmd(t, m, cmd)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", orig)
			m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: '|', Encoding: csvindex.EncodingShiftJIS}, false)
			edit(m)
			if got := readFile(t, "t.csv"); got != orig || !strings.Contains(m.statusMsg, want) {
				t.Errorf("status %q\n got % x\nwant the file as it was and %q", m.statusMsg, got, want)
			}
		})
	}
}
