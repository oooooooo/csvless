package layout

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestComposeVoicedKana_DakutenPairs(t *testing.T) {
	cases := map[string]string{
		"ｶﾞ":     "ガ",
		"ｷﾞｸﾞｹﾞ": "ギグゲ",
		"ｺﾞｻﾞｼﾞ": "ゴザジ",
		"ｽﾞｾﾞｿﾞ": "ズゼゾ",
		"ﾀﾞﾁﾞﾂﾞ": "ダヂヅ",
		"ﾃﾞﾄﾞ":   "デド",
		"ﾊﾞﾋﾞﾌﾞ": "バビブ",
		"ﾍﾞﾎﾞ":   "ベボ",
		"ｳﾞ":     "ヴ",
		"ﾜﾞ":     "ヷ",
		"ｦﾞ":     "ヺ",
	}
	for in, want := range cases {
		if got := ComposeVoicedKana(in); got != want {
			t.Errorf("ComposeVoicedKana(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestComposeVoicedKana_HandakutenPairs(t *testing.T) {
	if got := ComposeVoicedKana("ﾊﾟﾋﾟﾌﾟﾍﾟﾎﾟ"); got != "パピプペポ" {
		t.Errorf("ComposeVoicedKana handakuten = %q, want パピプペポ", got)
	}
}

func TestComposeVoicedKana_PreservesDisplayWidth(t *testing.T) {
	// The whole point of the transform: a halfwidth kana + voiced mark
	// pair is 2 cells (1+1) and its precomposed fullwidth form is also 2
	// cells, so composing must never change a cell's display width. Checked
	// over every convertible pair via the real Width used by the grid.
	inputs := []string{
		"ｶﾞｷﾞｸﾞｹﾞｺﾞｻﾞｼﾞｽﾞｾﾞｿﾞﾀﾞﾁﾞﾂﾞﾃﾞﾄﾞﾊﾞﾋﾞﾌﾞﾍﾞﾎﾞｳﾞﾜﾞｦﾞ",
		"ﾊﾟﾋﾟﾌﾟﾍﾟﾎﾟ",
		"ｻｯﾎﾟﾛｼﾁｭｳｵｳｸ", // real KEN_ALL.CSV value
		"ｽｶﾞｻﾄ(ｿﾉﾀ)",
	}
	for _, in := range inputs {
		if got, want := Width(ComposeVoicedKana(in)), Width(in); got != want {
			t.Errorf("Width(ComposeVoicedKana(%q)) = %d, want %d", in, got, want)
		}
	}
}

func TestComposeVoicedKana_LeavesNonPairsAlone(t *testing.T) {
	cases := []string{
		"",
		"hello, world",
		"ｱｲｳｴｵ",     // bare halfwidth kana: ｱ is 1 cell, ア would be 2 — must not convert
		"ガギグゲゴ",     // already fullwidth
		"日本語abc123", // no kana at all
	}
	for _, in := range cases {
		if got := ComposeVoicedKana(in); got != in {
			t.Errorf("ComposeVoicedKana(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestComposeVoicedKana_MixedContent(t *testing.T) {
	// Pairs compose while surrounding text (including bare halfwidth kana)
	// stays put; the pair-less mark turns fullwidth.
	in := "ﾎｯｶｲﾄﾞｳ 060 ｻｯﾎﾟﾛ ｱﾞ"
	want := "ﾎｯｶｲドｳ 060 ｻｯポﾛ ｱ\u309B"
	if got := ComposeVoicedKana(in); got != want {
		t.Errorf("ComposeVoicedKana(%q) = %q, want %q", in, got, want)
	}
}

func TestPrepareCell_ComposesVoicedKana(t *testing.T) {
	// PrepareCell is the display choke point for every grid cell (and the
	// footer's column name); composition has to happen there so width
	// estimation and rendering both see the composed text.
	if got := PrepareCell("ｽｶﾞｻﾄ", 40); got != "ｽガｻﾄ" {
		t.Errorf("PrepareCell = %q, want ｽガｻﾄ", got)
	}
}

// TestComposeVoicedKana_LeftoverMarksBecomeFullwidth covers a halfwidth
// voiced mark with no precomposed kana to join. The renderer (which csvless
// runs at grapheme width) joins the mark to whatever precedes it and counts
// the pair as 1 cell, while terminals draw 2, so "ｱﾞ" left in a cell put
// every later update on its row one cell short. The fullwidth marks
// U+309B/U+309C join nothing and are 2 cells to everyone.
func TestComposeVoicedKana_LeftoverMarksBecomeFullwidth(t *testing.T) {
	cases := map[string]string{
		"ｱﾞ":  "ｱ゛", // ｱﾞ
		"ﾞﾟ":  "゛゜", // ﾞﾟ
		"aﾟ":  "a゜",
		"ｶﾞﾞ": "ガ゛", // ｶﾞﾞ: the second mark is left over
	}
	for in, want := range cases {
		if got := ComposeVoicedKana(in); got != want {
			t.Errorf("ComposeVoicedKana(%q) = %q, want %q", in, got, want)
		}
		got := ComposeVoicedKana(in)
		if w, r := Width(got), ansi.GraphemeWidth.StringWidth(got); w != r {
			t.Errorf("Width(%q) = %d, renderer cell model = %d", got, w, r)
		}
	}
}

func TestComposeVoicedPairs_KeepsEveryWidth(t *testing.T) {
	in := "ﾃﾞｰﾀ ｱﾞ"  // ﾃﾞｰﾀ ｱﾞ
	want := "デｰﾀ ｱﾞ" // デｰﾀ ｱﾞ: the leftover mark stays
	if got := ComposeVoicedPairs(in); got != want {
		t.Errorf("ComposeVoicedPairs(%q) = %q, want %q", in, got, want)
	}
	if got := Width(ComposeVoicedPairs(in)); got != Width(in) {
		t.Errorf("width changed from %d to %d", Width(in), got)
	}
}

// TestWidth_HalfwidthVoicedMarkIsOneCellOnTheGraphemePath covers a string
// that takes Width's grapheme path for another reason (here a VS16 emoji).
// displaywidth joins "ﾃﾞ" into one cluster of 1 cell, so Width("ﾃﾞ☘️") was
// 3 while Width("デ☘️"), what ComposeVoicedPairs makes of it once the frame
// is laid out, is 4: a prompt holding it put the cursor a cell short, and
// a footer naming such a file overflowed the pane by a cell.
func TestWidth_HalfwidthVoicedMarkIsOneCellOnTheGraphemePath(t *testing.T) {
	clover := "☘️"
	for _, s := range []string{
		"ﾃﾞ" + clover,  // ﾃﾞ☘️
		"ﾞ" + clover,   // a mark with nothing before it
		"ﾃﾞﾟ" + clover, // two marks on one kana
		clover + "ﾞ",   // a mark after the emoji itself
		"ｱﾞ" + flagJP,  // ｱﾞ, which does not compose
	} {
		if got, want := Width(s), Width(ComposeVoicedPairs(s)); got != want {
			t.Errorf("Width(%q) = %d, Width(ComposeVoicedPairs) = %d", s, got, want)
		}
		if got, want := Width(s), Width(strings.Replace(s, clover, "xx", 1)); got != want {
			t.Errorf("Width(%q) = %d, want %d (the clover as 2 cells)", s, got, want)
		}
	}
	s := "ﾃﾞ" + clover + "abc"
	if got, w := TruncateWidth(s, 5); got != "ﾃﾞ"+clover+"…" || w != 5 {
		t.Errorf("TruncateWidth(%q, 5) = %q width %d, want %q width 5", s, got, w, "ﾃﾞ"+clover+"…")
	}
	if got := Wrap(s, 2); len(got) != 4 || got[0] != "ﾃﾞ" {
		t.Errorf("Wrap(%q, 2) = %q, want ﾃﾞ alone on the first line of 4", s, got)
	}
}
