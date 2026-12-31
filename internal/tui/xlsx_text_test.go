package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// escapedTexts are texts an xlsx file holds only escaped: what looks like
// an _xHHHH_ escape, and characters XML has no place for.
var escapedTexts = []string{
	"code_x0041_1", "_x0041_", "_x005F_", "_x005f_x0041_", "_x005F_x0041_", "_x0041_x0042_", "__x0041__",
	"a\x00b", "a\x01b", "\x1b[31mred", "\x0b\x0c\x0e\x1f", "\ufffe\uffff",
	// A character escaped starts with the "_" that closes what is before it.
	"_x0041\x01", "_x005F\x1b",
	" _x0041_ ", "日本_x0041_\x01😀", "a\tb_x0009_",
}

// plainTexts need no escape.
var plainTexts = []string{"_x004", "_x0041", "_X0041_", "x0041_", "_xZZZZ_", "日本", "\ufffd", "a\tb", " a ", "<&>\"'", "_"}

// TestSave_XlsxKeepsTheTextTyped: the text typed is the one the file holds
// then, for csvless and for any reader of its format.
func TestSave_XlsxKeepsTheTextTyped(t *testing.T) {
	for _, value := range append(append([]string{}, escapedTexts...), plainTexts...) {
		m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
		typeCell(t, m, value)
		// Twice: the second is of a file opened anew for it.
		for range 2 {
			pressSave(t, m, "w")
			if got := savedCell(t, m.savePath, 0, 1, 0); got != value {
				t.Errorf("%q: saved %q (%s)", value, got, m.statusMsg)
			}
		}
	}
}

// TestSave_XlsxKeepsTextsApart: excelize files a text under the escape of
// it, so a text that is another's escape came out as that other one.
func TestSave_XlsxKeepsTextsApart(t *testing.T) {
	texts := append([]string{"a\x01b", "a_x0001_b", "a_x005F_x0001_b", "a_x005F_x005F_x0001_b", "a_x0001_b"}, append(escapedTexts, plainTexts...)...)
	for name, reversed := range map[string]bool{"in order": false, "reversed": true} {
		rows := [][]string{{"h"}}
		for range texts {
			rows = append(rows, []string{"a"})
		}
		m := newTestWorkbookModel(t, map[string][][]string{"one": rows}, []string{"one"})
		want := make([]string, len(texts))
		for i := range texts {
			want[i] = texts[i]
			if reversed {
				want[i] = texts[len(texts)-1-i]
			}
			goTo(m, i, 0)
			typeCell(t, m, want[i])
		}
		pressSave(t, m, "w")
		for i, w := range want {
			if got := savedCell(t, m.savePath, 0, i+1, 0); got != w {
				t.Errorf("%s: row %d: saved %q, want %q", name, i, got, w)
			}
		}
	}
}

// TestSave_XlsxEscapesAsExcel: what the file itself holds.
func TestSave_XlsxEscapesAsExcel(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	typeCell(t, m, "_x0041_ \x1b")
	pressSave(t, m, "w")
	xf, err := excelize.OpenFile(m.savePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = xf.Close() }()
	part, _ := xf.Pkg.Load("xl/sharedStrings.xml")
	if sst, _ := part.([]byte); !strings.Contains(string(sst), ">_x005F_x0041_ _x001B_</t>") {
		t.Errorf("the strings are %s", sst)
	}
}

// TestSave_XlsxEscapesDoNotCountAsText: the limit is on the text, not on
// its escape, which excelize cut at 32,767.
func TestSave_XlsxEscapesDoNotCountAsText(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}}, []string{"one"})
	value := strings.Repeat("x", 32760) + "_x0041_"
	typeCell(t, m, value)
	pressSave(t, m, "w")
	if got := savedCell(t, m.savePath, 0, 1, 0); got != value {
		t.Errorf("saved %d characters ending in %q (%s)", len(got), got[max(len(got)-8, 0):], m.statusMsg)
	}
}

// TestSave_XlsxRefusesWhatIsNotText: bytes that are no character can't be
// escaped, nor can a formula hold an escape; "�" took their place.
func TestSave_XlsxRefusesWhatIsNotText(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"x\xffy", "cell B2 isn't UTF-8"},
		{"\x82\xa0", "cell B2 isn't UTF-8"},
		{"=\"\xff\"", "cell B2 isn't UTF-8"},
		{"=\"\x1b\"", "cell B2: U+001B in a"},
		{"=\"\uffff\"", "cell B2: U+FFFF in a"},
	} {
		m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h", "i"}, {"a", "b"}}}, []string{"one"})
		m.height = 10
		before := readFile(t, m.savePath)
		m.Update(key("l"))
		typeCell(t, m, tc.value)
		pressSave(t, m, "w")
		if after := readFile(t, m.savePath); after != before || !m.anyDirty() {
			t.Errorf("%q: file changed: %v, unsaved: %v", tc.value, after != before, m.anyDirty())
		}
		m.width = 80
		screen := screenLines(m)
		if got := screen[len(screen)-1]; !strings.Contains(got, tc.want) {
			t.Errorf("%q: footer %q, want it to say %q", tc.value, got, tc.want)
		}
	}
}

// TestSave_XlsxNotTextOnAnotherSheet names the sheet, as for a text too long.
func TestSave_XlsxNotTextOnAnotherSheet(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"a"}}, "two": {{"h"}, {"b"}}}, []string{"one", "two"})
	m.width, m.height = 80, 10
	typeCell(t, m, "\xff")
	m.Update(key("g"))
	m.Update(key("t"))
	pressSave(t, m, "w")
	screen := screenLines(m)
	if got, want := screen[len(screen)-1], "cell one!A2 isn't UTF-8"; !strings.Contains(got, want) {
		t.Errorf("footer %q, want it to say %q", got, want)
	}
	if _, err := os.Stat(m.savePath); err != nil {
		t.Error(err)
	}
}

// TestSave_XlsxEscapesLeaveOtherTextsAlone: whatever stands in for an
// escaped text while it is written isn't a text of the workbook's, or one
// typed.
func TestSave_XlsxEscapesLeaveOtherTextsAlone(t *testing.T) {
	rows, want := [][]string{{"h", "i"}}, []string{}
	for i := range 12 {
		text := fmt.Sprintf("csvless %d", i)
		rows = append(rows, []string{text, "x"})
		want = append(want, text)
	}
	for n := 2; n <= len(rows); n++ {
		m := newTestWorkbookModel(t, map[string][][]string{"one": rows[:n]}, []string{"one"})
		m.width, m.height = 80, 30
		goTo(m, 0, 1)
		typeCell(t, m, "_x0041_")
		if n > 2 {
			goTo(m, 1, 1)
			typeCell(t, m, fmt.Sprintf("csvless %d", 2*n))
		}
		pressSave(t, m, "w")
		for r := range n - 1 {
			if got := savedCell(t, m.savePath, 0, r+1, 0); got != want[r] {
				t.Errorf("%d rows: row %d holds %q, want %q", n, r, got, want[r])
			}
		}
		if got := savedCell(t, m.savePath, 0, 1, 1); got != "_x0041_" {
			t.Errorf("%d rows: saved %q", n, got)
		}
	}
}

// TestSave_XlsxTypedTextIsNoStandIn: a text typed after an escaped one is
// itself, whatever it is.
func TestSave_XlsxTypedTextIsNoStandIn(t *testing.T) {
	rows := [][]string{{"h"}, {"a"}}
	for range 9 {
		rows = append(rows, []string{"a"})
	}
	m := newTestWorkbookModel(t, map[string][][]string{"one": rows}, []string{"one"})
	typeCell(t, m, "_x0041_")
	for i := 1; i < 10; i++ {
		goTo(m, i, 0)
		typeCell(t, m, fmt.Sprintf("csvless %d", i-1))
	}
	pressSave(t, m, "w")
	for i := 1; i < 10; i++ {
		if got, want := savedCell(t, m.savePath, 0, i+1, 0), fmt.Sprintf("csvless %d", i-1); got != want {
			t.Errorf("row %d: saved %q, want %q", i, got, want)
		}
	}
}
