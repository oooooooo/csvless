package tui

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// asciiPrefix is a header and enough ASCII rows to fill the 64 KiB the
// encoding is detected from, so a row after it decides nothing.
func asciiPrefix() string {
	return "h,x\n" + strings.Repeat("abc,def\n", 9000)
}

// lateRow is the 0-based data row after asciiPrefix's rows, file row
// 9002 as a cell reference counts it.
const lateRow = 9000

// sjisLate is a Shift_JIS file whose first 64 KiB is ASCII: "東京,b"
// comes only after asciiPrefix.
var sjisLate = asciiPrefix() + "\x93\x8c\x8b\x9e,b\n"

// wantRefused checks a save of the file at path, whose content was orig,
// was refused for the cell ref: the file is as it was, the edit at
// row, col is value and still unsaved, the status names the cell and
// file row 9002 as the one that isn't UTF-8, and the footer of an
// 80-column screen, which cuts the status short, still says which
// -encoding to reopen with.
func wantRefused(t *testing.T, m *Model, path, orig string, row, col int, value, ref string) {
	t.Helper()
	if got := readFile(t, path); got != orig {
		t.Errorf("the file changed; status %q", m.statusMsg)
	}
	if !m.dirty {
		t.Error("the edit counts as saved")
	}
	if v, ok := m.overlay.Get(row, col); !ok || v != value {
		t.Errorf("the edit = %q, %v; want %q kept", v, ok, value)
	}
	for _, want := range []string{ref + ":", "row 9002 has bytes that aren't UTF-8"} {
		if !strings.Contains(m.statusMsg, want) {
			t.Errorf("status = %q, want it to say %q", m.statusMsg, want)
		}
	}
	wantHintAt80(t, m)
}

// wantHintAt80 checks the footer of an 80-column screen says which
// -encoding to reopen with.
func wantHintAt80(t *testing.T, m *Model) {
	t.Helper()
	defer func(w int) { m.width = w }(m.width)
	m.width = 80
	if screen := stripANSI(m.View().Content); !strings.Contains(screen, "needs -encoding=sjis/utf8") {
		t.Errorf("the 80-column footer doesn't say which -encoding to use:\n%s", screen)
	}
}

// TestSave_LateShiftJISRefusesANonASCIIEdit is a Shift_JIS file whose
// first 64 KiB is ASCII, opened with the encoding detected: it opens as
// UTF-8, and a save wrote the new value in UTF-8 into the Shift_JIS file
// and said it succeeded. The save is now refused for any edit with a
// character outside ASCII, wherever the edited cell is, the file in
// front of it having a UTF-8 BOM or not. The refusal is conservative:
// the bytes that aren't UTF-8 may be in the very cell being replaced,
// and the raw bytes "y" copied from such a cell are refused too.
func TestSave_LateShiftJISRefusesANonASCIIEdit(t *testing.T) {
	cases := []struct {
		name          string
		row, col      int
		original, new string
		ref           string
	}{
		{"in the Shift_JIS row", lateRow, 0, "\x93\x8c\x8b\x9e", "大阪", "cell A9002"},
		{"in a row before the Shift_JIS bytes", 0, 1, "def", "大阪", "cell B2"},
		{"in a new column", 0, 2, "", "大", "cell C2"},
		{"bytes that aren't UTF-8", 0, 1, "def", "\x93\x8c", "cell B2"},
	}
	for _, bom := range []string{"", "\xef\xbb\xbf"} {
		for _, c := range cases {
			t.Run(c.name+map[string]string{"": "", "\xef\xbb\xbf": "/BOM"}[bom], func(t *testing.T) {
				t.Chdir(t.TempDir())
				orig := bom + sjisLate
				writeSJIS(t, "t.csv", orig)
				m := newTestModelOpening(t, "t.csv")
				editAndAutosave(t, m, c.row, c.col, c.original, c.new)
				wantRefused(t, m, "t.csv", orig, c.row, c.col, c.new, c.ref)
			})
		}
	}
}

// TestSave_LateShiftJISRefusesAPaste is "p" pasting non-ASCII text into
// the same file: the autosave it starts is refused.
func TestSave_LateShiftJISRefusesAPaste(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", sjisLate)
	m := newTestModelOpening(t, "t.csv")
	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "大阪", nil }
	t.Cleanup(func() { clipboardRead = old })
	m.row, m.col = 0, 1
	cmd := pressClipboardKey(t, m, "p")
	if cmd == nil {
		t.Fatalf("the paste started no autosave: %s", m.statusMsg)
	}
	runCmd(t, m, cmd)
	wantRefused(t, m, "t.csv", sjisLate, 0, 1, "大阪", "cell B2")
}

// TestSave_LateShiftJISRefusesOnW is "w" after an autosave was refused:
// the save it starts is refused the same way.
func TestSave_LateShiftJISRefusesOnW(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", sjisLate)
	m := newTestModelOpening(t, "t.csv")
	editAndAutosave(t, m, 0, 1, "def", "大阪")
	m.statusMsg = ""
	_, cmd := m.handleKey(key("w"))
	if cmd == nil {
		t.Fatalf("w started no save: %s", m.statusMsg)
	}
	runCmd(t, m, cmd)
	wantRefused(t, m, "t.csv", sjisLate, 0, 1, "大阪", "cell B2")
}

// TestSave_LateShiftJISRevertSavesTheRest is "U" on the refused cell:
// the edit is dropped, and the autosave writes the ASCII edit made
// before it.
func TestSave_LateShiftJISRevertSavesTheRest(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", sjisLate)
	m := newTestModelOpening(t, "t.csv")
	editAndAutosave(t, m, 0, 1, "def", "c")
	editAndAutosave(t, m, 1, 1, "def", "大阪")
	want := strings.Replace(sjisLate, "abc,def\n", "abc,c\n", 1)
	wantRefused(t, m, "t.csv", want, 1, 1, "大阪", "cell B3")
	m.row, m.col = 1, 1
	_, cmd := m.handleKey(key("U"))
	if cmd == nil {
		t.Fatalf("U started no autosave: %s", m.statusMsg)
	}
	runCmd(t, m, cmd)
	if got := readFile(t, "t.csv"); got != want {
		t.Errorf("after U: status %q; the file isn't the ASCII edit alone", m.statusMsg)
	}
	if m.dirty {
		t.Errorf("after U: the edits are still unsaved: %s", m.statusMsg)
	}
}

// TestSave_LateShiftJISSavesAnASCIIEdit is an ASCII edit to the same
// file: it reads the same in UTF-8 and Shift_JIS, so the save writes it,
// in the Shift_JIS row too, and keeps every other byte.
func TestSave_LateShiftJISSavesAnASCIIEdit(t *testing.T) {
	cases := map[string]struct {
		row      int
		original string
		want     string
	}{
		"first row":     {0, "def", strings.Replace(sjisLate, "abc,def\n", "abc,c\n", 1)},
		"Shift_JIS row": {lateRow, "b", asciiPrefix() + "\x93\x8c\x8b\x9e,c\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", sjisLate)
			m := newTestModelOpening(t, "t.csv")
			editAndAutosave(t, m, c.row, 1, c.original, "c")
			if got := readFile(t, "t.csv"); got != c.want {
				t.Errorf("status %q; the file isn't the edit alone", m.statusMsg)
			}
			if m.dirty {
				t.Errorf("the edit is still unsaved: %s", m.statusMsg)
			}
		})
	}
}

// TestSave_LateShiftJISWithEncodingFlag is the same file opened with
// -encoding: with -encoding=sjis, as the refusal says, the edit is
// written in Shift_JIS; with -encoding=utf8 the user has said the file
// is UTF-8, so the edit is written in UTF-8.
func TestSave_LateShiftJISWithEncodingFlag(t *testing.T) {
	cases := map[string]struct {
		enc  csvindex.Encoding
		want string
	}{
		"sjis": {csvindex.EncodingShiftJIS, "\x93\x8c\x8b\x9e,\x91\xe5\x8d\xe3\n"},
		"utf8": {csvindex.EncodingUTF8, "\x93\x8c\x8b\x9e,大阪\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", sjisLate)
			m := openWith(t, "t.csv", c.enc)
			editAndAutosave(t, m, lateRow, 1, "b", "大阪")
			if got, want := readFile(t, "t.csv"), asciiPrefix()+c.want; got != want {
				t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got[len(asciiPrefix()):], want[len(asciiPrefix()):])
			}
			if m.dirty {
				t.Errorf("the edit is still unsaved: %s", m.statusMsg)
			}
		})
	}
}

// TestSave_LongUTF8FileSavesANonASCIIEdit is a UTF-8 file longer than
// the 64 KiB the encoding is detected from, all of it valid: a non-ASCII
// edit anywhere in it is saved in UTF-8.
func TestSave_LongUTF8FileSavesANonASCIIEdit(t *testing.T) {
	// The 6-byte header puts the 64 KiB boundary inside an "あ" (each row
	// is 8 bytes), so detection must not split that character.
	orig := "h,xyz\n" + strings.Repeat("あ,def\n", 9000) + "東京,b\n"
	cases := map[string]struct {
		row      int
		original string
		want     string
	}{
		"first row": {0, "def", strings.Replace(orig, "あ,def\n", "あ,大阪\n", 1)},
		"last row":  {lateRow, "b", strings.Replace(orig, "東京,b\n", "東京,大阪\n", 1)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("t.csv", []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}
			m := newTestModelOpening(t, "t.csv")
			editAndAutosave(t, m, c.row, 1, c.original, "大阪")
			if got := readFile(t, "t.csv"); got != c.want {
				t.Errorf("status %q; the file isn't the edit in UTF-8", m.statusMsg)
			}
			if m.dirty {
				t.Errorf("the edit is still unsaved: %s", m.statusMsg)
			}
		})
	}
}

// TestSave_LateShiftJISOneFileOfTwo is `csvless a.csv b.csv` with a.csv
// the late Shift_JIS file and b.csv UTF-8: a non-ASCII edit is refused
// in a.csv and saved in b.csv.
func TestSave_LateShiftJISOneFileOfTwo(t *testing.T) {
	_, m := newTestFilesModel(t, sjisLate, "h,x\na,b\n")
	editAndAutosave(t, m, 0, 1, "def", "大阪")
	wantRefused(t, m, "a.csv", sjisLate, 0, 1, "大阪", "cell B2")
	m.handleKey(key("g"))
	m.handleKey(key("t"))
	if m.filename != "b.csv" {
		t.Fatalf("gt went to %q, want b.csv", m.filename)
	}
	_, cmd := m.Update(editorFinishedMsg{sheet: m.sheetIndex, row: 0, col: 1, original: "b", value: "大阪"})
	if cmd == nil {
		t.Fatalf("the edit in b.csv started no autosave: %s", m.statusMsg)
	}
	runCmd(t, m, cmd)
	if got, want := readFile(t, "b.csv"), "h,x\na,大阪\n"; got != want {
		t.Errorf("status %q\n got %q\nwant %q", m.statusMsg, got, want)
	}
}

// TestSave_StdinIsUTF8 is piped input, which is always read as UTF-8
// whatever its bytes: a non-ASCII edit is saved in UTF-8 to the path
// typed at "w", as before.
func TestSave_StdinIsUTF8(t *testing.T) {
	m, finish := newGrowingTestModel(t, "h,x\n\x93\x8c\x8b\x9e,b\n")
	finish()
	m.indexingDone = true
	m.savePath = ""
	if cmd := edit(m, 0, 1, "b", "大阪"); cmd != nil {
		runCmd(t, m, cmd)
	}
	t.Chdir(t.TempDir())
	runCmd(t, m, saveVia(m, "out.csv"))
	if got, want := readFile(t, "out.csv"), "h,x\n\x93\x8c\x8b\x9e,大阪\n"; got != want {
		t.Errorf("status %q\n got % x\nwant % x", m.statusMsg, got, want)
	}
}

// TestSave_LateShiftJISFileShapes is the refusal with the file around
// the Shift_JIS row shaped otherwise: rows after it, one of them quoted
// across lines, so the row named is the one with the bytes and not the
// last; CRLF line endings; no line ending at the end; and -header=false,
// where the edited row is the file's first.
func TestSave_LateShiftJISFileShapes(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		noHeader bool
		row      int
		ref      string
	}{
		{"rows after it", sjisLate + "\"x\ny\",z\nabc,def\n", false, 0, "cell B2"},
		{"CRLF", strings.ReplaceAll(sjisLate, "\n", "\r\n"), false, 0, "cell B2"},
		{"no line ending at the end", strings.TrimSuffix(sjisLate, "\n"), false, 0, "cell B2"},
		{"-header=false", sjisLate, true, 1, "cell B2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", c.content)
			m := openWithOptions(t, "t.csv", csvindex.Options{}, c.noHeader)
			editAndAutosave(t, m, c.row, 1, "def", "大阪")
			wantRefused(t, m, "t.csv", c.content, c.row, 1, "大阪", c.ref)
		})
	}
}

// TestSave_LateShiftJISPastTheLastCellRef is the refusal in a row past
// 1,048,576, which has no cell reference: the footer still says which
// -encoding to reopen with, and the status names the row and column.
func TestSave_LateShiftJISPastTheLastCellRef(t *testing.T) {
	t.Chdir(t.TempDir())
	const rows = 1 << 20
	orig := "h,x\n" + strings.Repeat("a,b\n", rows) + "\x93\x8c,b\n"
	writeSJIS(t, "t.csv", orig)
	m := newTestModelOpening(t, "t.csv")
	editAndAutosave(t, m, rows-1, 1, "b", "大阪")
	if got := readFile(t, "t.csv"); got != orig {
		t.Errorf("the file changed; status %q", m.statusMsg)
	}
	for _, want := range []string{"row 1048577, column 2:", "row 1048578 has bytes that aren't UTF-8"} {
		if !strings.Contains(m.statusMsg, want) {
			t.Errorf("status = %q, want it to say %q", m.statusMsg, want)
		}
	}
	wantHintAt80(t, m)
}
