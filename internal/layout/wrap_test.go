package layout

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// wrapSlowly is what Wrap must give, worked out the plain way: each
// paragraph a grapheme cluster at a time.
func wrapSlowly(s string, width int) []string {
	width = max(width, 1)
	var lines []string
	for para := range strings.SplitSeq(s, "\n") {
		line, w := "", 0
		for g := graphemeWidth.StringGraphemes(para); g.Next(); {
			gw := clusterWidth(g.Value(), g.Width())
			if w+gw > width && line != "" {
				lines = append(lines, line)
				line, w = "", 0
			}
			line += g.Value()
			w += gw
		}
		lines = append(lines, line)
	}
	return lines
}

// TestWrap_MixedText is random text of every kind of character that is
// wrapped differently, at narrow and wide widths.
func TestWrap_MixedText(t *testing.T) {
	pieces := []string{
		"a", "b ", "hello", "\n", "\n\n", "\r\n", "日", "本語", "ア", "é", "e\u0301",
		"👍", "👍🏽", "❤\ufe0f", "👨\u200d👩\u200d👧", "🇯🇵", "กำ", "ก็", "नि", "\u200b", "한", "각", "ｶﾞ", "ﾊﾟ", "ﾞ",
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		var b strings.Builder
		for range r.IntN(30) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		s, width := b.String(), r.IntN(12)
		if got, want := Wrap(s, width), wrapSlowly(s, width); !slices.Equal(got, want) {
			t.Fatalf("Wrap(%q, %d)\n got %q\nwant %q", s, width, got, want)
		}
	}
}

// TestWrap_CopiesNothing is a cell of many MB: only the list of its lines
// takes memory, not another copy of its text for each of them.
func TestWrap_CopiesNothing(t *testing.T) {
	for name, s := range map[string]string{
		"ASCII":    strings.Repeat("abcdefghi ", 1000),
		"Japanese": strings.Repeat("日本語の長い文章です", 1000),
		"Thai":     strings.Repeat("ภาษาไทยก็ได้", 1000),
	} {
		if n := testing.AllocsPerRun(5, func() { Wrap(s, 80) }); n > 20 {
			t.Errorf("%s: %.0f allocations for %d lines, want only the list's", name, n, len(Wrap(s, 80)))
		}
	}
}

// TestWrapped_AnyLines asks for lines of a text in any order, as scrolling
// back and forth does: they are those Wrap gives, and the count of lines is
// exact once the end was reached.
func TestWrapped_AnyLines(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 300 {
		var b strings.Builder
		for range r.IntN(4000) {
			b.WriteString([]string{"a", "hello ", "日本", "\n", "👍🏽", "ก็"}[r.IntN(6)])
		}
		s, width := b.String(), 1+r.IntN(12)
		want := Wrap(s, width)
		w := NewWrapped(s, width)
		for range 20 {
			from, n := r.IntN(len(want)+5), r.IntN(30)
			got := w.Lines(from, n)
			if !slices.Equal(got, want[min(from, len(want)):min(from+n, len(want))]) {
				t.Fatalf("width %d, lines %d+%d of %d: got %q", width, from, n, len(want), got)
			}
			if count, all := w.Known(); count > len(want) || all && count != len(want) {
				t.Fatalf("knows of %d lines (all: %v), want %d", count, all, len(want))
			}
		}
		if w.Lines(math.MaxInt-50, 50); true {
			if count, all := w.Known(); !all || count != len(want) {
				t.Fatalf("after the end: %d lines (all: %v), want %d", count, all, len(want))
			}
		}
	}
}
