package csvindex

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/testenv"
)

func TestFile_RawRow_Terminators(t *testing.T) {
	// Mixed line endings and no trailing newline on the last row, so each of
	// RawRow's three terminator cases is exercised in one file.
	path := writeTemp(t, "a\r\nb\nc")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)

	cases := []struct {
		i        int
		wantRaw  string
		wantTerm string
	}{
		{0, "a", "\r\n"},
		{1, "b", "\n"},
		{2, "c", ""},
	}
	for _, c := range cases {
		raw, term, ok := f.RawRow(c.i)
		if !ok {
			t.Fatalf("RawRow(%d): ok = false", c.i)
		}
		if string(raw) != c.wantRaw {
			t.Errorf("RawRow(%d) raw = %q, want %q", c.i, raw, c.wantRaw)
		}
		if string(term) != c.wantTerm {
			t.Errorf("RawRow(%d) term = %q, want %q", c.i, term, c.wantTerm)
		}
	}
	if _, _, ok := f.RawRow(99); ok {
		t.Error("RawRow(99): ok = true, want false for out-of-range row")
	}
}

func TestFile_Preamble(t *testing.T) {
	withBOM := writeTemp(t, string(utf8BOM)+"a,b\n1,2\n")
	f, err := Open(withBOM, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	if p := f.Preamble(); !bytes.Equal(p, utf8BOM) {
		t.Errorf("Preamble() = %v, want the UTF-8 BOM %v", p, utf8BOM)
	}
	// The BOM must not leak into the indexed content.
	row, _ := f.Row(0)
	if len(row) == 0 || row[0] != "a" {
		t.Errorf("first field = %q, want %q (BOM should be stripped from content)", row, "a")
	}

	noBOM := writeTemp(t, "a,b\n1,2\n")
	g, err := Open(noBOM, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = g.Close() }()
	if p := g.Preamble(); p != nil {
		t.Errorf("Preamble() = %v, want nil for a file with no BOM", p)
	}
}

// TestFile_ShiftJISRawRowIsTheSourceBytes is RawRow for a Shift_JIS file:
// the record's own bytes, IBM extension and undecodable bytes included,
// which a save writes back for a row nobody edited.
func TestFile_ShiftJISRawRowIsTheSourceBytes(t *testing.T) {
	rows := []string{"h,x", "\x82\xa0,\xfa\x40", "\"\x85\x40\n\x82\",\x80"}
	path := writeTemp(t, strings.Join(rows, "\r\n")+"\r\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	for i, want := range rows {
		raw, term, ok := f.RawRow(i)
		if !ok || string(raw) != want || string(term) != "\r\n" {
			t.Errorf("RawRow(%d) = % x, %q, %v; want % x, \"\\r\\n\", true", i, raw, term, ok, want)
		}
	}
}

// TestFile_ShiftJISEncodeFieldAsWindowsDoes is EncodeField for Shift_JIS:
// the IBM extension code for a character whose other code is a NEC-
// selected one, and the JIS X 0208 or NEC code for one that has those, as
// Windows writes them; an *UnencodableError for a character with no code.
func TestFile_ShiftJISEncodeFieldAsWindowsDoes(t *testing.T) {
	path := writeTemp(t, "\x82\xa0\n")
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	// Windows (iconv -t CP932) writes "ⅰ" as FA 40, not x/text's EE EF,
	// but keeps "∵ ㈱ Ⅰ № ℡ ￢" at their JIS X 0208 and NEC codes.
	for in, want := range map[string]string{
		"ⅰ":      "\xfa\x40",
		"∵￢":     "\x81\xe6\x81\xca",
		"㈱Ⅰ№℡":   "\x87\x8a\x87\x54\x87\x82\x87\x84",
		"あ,ｱ":    "\x82\xa0,\xb1",
		"\u0080": "\x80",
		"a\x00b": "a\x00b",
		"≒":      "\x81\xe0",
		"涖髙髜黑":   "\xfb\x40\xfb\xfc\xfc\x40\xfc\x4b",
		// No code reads back as these; Windows writes the code of the
		// look-alike that does ("～" "－" "∥" "―" "￠" "￡" "￢").
		"〜−‖—¢£¬": "\x81\x60\x81\x7c\x81\x61\x81\x5c\x81\x91\x81\x92\x81\xca",
	} {
		if got, err := f.EncodeField(in); err != nil || string(got) != want {
			t.Errorf("EncodeField(%q) = % x, %v; want % x", in, got, err, want)
		}
	}
	for _, in := range []string{"😀", "¥", "‾", "\ufffd"} {
		var unenc *UnencodableError
		if _, err := f.EncodeField(in); !errors.As(err, &unenc) || unenc.Encoding != "Shift_JIS" || string(unenc.Rune) != in {
			t.Errorf("EncodeField(%q) err = %v, want an *UnencodableError for Shift_JIS", in, err)
		}
	}
}

// TestFile_RawFieldsKeepsShiftJISCharactersWhole is RawFields with '|' as
// the delimiter, which is also the second byte of "ポ" (83 7C): the field
// holding it is not split there.
func TestFile_RawFieldsKeepsShiftJISCharactersWhole(t *testing.T) {
	path := writeTemp(t, "a|b\n\x83\x7c|\"x|\"\"y\"|z\n")
	f, err := Open(path, Options{Delimiter: '|'})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	raw, _, _ := f.RawRow(1)
	got, separators := f.RawFields(raw)
	want := []string{"\x83\x7c", "\"x|\"\"y\"", "z"}
	if len(separators) != 2 || string(separators[0]) != "|" || string(separators[1]) != "|" {
		t.Errorf("separators = %q, want two |", separators)
	}
	if len(got) != len(want) {
		t.Fatalf("RawFields = %q, want %q", got, want)
	}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("field %d = % x, want % x", i, got[i], want[i])
		}
	}
}

// TestFile_ShiftJISRawRowsAreTheFile is RawRow over files of random
// Shift_JIS bytes, valid or not: the rows and their terminators put back
// together are the file, byte for byte.
func TestFile_ShiftJISRawRowsAreTheFile(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	alphabet := []byte{'a', ',', '"', '\n', '\r', '|', 0x80, 0x81, 0x82, 0x83, 0x85, 0x87, 0x9f, 0xa0, 0xb1, 0xe0, 0xed, 0xee, 0xef, 0xf0, 0xfa, 0xfb, 0xfc, 0xfd, 0xff, 0x40, 0x7c, 0x7f, 0x8a, 0xa2, 0xe6, 0xfc}
	for n := range 3000 {
		b := make([]byte, 1+rng.IntN(40))
		for i := range b {
			b[i] = alphabet[rng.IntN(len(alphabet))]
		}
		if b[0] == 0xef { // keep a BOM out of it
			b[0] = 'a'
		}
		f, err := Open(writeTemp(t, string(b)), Options{Encoding: EncodingShiftJIS})
		if err != nil {
			t.Fatal(err)
		}
		waitIndexed(t, f)
		var got []byte
		for i := range f.RowCount() {
			raw, term, ok := f.RawRow(i)
			if !ok {
				t.Fatalf("file %d: RawRow(%d) not ok", n, i)
			}
			got = append(append(got, raw...), term...)
		}
		_ = f.Close()
		if !bytes.Equal(got, b) {
			t.Fatalf("file %d: rows put together\n got % x\nwant % x", n, got, b)
		}
	}
}

// TestFile_ShiftJISRawRowSurvivesTheFileShrinking is a Shift_JIS file cut
// short by another program after it was opened: RawRow still has every
// row as it was opened, without reading the file again (a read past the
// cut would kill the process with SIGBUS).
func TestFile_ShiftJISRawRowSurvivesTheFileShrinking(t *testing.T) {
	content := strings.Repeat("\xee\xef,\x85\x40,\x82\xa0,"+strings.Repeat("a", 200)+"\n", 4096)
	path := writeTemp(t, content)
	f, err := Open(path, Options{Encoding: EncodingShiftJIS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = f.Close() }()
	waitIndexed(t, f)
	if len(f.sjisExceptions) == 0 || f.sjisRaw != nil {
		t.Fatalf("%d exceptions, copy of %d bytes; want exceptions and no copy", len(f.sjisExceptions), len(f.sjisRaw))
	}
	if err := os.Truncate(path, 0); err != nil {
		testenv.SkipIfMapped(t, err)
		t.Fatal(err)
	}
	for i := range f.RowCount() {
		raw, _, ok := f.RawRow(i)
		if !ok || string(raw) != "\xee\xef,\x85\x40,\x82\xa0,"+strings.Repeat("a", 200) {
			t.Fatalf("RawRow(%d) = % x, %v", i, raw, ok)
		}
	}
}
