package layout

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/testenv"
)

// frontPieces are what the tests of TruncateFront join: plain letters, and
// clusters of several runes that a cut must not fall inside of.
var frontPieces = []string{
	"a", "/", ".", "漢", "が", "か\u3099",
	"\u2618\uFE0F", "\u2764\uFE0F", "1\uFE0F\u20E3", "#\u20E3",
	"a\u0301", "e\u0301\u0323", "\U0001F44D\U0001F3FD",
	"\U0001F468\u200D\U0001F469\u200D\U0001F467", flagJP, "\U0001F1FA\U0001F1F8",
	"कि", "ता", "क्ष", "กำ", "ที่", "\u1100\u1161\u11A8", "각", "שָׁ", "…",
	// Marks after characters they don't join: clusters of their own.
	"\uFFF0\uFE0F", "\u200B\u0301",
}

// checkFront says what is wrong with TruncateFront(s, width), or "": wider
// than width by the renderer's measure, not the end of s, cut inside a
// cluster, or without a cluster there was room for.
func checkFront(s string, width int) string {
	got := TruncateFront(s, width)
	cells := func(s string) int { return ansi.GraphemeWidth.StringWidth(s) }
	if cells(got) > width {
		return "it is wider than that"
	}
	if cells(s) <= width {
		if got != s {
			return "it fits as it is"
		}
		return ""
	}
	if width < cells(ellipsis) {
		if got != frontCutMark {
			return "want the cut mark alone"
		}
		return ""
	}
	var clusters []string
	for g := graphemeWidth.StringGraphemes(s); g.Next(); {
		clusters = append(clusters, g.Value())
	}
	want, room := "", width-cells(ellipsis)
	for _, c := range slices.Backward(clusters) {
		if room -= cells(c); room < 0 {
			break
		}
		want = c + want
	}
	// A mark that starts what is kept would join the ellipsis.
	want = strings.TrimLeft(want, "\uFE0F\u0301")
	if got != ellipsis+want {
		return "want " + ellipsis + want
	}
	return ""
}

// TestTruncateFront_CutsBetweenClusters: the front was cut off by bytes
// before the clusters were found, so the cut could fall inside one. The
// variation selector left of "☘️" joined the ellipsis and made it 2 cells
// (#9).
func TestTruncateFront_CutsBetweenClusters(t *testing.T) { cutsBetweenClusters(t) }

// TestTruncateFront_CutsBetweenClustersWide is the same with the ellipsis 2
// cells wide.
func TestTruncateFront_CutsBetweenClustersWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	cutsBetweenClusters(t)
}

// TestTruncateFront_KeepsHalfwidthVoicedMarks: "ｶﾞ" is one letter in 2
// cells, which was cut to its mark alone.
func TestTruncateFront_KeepsHalfwidthVoicedMarks(t *testing.T) {
	for _, tc := range []struct {
		s     string
		width int
		want  string
	}{
		{"abcｶﾞ.csv", 6, "….csv"},
		{"abcｶﾞ.csv", 7, "…ｶﾞ.csv"},
		{"abcﾊﾟ.csv", 6, "….csv"},
		{"abcﾊﾟﾊﾟ", 4, "…ﾊﾟ"},
	} {
		if got := TruncateFront(tc.s, tc.width); got != tc.want {
			t.Errorf("TruncateFront(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
}

func cutsBetweenClusters(t *testing.T) {
	if got := TruncateFront("\u2618\uFE0Fकिताब", 4); !AmbiguousWide() && got != "…किताब" {
		t.Errorf("TruncateFront(%q, 4) = %q, want %q", "\u2618\uFE0Fकिताब", got, "…किताब")
	}
	for _, width := range []int{-1, 0} {
		if got := TruncateFront("abc", width); got != "" {
			t.Errorf("TruncateFront(\"abc\", %d) = %q, want nothing", width, got)
		}
	}
	check := func(s string) {
		for width := 1; width <= Width(s)+1; width++ {
			if wrong := checkFront(s, width); wrong != "" && !t.Failed() {
				t.Errorf("TruncateFront(%q, %d) = %q: %s", s, width, TruncateFront(s, width), wrong)
			}
		}
	}
	for _, a := range frontPieces {
		for _, b := range frontPieces {
			check(a + b)
			check(a + strings.Repeat(b, 8))
			check(strings.Repeat(a, 8) + b)
		}
	}
	rnd := rand.New(rand.NewPCG(9, 9))
	for range 1500 {
		var s strings.Builder
		for range 1 + rnd.IntN(16) {
			s.WriteString(frontPieces[rnd.IntN(len(frontPieces))])
		}
		check(s.String())
	}
}
