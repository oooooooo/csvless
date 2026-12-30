package layout

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/testenv"
)

// joinedPieces are clusters of many bytes a cell, and what may stand
// beside them.
var joinedPieces = []string{
	"a", " ", "漢", "é", "e\u0301", "ที่", "น้ำ", "हि", "क्षे", "বাং", "ខ្មែ", "각", "☘️", "⌚\ufe0e", "🇯🇵",
	"👍🏽", "👨‍👩‍👧‍👦", "👩🏽‍❤️‍💋‍👨🏽", "🏴󠁧󠁢󠁥󠁮󠁧󠁿", "\U0001d49c",
}

// TestTruncateWidth_JoinedTextAgreesWithTheRenderer cuts random mixes of
// them to every width a column can have, and measures them capped, beside
// the renderer's own truncation of the whole text; and the same of the
// text as the grid keeps it (PrepareCell). Only the first 4 bytes for each
// cell were looked at, so text that fills fewer cells with them was drawn
// short, without the mark.
func TestTruncateWidth_JoinedTextAgreesWithTheRenderer(t *testing.T) { sweepJoined(t) }

// TestTruncateWidth_JoinedTextAgreesWithTheRendererWide is the same with
// "…" two cells wide.
func TestTruncateWidth_JoinedTextAgreesWithTheRendererWide(t *testing.T) {
	if testenv.Wide(t) {
		sweepJoined(t)
	}
}

func sweepJoined(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 400 {
		// Few kinds in one text, so that some are of long clusters only.
		kinds := make([]string, 1+random.IntN(3))
		for i := range kinds {
			kinds[i] = joinedPieces[random.IntN(len(joinedPieces))]
		}
		var b strings.Builder
		for range random.IntN(70) {
			b.WriteString(kinds[random.IntN(len(kinds))])
		}
		s := b.String()
		prepared := PrepareCell(s, 40)
		for width := ellipsisWidth; width <= 40; width++ {
			want := ansi.Truncate(s, width, ellipsis)
			for _, text := range []string{s, prepared} {
				if got, w := TruncateWidth(text, width); got != want || w != ansi.StringWidth(want) {
					t.Fatalf("TruncateWidth(%q, %d) = %q width %d, want %q", text, width, got, w, want)
				}
				if got, want := WidthCapped(text, width), min(ansi.StringWidth(s), width); got != want {
					t.Fatalf("WidthCapped(%q, %d) = %d, want %d", text, width, got, want)
				}
			}
		}
	}
}

// TestPrepareCell_CutTextAlwaysSaysSo is text that fills no column however
// much of it is read, or takes unusually many bytes to: what is left of it
// ends in the mark, and reading it takes no longer for a huge cell.
func TestPrepareCell_CutTextAlwaysSaysSo(t *testing.T) {
	const many = 1 << 20
	for name, tc := range map[string]struct{ cell, want string }{
		"a letter with endless accents": {"ab" + strings.Repeat("\u0301", many), "a…"},
		"only accents":                  {strings.Repeat("\u0301", many), "…"},
		"only joiners":                  {"a" + strings.Repeat("\u200d", many), "…"},
		"line breaks":                   {"a" + strings.Repeat("\n", many) + "b", "a…"},
		"some line breaks":              {"a" + strings.Repeat("\n", 1000) + "b", "a b"},
		"not UTF-8":                     {strings.Repeat("\x80", many), strings.Repeat(`\x80`, 9) + `\x8…`},
		"not UTF-8, short":              {strings.Repeat("\x80", 200), strings.Repeat(`\x80`, 9) + `\x8…`},
	} {
		start := time.Now()
		got, w := TruncateWidth(PrepareCell(tc.cell, 40), 40)
		if got != tc.want || w != Width(tc.want) {
			t.Errorf("%s: %q width %d, want %q", name, got, w, tc.want)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("%s: took %v", name, took)
		}
	}
}
