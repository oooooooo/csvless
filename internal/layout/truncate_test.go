package layout

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/testenv"
)

func TestTruncateWidth_MatchesTruncateAndWidth(t *testing.T) {
	cases := []struct {
		s     string
		width int
	}{
		{"hello", 10},
		{"hello", 5},
		{"helloworld", 5},
		{"日本語のテスト", 5},
		{"hello", 1},
		{"hello", 0},
		{"", 5},
	}
	for _, c := range cases {
		wantStr := Truncate(c.s, c.width)
		wantWidth := Width(wantStr)
		gotStr, gotWidth := TruncateWidth(c.s, c.width)
		if gotStr != wantStr {
			t.Errorf("TruncateWidth(%q, %d) str = %q, want %q", c.s, c.width, gotStr, wantStr)
		}
		if gotWidth != wantWidth {
			t.Errorf("TruncateWidth(%q, %d) width = %d, want %d", c.s, c.width, gotWidth, wantWidth)
		}
	}
}

func TestTruncate_FitsAlready(t *testing.T) {
	got := Truncate("hello", 10)
	if got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestTruncate_ExactFit(t *testing.T) {
	got := Truncate("hello", 5)
	if got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestTruncate_CutsAndAddsEllipsis(t *testing.T) {
	got := Truncate("helloworld", 5)
	if Width(got) > 5 {
		t.Errorf("Truncate result %q has width %d, want <= 5", got, Width(got))
	}
	if got != "hell…" {
		t.Errorf("got %q, want %q", got, "hell…")
	}
}

func TestTruncate_CJKDoubleWidth(t *testing.T) {
	// Each of these runs is 2 cells wide; make sure we never cut a wide
	// rune in half and never exceed the requested width.
	got := Truncate("日本語のテスト", 5)
	if Width(got) > 5 {
		t.Errorf("Truncate result %q has width %d, want <= 5", got, Width(got))
	}
}

func TestTruncate_WidthTooSmallForEllipsis(t *testing.T) {
	// width=1 leaves no room for a real character alongside the ellipsis;
	// degrade gracefully instead of panicking or overflowing.
	got := Truncate("hello", 1)
	if Width(got) > 1 {
		t.Errorf("Truncate result %q has width %d, want <= 1", got, Width(got))
	}
}

func TestTruncate_WidthZero(t *testing.T) {
	got := Truncate("hello", 0)
	if got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestTruncate_EmptyString(t *testing.T) {
	got := Truncate("", 5)
	if got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestTruncateFront_FitsAlready(t *testing.T) {
	got := TruncateFront("hello", 10)
	if got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestTruncateFront_ExactFit(t *testing.T) {
	got := TruncateFront("hello", 5)
	if got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestTruncateFront_CutsFromFrontKeepsTail(t *testing.T) {
	got := TruncateFront("helloworld", 5)
	if Width(got) > 5 {
		t.Errorf("TruncateFront result %q has width %d, want <= 5", got, Width(got))
	}
	if got != "…orld" {
		t.Errorf("got %q, want %q", got, "…orld")
	}
}

func TestTruncateFront_PathKeepsFileName(t *testing.T) {
	got := TruncateFront("/very/deep/path/to/sales.csv", 15)
	if Width(got) > 15 {
		t.Errorf("TruncateFront result %q has width %d, want <= 15", got, Width(got))
	}
	if !strings.HasSuffix(got, "sales.csv") {
		t.Errorf("got %q, want it to end in %q (the identifying part of the path)", got, "sales.csv")
	}
	if !strings.HasPrefix(got, "…") {
		t.Errorf("got %q, want a leading ellipsis marking the cut", got)
	}
}

func TestTruncateFront_CJKDoubleWidth(t *testing.T) {
	// Each of these runs is 2 cells wide; make sure we never cut a wide
	// rune in half and never exceed the requested width.
	got := TruncateFront("日本語のテスト", 5)
	if Width(got) > 5 {
		t.Errorf("TruncateFront result %q has width %d, want <= 5", got, Width(got))
	}
}

func TestTruncateFront_WidthTooSmallForEllipsis(t *testing.T) {
	got := TruncateFront("hello", 1)
	if Width(got) > 1 {
		t.Errorf("TruncateFront result %q has width %d, want <= 1", got, Width(got))
	}
}

func TestTruncateFront_WidthZero(t *testing.T) {
	got := TruncateFront("hello", 0)
	if got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestTruncateFront_EmptyString(t *testing.T) {
	got := TruncateFront("", 5)
	if got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestTruncateFront_HugeCellStaysFast(t *testing.T) {
	huge := strings.Repeat("日本語のテスト、", 100000) // ~800,000 bytes, all non-ASCII
	start := time.Now()
	got := TruncateFront(huge, 20)
	elapsed := time.Since(start)

	if Width(got) > 20 {
		t.Errorf("TruncateFront result has width %d, want <= 20", Width(got))
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("TruncateFront on an 800KB cell took %v, want it bounded by width, not length", elapsed)
	}
}

func TestTruncate_HugeCellStaysFast(t *testing.T) {
	// A real CSV in the wild (this project's own sample data) can have a
	// single quoted field hundreds of KB long. Truncate must stay
	// proportional to width, not to len(s): go-runewidth's StringWidth
	// does full grapheme-cluster segmentation once any non-ASCII byte
	// appears, so calling it on the raw huge string first would make
	// rendering a single screen take seconds.
	huge := strings.Repeat("日本語のテスト、", 100000) // ~800,000 bytes, all non-ASCII
	start := time.Now()
	got := Truncate(huge, 20)
	elapsed := time.Since(start)

	if Width(got) > 20 {
		t.Errorf("Truncate result has width %d, want <= 20", Width(got))
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("Truncate on an 800KB cell took %v, want it bounded by width, not length", elapsed)
	}
}

func TestWrap_FitsAlready_SingleLine(t *testing.T) {
	got := Wrap("hello", 10)
	want := []string{"hello"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestWrap_BreaksAtWidth(t *testing.T) {
	got := Wrap("abcdefgh", 3)
	want := []string{"abc", "def", "gh"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestWrap_PreservesExistingNewlinesAsParagraphBreaks(t *testing.T) {
	got := Wrap("ab\ncd", 10)
	want := []string{"ab", "cd"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestWrap_EmptyLinesPreserved(t *testing.T) {
	got := Wrap("a\n\nb", 10)
	want := []string{"a", "", "b"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestWrap_NeverDropsARune(t *testing.T) {
	s := "日本語のテストabc123あいうえお"
	lines := Wrap(s, 4)
	rebuilt := strings.Join(lines, "")
	if rebuilt != s {
		t.Errorf("Wrap dropped content: got %q, want %q", rebuilt, s)
	}
	for _, l := range lines {
		if Width(l) > 4 {
			t.Errorf("line %q has width %d, want <= 4", l, Width(l))
		}
	}
}

func TestWrap_EmptyString(t *testing.T) {
	got := Wrap("", 10)
	if len(got) != 1 || got[0] != "" {
		t.Errorf("got %q, want [\"\"]", got)
	}
}

func TestWrap_HugeCellStaysFast(t *testing.T) {
	huge := strings.Repeat("日本語のテスト、", 100000) // ~800,000 bytes, all non-ASCII
	start := time.Now()
	lines := Wrap(huge, 80)
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Errorf("Wrap on an 800KB cell took %v, want it near-linear in length", elapsed)
	}
	var rebuilt strings.Builder
	for _, l := range lines {
		rebuilt.WriteString(l)
	}
	if rebuilt.String() != huge {
		t.Errorf("Wrap on huge input dropped or altered content")
	}
}

func TestWidthCapped_HugeCellStaysFast(t *testing.T) {
	huge := strings.Repeat("日本語のテスト、", 100000)
	start := time.Now()
	got := WidthCapped(huge, 20)
	elapsed := time.Since(start)

	if got != 20 {
		t.Errorf("WidthCapped = %d, want 20 (saturated)", got)
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("WidthCapped on an 800KB cell took %v, want it bounded by cap, not length", elapsed)
	}
}

func TestWidthCapped_ShorterThanCap(t *testing.T) {
	got := WidthCapped("hi", 20)
	if got != 2 {
		t.Errorf("got %d, want 2", got)
	}
}

func TestWidthCapped_ZeroCap(t *testing.T) {
	got := WidthCapped("hello", 0)
	if got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}

// skinToneThumbsUp is U+1F44D (thumbs up) + U+1F3FD (medium skin tone
// modifier): one glyph, 2 cells wide on a real terminal. Summing each
// rune's width on its own (4) instead of measuring the pair as one glyph
// (2) was reported as visibly misaligning columns downstream of a cell
// like this.
const skinToneThumbsUp = "\U0001F44D\U0001F3FD"

// zwjFamily is four person emoji joined by U+200D (ZWJ) into a single
// family glyph, 2 cells wide on a real terminal — not the 8 cells naively
// summing each person's width would give.
const zwjFamily = "\U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466"

// flagJP is a regional-indicator pair (a flag emoji): one glyph, 2 cells
// wide on a real terminal.
const flagJP = "\U0001F1EF\U0001F1F5"

func TestWidth_SkinToneEmojiIsOneGlyphWide(t *testing.T) {
	if got := Width(skinToneThumbsUp); got != 2 {
		t.Errorf("Width(%q) = %d, want 2", skinToneThumbsUp, got)
	}
}

func TestWidth_ZWJFamilyEmojiIsOneGlyphWide(t *testing.T) {
	if got := Width(zwjFamily); got != 2 {
		t.Errorf("Width(%q) = %d, want 2", zwjFamily, got)
	}
}

func TestWidth_FlagEmojiIsOneGlyphWide(t *testing.T) {
	if got := Width(flagJP); got != 2 {
		t.Errorf("Width(%q) = %d, want 2", flagJP, got)
	}
}

func TestWidth_PlainCJKUnaffectedByClusterCheck(t *testing.T) {
	if got := Width("日本語のテスト"); got != 14 {
		t.Errorf("Width(%q) = %d, want 14", "日本語のテスト", got)
	}
}

func TestTruncateWidth_ClusterEmojiFitsWithoutCutting(t *testing.T) {
	s := "a" + skinToneThumbsUp + "b"
	gotStr, gotWidth := TruncateWidth(s, 10)
	if gotStr != s {
		t.Errorf("TruncateWidth(%q, 10) str = %q, want unchanged", s, gotStr)
	}
	if gotWidth != 4 {
		t.Errorf("TruncateWidth(%q, 10) width = %d, want 4", s, gotWidth)
	}
}

func TestTruncateWidth_ClusterEmojiCutWholeNotSplit(t *testing.T) {
	// Width 2 leaves room for "a" + ellipsis (budget 1 after the ellipsis's
	// own cell) but not for the 2-cell-wide zwjFamily glyph too: it must be
	// dropped whole. Truncating rune-by-rune instead (the pre-fix
	// behavior) would keep including zero-width ZWJ runes past the first
	// overflowing person, splitting the cluster into an orphaned
	// "a👨‍👩‍" rather than cutting before it starts.
	s := "a" + zwjFamily
	got := Truncate(s, 2)
	if Width(got) > 2 {
		t.Errorf("Truncate(%q, 2) = %q has width %d, want <= 2", s, got, Width(got))
	}
	if got != "a…" {
		t.Errorf("Truncate(%q, 2) = %q, want %q", s, got, "a…")
	}
}

// vs16Emoji are emoji whose base character defaults to text presentation
// (1 cell) and that U+FE0F (VARIATION SELECTOR-16) turns into an emoji
// glyph. Terminals that measure graphemes (herdr, Windows Terminal) draw
// each one 2 cells wide, but csvless summed per-rune widths (1 + 0) and
// counted 1: every row of testdata/jp-emoji.csv holding a "☘️" or "🗺️" in
// a column before the last one rendered that row's later columns one cell
// to the right of every other row's.
var vs16Emoji = []string{"\u2618\uFE0F", "\U0001F5FA\uFE0F", "\u2764\uFE0F", "1\uFE0F\u20E3"}

func TestWidth_VS16EmojiIsTwoCellsWide(t *testing.T) {
	for _, s := range vs16Emoji {
		if got := Width(s); got != 2 {
			t.Errorf("Width(%q) = %d, want 2", s, got)
		}
		if got := WidthCapped("a"+s, 10); got != 3 {
			t.Errorf("WidthCapped(%q, 10) = %d, want 3", "a"+s, got)
		}
	}
}

// TestWidth_AgreesWithRendererCellModel pins Width to the width model the
// renderer lays cells out with (ansi.GraphemeWidth, the default of the patched copy in
// third_party/ultraviolet). Any
// disagreement pads a cell for one width while the renderer places it at
// another, which shifts every later column of that row.
func TestWidth_AgreesWithRendererCellModel(t *testing.T) {
	cases := []string{
		"abc", "日本語のテスト", "ｱｲｳ", "\U0001F690", "\u26EA", "\u2618",
		skinToneThumbsUp, zwjFamily, flagJP, "#\uFE0F\u20E3", "a\u0301",
		"x\U0001F690y\u2618\uFE0Fz" + flagJP + "漢",
	}
	cases = append(cases, vs16Emoji...)
	for _, s := range cases {
		if got, want := Width(s), ansi.GraphemeWidth.StringWidth(s); got != want {
			t.Errorf("Width(%q) = %d, renderer cell model = %d", s, got, want)
		}
	}
}

func TestTruncateWidth_VS16EmojiCountsTwoAndIsCutWhole(t *testing.T) {
	clover := vs16Emoji[0]
	if got, w := TruncateWidth("a"+clover+"b", 10); got != "a"+clover+"b" || w != 4 {
		t.Errorf("TruncateWidth fits: got %q width %d, want unchanged width 4", got, w)
	}
	// Budget 3 after the ellipsis: "ab" (2) + the 2-cell clover would be 4.
	got, w := TruncateWidth("ab"+clover+"cd", 4)
	if got != "ab…" || w != 3 {
		t.Errorf("TruncateWidth(%q, 4) = %q width %d, want %q width 3", "ab"+clover+"cd", got, w, "ab…")
	}
}

func TestTruncateFront_VS16EmojiCountsTwoAndIsKeptWhole(t *testing.T) {
	clover := vs16Emoji[0]
	if got := TruncateFront("abc"+clover, 3); got != "…"+clover {
		t.Errorf("TruncateFront = %q, want %q", got, "…"+clover)
	}
	// Width 2 leaves 1 cell after the ellipsis: too little for the clover,
	// and a bare U+FE0F must not be kept on its own.
	if got := TruncateFront("abc"+clover, 2); got != "…" {
		t.Errorf("TruncateFront = %q, want %q", got, "…")
	}
}

func TestWrap_VS16EmojiCountsTwoAndStaysWhole(t *testing.T) {
	clover := vs16Emoji[0]
	got := Wrap("a"+clover+clover, 3)
	want := []string{"a" + clover, clover}
	if !slices.Equal(got, want) {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
	for _, line := range got {
		if Width(line) > 3 {
			t.Errorf("Wrap line %q is %d cells wide, want <= 3", line, Width(line))
		}
	}
}

// TestAmbiguousWidth_FollowsRendererNotLocale pins East Asian Ambiguous
// characters ("…", "▲") to the width the renderer lays cells out with.
// go-runewidth reads LANG in its own init and, under ja_JP.UTF-8, counted
// them as 2 cells, while the renderer (charmbracelet/x/ansi) and the
// terminals in use (tmux, herdr) count 1 unless RUNEWIDTH_EASTASIAN is set.
// Every truncated cell ends in "…", so under a Japanese locale each
// truncated row came out one cell short and its later columns drew one cell
// left of the rows that fit untruncated (testdata/jp-emoji.csv's address
// column). csvless now measures with the renderer's own library, which
// doesn't read LANG.
func TestAmbiguousWidth_FollowsRendererNotLocale(t *testing.T) {
	t.Cleanup(func() { configureAmbiguousWidth(os.Getenv("RUNEWIDTH_EASTASIAN")) })
	for _, tc := range []struct {
		env  string
		want int
	}{{"", 1}, {"0", 1}, {"1", 2}, {"true", 2}} {
		configureAmbiguousWidth(tc.env)
		for _, s := range []string{"…", "▲"} {
			if got := Width(s); got != tc.want {
				t.Errorf("RUNEWIDTH_EASTASIAN=%q: Width(%q) = %d, want %d", tc.env, s, got, tc.want)
			}
			// The cluster path must agree with the per-rune path.
			if got := Width(s + "\u2618\uFE0F"); got != tc.want+2 {
				t.Errorf("RUNEWIDTH_EASTASIAN=%q: Width(%q) = %d, want %d", tc.env, s+"\u2618\uFE0F", got, tc.want+2)
			}
		}
		// U+FFFD is East Asian Ambiguous but always 1 cell to the
		// renderer.
		if got := Width("a\uFFFDb"); got != 3 {
			t.Errorf("RUNEWIDTH_EASTASIAN=%q: Width(%q) = %d, want 3", tc.env, "a\uFFFDb", got)
		}
		// The ellipsis's own width decides how much of the cell is kept.
		want := "abcdef"[:4-tc.want] + "…"
		if got, w := TruncateWidth("abcdef", 4); got != want || w != 4 {
			t.Errorf("RUNEWIDTH_EASTASIAN=%q: TruncateWidth = %q width %d, want %q width 4", tc.env, got, w, want)
		}
	}
}

// TestTruncateFront_FlagPairsStayPairedAfterTheBoundedSuffix covers a
// suffix that safeSuffix starts in the middle of a flag. Regional
// indicators pair up from the start of their run, so measuring the suffix
// on its own paired every later indicator with the wrong partner, and
// "🇯🇵🇺🇸🇬🇧" kept the stray "🇧" instead of "🇬🇧".
func TestTruncateFront_FlagPairsStayPairedAfterTheBoundedSuffix(t *testing.T) {
	gb := "\U0001F1EC\U0001F1E7"
	s := flagJP + "\U0001F1FA\U0001F1F8" + gb
	if got := TruncateFront(s, 4); got != "…"+gb {
		t.Errorf("TruncateFront(%q, 4) = %q, want %q", s, got, "…"+gb)
	}
	// Long enough that safeSuffix cuts it, at every parity of the cut.
	long := strings.Repeat(flagJP, 50) + strings.Repeat(gb, 3)
	for width := 3; width < 12; width++ {
		got := TruncateFront(long, width)
		if w := Width(got); w > width {
			t.Errorf("TruncateFront(..., %d) = %q is %d cells wide", width, got, w)
		}
		kept := strings.TrimPrefix(got, "…")
		dropped := long[:len(long)-len(kept)]
		if !strings.HasSuffix(long, kept) || utf8.RuneCountInString(dropped)%2 != 0 {
			t.Errorf("TruncateFront(..., %d) = %q split a flag", width, got)
		}
	}
}

// TestTruncateWidth_KeycapAndFlagAreCutWhole covers clusters that cutting
// rune by rune would split: "1️⃣" kept without its VS16 and keycap mark, or
// a flag kept as one regional indicator.
func TestTruncateWidth_KeycapAndFlagAreCutWhole(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"ab1️⃣cd", "ab…"},
		{"ab" + flagJP + "cd", "ab…"},
		{"a" + flagJP + "cd", "a" + flagJP + "…"},
	} {
		if got, _ := TruncateWidth(tc.in, 4); got != tc.want {
			t.Errorf("TruncateWidth(%q, 4) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestWidth_EveryRuneAgreesWithRendererCellModel walks every printable or
// joining rune between two ASCII letters. Once the renderer laid cells out
// at grapheme width, every rune that joins its neighbor into one grapheme
// (combining and spacing marks in Hebrew, Arabic and Indic scripts, Hangul
// vowel and final jamo, prepended format characters) had to be measured per
// grapheme too: summed per rune, "किताब" was 5 cells to csvless and 3 to
// the renderer, which shifted the rest of its row by 2.
//
// halfwidthVoicedMarks are the one exception. The renderer joins "ﾞ" to the
// kana before it and counts "ｶﾞ" as 1 cell, but terminals give each
// halfwidth character a cell of its own and draw it in 2, which Width
// keeps. The renderer never sees one: ComposeVoicedKana, applied to every
// displayed cell, turns each into a fullwidth kana or a fullwidth mark.
func TestWidth_EveryRuneAgreesWithRendererCellModel(t *testing.T) {
	everyRuneAgreesWithRenderer(t)
	for _, s := range []string{"किताब", "กำ", "각", "שָׁלוֹם"} {
		if got, want := Width(s), ansi.GraphemeWidth.StringWidth(s); got != want {
			t.Errorf("Width(%q) = %d, renderer cell model = %d", s, got, want)
		}
	}
}

// TestWidth_EveryRuneAgreesWithRendererCellModelWhenAmbiguousIsWide is
// the same check under RUNEWIDTH_EASTASIAN=1, where the renderer counts
// every East Asian Ambiguous character as 2 cells: Latin letters such as
// "Æ" and "ü" among them, as WezTerm and VTE draw them in that mode.
func TestWidth_EveryRuneAgreesWithRendererCellModelWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	everyRuneAgreesWithRenderer(t)
	for _, c := range []struct {
		s    string
		want int
	}{{"Æ", 2}, {"ü", 2}, {"München", 8}, {"±", 2}, {"…", 2}, {"ä", 1}} {
		if got, renderer := Width(c.s), ansi.GraphemeWidth.StringWidth(c.s); got != c.want || renderer != c.want {
			t.Errorf("Width(%q) = %d, renderer cell model = %d, want %d", c.s, got, renderer, c.want)
		}
	}
}

// everyRuneAgreesWithRenderer checks Width against the renderer's cell
// model for every rune between two letters, alone and doubled: every rune
// a valid UTF-8 cell can hold but controls, the ones Go's Unicode tables
// don't assign yet included, since a library with newer tables (as
// go-runewidth v0.0.32's Unicode 18) measures those differently.
func everyRuneAgreesWithRenderer(t *testing.T) {
	t.Helper()
	halfwidthVoicedMarks := map[rune]bool{0xFF9E: true, 0xFF9F: true}
	bad := 0
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if unicode.IsControl(r) || r >= 0xD800 && r <= 0xDFFF || halfwidthVoicedMarks[r] {
			continue
		}
		// Doubled too: two Hangul initial jamo, neither of them a mark,
		// still join into one cluster.
		for _, s := range []string{"a" + string(r) + "b", "a" + string(r) + string(r) + "b"} {
			if got, want := Width(s), ansi.GraphemeWidth.StringWidth(s); got != want {
				if bad++; bad <= 20 {
					t.Errorf("Width(%q) (U+%04X) = %d, renderer cell model = %d", s, r, got, want)
				}
			}
		}
	}
	if bad > 20 {
		t.Errorf("... %d runes disagree in all", bad)
	}
}

// TestTruncate_NeverWiderThanTheSlotWhenAmbiguousIsWide covers a 1-cell
// slot under RUNEWIDTH_EASTASIAN=1, where the ellipsis is 2 cells: every
// truncation still emitted it, so the slot came out 2 cells wide and pushed
// the rest of the line (a narrow sorted column, the footer) one cell right.
// A cut that leaves room for nothing else is marked with an ASCII ">"
// instead, or "<" when the front is cut, as neovim marks truncated text.
// An earlier "." read as the current directory when the footer cut a file
// name down to it.
func TestTruncate_NeverWiderThanTheSlotWhenAmbiguousIsWide(t *testing.T) {
	t.Cleanup(func() { configureAmbiguousWidth(os.Getenv("RUNEWIDTH_EASTASIAN")) })
	configureAmbiguousWidth("1")
	if !AmbiguousWide() {
		t.Fatal("AmbiguousWide() = false after RUNEWIDTH_EASTASIAN=1")
	}
	for _, tc := range []struct {
		s     string
		width int
		want  string
	}{
		{"hello", 1, ">"},
		{"hello", 2, "…"},
		{"hello", 3, "h…"},
		{"a", 1, "a"},
		{"☘️ab", 1, ">"}, // the grapheme path
		{"☘️ab", 2, "…"},
		// Latin letters that are East Asian Ambiguous are 2 cells too.
		{"Æ", 1, ">"},
		{"Æüa", 4, "Æ…"},
	} {
		got, w := TruncateWidth(tc.s, tc.width)
		if got != tc.want || w != Width(got) {
			t.Errorf("TruncateWidth(%q, %d) = %q width %d, want %q width %d", tc.s, tc.width, got, w, tc.want, Width(tc.want))
		}
		if got := Truncate(tc.s, tc.width); got != tc.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
	for _, tc := range []struct {
		s     string
		width int
		want  string
	}{
		{"hello", 1, "<"},
		{"hello", 2, "…"},
		{"hello", 3, "…o"},
		{"ab☘️", 1, "<"}, // the grapheme path
		{"Æ", 1, "<"},
		{"aüÆ", 4, "…Æ"},
	} {
		if got := TruncateFront(tc.s, tc.width); got != tc.want {
			t.Errorf("TruncateFront(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
	if got := Wrap("ÆüÆ", 4); !slices.Equal(got, []string{"Æü", "Æ"}) {
		t.Errorf("Wrap(%q, 4) = %q, want [\"Æü\" \"Æ\"]", "ÆüÆ", got)
	}
}

// TestAmbiguousWide_IsNarrowByDefault pins the narrow default the rest of
// this package's tests are written for (see TestMain).
func TestAmbiguousWide_IsNarrowByDefault(t *testing.T) {
	if AmbiguousWide() {
		t.Error("AmbiguousWide() = true without RUNEWIDTH_EASTASIAN")
	}
}
