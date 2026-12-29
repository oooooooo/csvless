package main

import (
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
	"github.com/oooooooo/csvless/internal/tui"
)

// TestHelpText_ListsEveryKeyFromHelpSections guards the single source of
// truth helpText and the in-app "H" screen (internal/tui's renderHelp) now
// share: tui.HelpSections. Before this, the two were hand-copied separate
// lists that drifted out of sync more than once while the keymap was being
// extended (a key added to one, forgotten in the other) — this test would
// have caught that, since it checks every key HelpSections documents
// actually appears in "-h"'s own rendering of it, not just that helpText
// happens to compile.
func TestHelpText_ListsEveryKeyFromHelpSections(t *testing.T) {
	sections := tui.HelpSections(
		tui.HelpEntry{Keys: "v", Desc: "edit cell in $EDITOR"},
		tui.HelpEntry{Keys: "w", Desc: "save now"},
	)
	text := helpText()
	for _, s := range sections {
		if !strings.Contains(text, s.Title+":") {
			t.Errorf("helpText() missing section title %q", s.Title)
		}
		for _, e := range s.Entries {
			if !strings.Contains(text, e.Keys) {
				t.Errorf("helpText() missing key %q (%s)", e.Keys, e.Desc)
			}
			if !strings.Contains(text, e.Desc) {
				t.Errorf("helpText() missing description %q for key %q", e.Desc, e.Keys)
			}
		}
	}
}

func TestParseOptions_DefaultsAutoDetectEverything(t *testing.T) {
	opts, err := parseOptions("", "auto")
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	if opts.Delimiter != 0 {
		t.Errorf("Delimiter = %q, want 0 (auto-detect)", opts.Delimiter)
	}
	if opts.Encoding != csvindex.EncodingAuto {
		t.Errorf("Encoding = %v, want EncodingAuto", opts.Encoding)
	}
}

func TestParseOptions_DelimiterLiteralChar(t *testing.T) {
	opts, err := parseOptions(";", "auto")
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	if opts.Delimiter != ';' {
		t.Errorf("Delimiter = %q, want ';'", opts.Delimiter)
	}
}

func TestParseOptions_DelimiterTabAlias(t *testing.T) {
	for _, in := range []string{"tab", "\t"} {
		opts, err := parseOptions(in, "auto")
		if err != nil {
			t.Fatalf("parseOptions(%q): %v", in, err)
		}
		if opts.Delimiter != '\t' {
			t.Errorf("parseOptions(%q).Delimiter = %q, want tab", in, opts.Delimiter)
		}
	}
}

func TestParseOptions_DelimiterMultiCharIsError(t *testing.T) {
	if _, err := parseOptions("::", "auto"); err == nil {
		t.Error("expected an error for a multi-character -d value")
	}
}

func TestParseOptions_EncodingValues(t *testing.T) {
	cases := map[string]csvindex.Encoding{
		"auto": csvindex.EncodingAuto,
		"utf8": csvindex.EncodingUTF8,
		"sjis": csvindex.EncodingShiftJIS,
	}
	for in, want := range cases {
		opts, err := parseOptions("", in)
		if err != nil {
			t.Fatalf("parseOptions(_, %q): %v", in, err)
		}
		if opts.Encoding != want {
			t.Errorf("parseOptions(_, %q).Encoding = %v, want %v", in, opts.Encoding, want)
		}
	}
}

func TestParseOptions_UnknownEncodingIsError(t *testing.T) {
	if _, err := parseOptions("", "latin1"); err == nil {
		t.Error("expected an error for an unrecognized -encoding value")
	}
}

// TestParseOptions_DelimiterCSVCantHave: the file opened with these, and
// every screen of it was "error reading header" (#58).
func TestParseOptions_DelimiterCSVCantHave(t *testing.T) {
	for _, d := range []string{"\"", "\n", "\r", "\x00", "\xff", "\ufffd"} {
		if _, err := parseOptions(d, "auto"); err == nil || !strings.Contains(err.Error(), "-d") {
			t.Errorf("parseOptions(%q) = %v, want an error about -d", d, err)
		}
	}
	for _, d := range []string{";", "|", " ", "a", "é", "、", "\x1f"} {
		if _, err := parseOptions(d, "auto"); err != nil {
			t.Errorf("parseOptions(%q) = %v, want it accepted", d, err)
		}
	}
}

// TestCheckStdinOptions_RejectsShiftJIS covers -encoding=sjis on piped
// input. Piped input is always read as UTF-8 (see csvindex.OpenGrowing), so
// the flag was silently ignored and Shift_JIS text showed up garbled with
// nothing saying why.
func TestCheckStdinOptions_RejectsShiftJIS(t *testing.T) {
	if err := checkStdinOptions(csvindex.Options{Encoding: csvindex.EncodingShiftJIS}); err == nil {
		t.Error("-encoding=sjis on stdin was accepted")
	}
	for _, enc := range []csvindex.Encoding{csvindex.EncodingAuto, csvindex.EncodingUTF8} {
		if err := checkStdinOptions(csvindex.Options{Encoding: enc}); err != nil {
			t.Errorf("encoding %v on stdin rejected: %v", enc, err)
		}
	}
}

// TestHelpText_DescriptionsLineUpWhenAmbiguousIsWide covers "-h" under
// RUNEWIDTH_EASTASIAN=1, where the arrow keys in "h / ←" are 2 cells each.
// The key column was padded with fmt's %-*s, which counts runes, so every
// description beside an arrow started a cell to the right of the others.
func TestHelpText_DescriptionsLineUpWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	text := helpText()
	want := -1
	for _, s := range tui.HelpSections(
		tui.HelpEntry{Keys: "v", Desc: "edit cell in $EDITOR"},
		tui.HelpEntry{Keys: "w", Desc: "save now"},
	) {
		for _, e := range s.Entries {
			suffix := "  " + e.Desc + "\n"
			i := strings.Index(text, "\n  "+e.Keys+" ")
			if i < 0 {
				t.Fatalf("helpText() has no line for %q", e.Keys)
			}
			line, _, _ := strings.Cut(text[i+1:], "\n")
			if !strings.HasSuffix(line+"\n", suffix) {
				t.Fatalf("line %q does not end with %q", line, e.Desc)
			}
			col := layout.Width(strings.TrimSuffix(line+"\n", suffix))
			if want < 0 {
				want = col
			}
			if col != want {
				t.Errorf("description of %q starts at column %d, want %d: %q", e.Keys, col, want, line)
			}
		}
	}
}
