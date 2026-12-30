package layout

import (
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

const ellipsis = "…"

// OnlyCutMark reports whether s, a result of Truncate or TruncateFront for
// a string that did not fit, kept none of the original characters: just
// the ellipsis, or a cut mark in a slot too narrow for the ellipsis.
func OnlyCutMark(s string) bool {
	return s == ellipsis || s == cutMark || s == frontCutMark
}

// cutMark and frontCutMark mark a cut at the end or the front in a slot
// too narrow for the ellipsis, which happens only when the ellipsis is 2
// cells (see AmbiguousWide) and the slot is 1: emitting the ellipsis
// anyway would overflow the slot and shift the rest of the line, and
// dropping the mark would make a cut cell look whole. They are the
// characters neovim marks truncated text with; "." read as the current
// directory when the footer cut a file name down to it.
const (
	cutMark      = ">"
	frontCutMark = "<"
)

// ellipsisWidth is Width(ellipsis), kept by configureAmbiguousWidth since
// the ellipsis is East Asian Ambiguous; every truncation needs it.
var ellipsisWidth int

// ambiguousWide is whether East Asian Ambiguous characters count as 2
// cells, as configureAmbiguousWidth decided at startup.
var ambiguousWide bool

// AmbiguousWide reports whether East Asian Ambiguous characters ("…",
// box drawing such as "─", "▲") count as 2 cells, which they do when
// RUNEWIDTH_EASTASIAN is true. Callers that draw such glyphs into slots
// sized for 1 cell pick ASCII stand-ins instead.
func AmbiguousWide() bool {
	return ambiguousWide
}

// clusterByteMargin is extra cell-equivalent headroom folded into
// TruncateWidth's safePrefix bound, so that a rune that joins the ones near
// the cut point (see hasClusterRune) is seen. A small fixed constant, not
// proportional to width, so it stays cheap regardless of how huge the input
// cell is.
const clusterByteMargin = 16

// init settles the width of East Asian Ambiguous characters and builds
// bmpWidths for it (see configureAmbiguousWidth).
func init() {
	configureAmbiguousWidth(os.Getenv("RUNEWIDTH_EASTASIAN"))
}

// runeWidth is the hot-path width lookup, run for the runes of every
// visible cell on every render (widthScan counts printable ASCII itself).
// It is the renderer's own measure of a rune (displaywidth, see
// graphemeWidth), so a cell padded here lines up there; go-runewidth's
// tables are a Unicode version ahead of it and
// differ from it for the East Asian Ambiguous Latin letters ("Æ", "ü"),
// which it counts as 1 cell since v0.0.32 (its PR #116) where the
// renderer, WezTerm and VTE draw 2 when ambiguous characters are wide.
// A BMP rune, which nearly every rune of CJK text is, comes from
// bmpWidths: displaywidth's own lookup costs almost twice as much.
func runeWidth(r rune) int {
	if uint32(r) < uint32(len(bmpWidths)) {
		return int(bmpWidths[r])
	}
	return graphemeWidth.Rune(r)
}

// bmpWidths is graphemeWidth.Rune of every BMP rune, filled by
// configureAmbiguousWidth.
var bmpWidths [0x10000]uint8

// Width returns the terminal display width of s, accounting for
// double-width CJK/fullwidth characters and emoji (csview's CJK support was
// one of the things worth borrowing from the competitive review).
//
// It sums each rune's width individually rather than measuring grapheme
// clusters — the correct way to handle multi-codepoint sequences like
// ZWJ-joined or skin-toned emoji — because clustering has a real
// cost: profiling this viewer under real CJK-heavy data showed grapheme
// segmentation alone accounting for roughly a third of total render time,
// on top of the underlying per-rune width lookups. Business CSV data is
// not emoji-sequence-heavy, so this viewer accepts that cost only when
// hasClusterRune finds a rune that actually needs it, rather than paying
// it for every cell. It scans the whole string, so callers that only care
// whether s exceeds some small cap (column widths in this viewer are
// always capped) should use WidthCapped instead: a single CSV cell can be
// hundreds of KB long (this project's own real-world sample data has one).
func Width(s string) int {
	w, needsGraphemes := widthScan(s)
	if needsGraphemes {
		return clustersWidth(s)
	}
	return w
}

// clustersWidth is Width's grapheme path: the sum of clusterWidth over s.
func clustersWidth(s string) int {
	w := 0
	for g := graphemeWidth.StringGraphemes(s); g.Next(); {
		w += clusterWidth(g.Value(), g.Width())
	}
	return w
}

// clusterWidth corrects displaywidth's width w of the grapheme cluster g
// for halfwidth voiced marks (ﾞ, ﾟ). Unicode joins them to the character
// before them and displaywidth counts the cluster at that character's
// width, but terminals give each mark a cell of its own, which is also
// what the per-rune path counts and what ComposeVoicedPairs preserves: "ﾃﾞ"
// is 2 cells, like the "デ" it composes into.
func clusterWidth(g string, w int) int {
	if !strings.Contains(g, "\uFF9E") && !strings.Contains(g, "\uFF9F") {
		return w
	}
	n := strings.Count(g, "\uFF9E") + strings.Count(g, "\uFF9F")
	// A cluster that starts with a mark has already counted that one.
	if strings.HasPrefix(g, "\uFF9E") || strings.HasPrefix(g, "\uFF9F") {
		n--
	}
	return w + n
}

// graphemeWidth measures the strings hasClusterRune flags, one grapheme
// cluster at a time. It is the same measurement as ansi.GraphemeWidth, the
// cell model the renderer (ultraviolet) lays a frame out with,
// so a cell padded to a column width here occupies exactly that many cells
// there. go-runewidth's own StringWidth is not: it measures a flag or a
// VS16 emoji as 1 cell where terminals draw 2. Its ambiguous-width setting
// is configureAmbiguousWidth's.
var graphemeWidth displaywidth.Options

// widthScan is Width's rune-summing loop, split out so TruncateWidth can
// get both the summed width and the cluster-rune flag from a single pass
// instead of scanning s twice (once via Width, once via a separate
// strings.ContainsFunc(s, hasClusterRune) call) — that double scan showed
// up as a measurable regression on huge cells under benchmarking.
//
// Counts printable ASCII here rather than calling runeWidth(r)
// unconditionally: hasClusterRune's trigger runes (ZWJ,
// skin-tone modifiers) are both non-ASCII, so an ASCII rune can never need
// it, and skipping the check entirely (not just the width lookup)
// measurably mattered for the dominant case in this project's own data
// (plain-ASCII/CJK CSV content, no clusters at all).
func widthScan(s string) (w int, needsGraphemes bool) {
	for _, r := range s {
		if r >= 0x20 && r < 0x7F {
			w++
			continue
		}
		if hasClusterRune(r) {
			needsGraphemes = true
		}
		w += runeWidth(r)
	}
	return w, needsGraphemes
}

// hasClusterRune reports whether r can only be measured together with its
// neighbors, as one grapheme cluster. Summing per rune is what most cells
// get (see Width), and it must give the same width the renderer's cell
// model (ansi.GraphemeWidth) gives, or a padded cell lands short or long
// and shifts the rest of its row. It does not for:
//
//   - a ZWJ (U+200D), which joins the emoji around it into one glyph, and a
//     skin-tone modifier (U+1F3FB-U+1F3FF), which recolors the emoji
//     before it: per rune, "👍🏽" was 4 cells instead of 2;
//   - VS16 (U+FE0F), which widens a 1-cell base such as "☘" into a 2-cell
//     emoji while measuring 0 itself;
//   - regional indicators, whose pairs (flags) must not be cut apart;
//   - marks and format characters that join a neighboring letter: their
//     own width (Hebrew points, Indic vowel signs) is often a cell, so
//     "किताब" sums to 5 cells rune by rune where the renderer counts 3;
//   - Hangul jamo, which join each other into one syllable (even two
//     initial jamo in a row);
//   - the letters that join a neighbor without being marks: Thai and Lao
//     SARA AM and prepended letters such as Malayalam DOT REPH
//     (joinsAsLetter).
//
// TestWidth_EveryRuneAgreesWithRendererCellModel checks every rune, so a
// Unicode upgrade that adds to these sets fails it.
//
// It runs for every non-ASCII rune of every visible cell, so the scripts
// that (almost) never join (Latin-1, kana, CJK ideographs, precomposed
// Hangul) return before the category lookup, kana and CJK after a single
// range check.
func hasClusterRune(r rune) bool {
	// Small enough to inline into widthScan's loop: Latin-1, hiragana,
	// katakana and CJK ideographs, which is nearly every rune of Japanese
	// text, never reach the call below.
	if r < 0x0300 || uint32(r)-0x3040 <= 0x9FFF-0x3040 && uint32(r)-0x3099 > 1 {
		return false
	}
	return hasClusterRuneSlow(r)
}

func hasClusterRuneSlow(r rune) bool {
	switch {
	case r >= 0x3000 && r <= 0x9FFF:
		// Kana and CJK ideographs, with the only marks of the range: the
		// ideographic tone marks and the combining kana voiced marks.
		return r >= 0x302A && r <= 0x302F || r == 0x3099 || r == 0x309A
	case r >= 0xAC00 && r <= 0xD7A3, r >= 0xFF01 && r <= 0xFFEF,
		r >= 0x2010 && r <= 0x2027:
		// Precomposed Hangul, fullwidth and halfwidth forms, and general
		// punctuation such as "…". 0xFF9E/0xFF9F, the halfwidth voiced
		// marks, are deliberately in here: see halfwidthVoicedMarks in
		// the tests.
		return false
	case r == 0x200D,
		r >= 0x1F1E6 && r <= 0x1F1FF, r >= 0x1F3FB && r <= 0x1F3FF,
		r >= 0x1100 && r <= 0x11FF, r >= 0xA960 && r <= 0xA97F,
		r >= 0xD7B0 && r <= 0xD7FF:
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me, unicode.Cf) || joinsAsLetter(r)
}

// joinsAsLetter lists the runes outside the mark and format categories that
// Unicode's grapheme rules still join to a neighbor (Prepend and
// SpacingMark letters).
func joinsAsLetter(r rune) bool {
	switch r {
	case 0x0D4E, 0x0E33, 0x0EB3,
		0x111C2, 0x111C3, 0x113D1, 0x1193F, 0x11941, 0x11D46, 0x11F02:
		return true
	}
	return r >= 0x11A84 && r <= 0x11A89 ||
		r == 0x16D63 || r >= 0x16D67 && r <= 0x16D6A // Kirat Rai vowel signs
}

// WidthCapped returns the display width of s, capped at maxWidth. Unlike
// Width, it never inspects more than a small, cap-proportional prefix of s,
// so it stays fast regardless of how long s actually is.
func WidthCapped(s string, maxWidth int) int {
	if maxWidth <= 0 {
		return 0
	}
	prefix := safePrefix(s, maxWidth+1)
	w, needsGraphemes := widthScan(prefix)
	if needsGraphemes || w < maxWidth && len(prefix) < len(s) {
		fits := false
		if _, w, fits = clustersWithin(s, maxWidth, maxWidth); !fits {
			return maxWidth
		}
	}
	return min(w, maxWidth)
}

// BytesPerCell is how many bytes of text are read for each display cell to
// be filled, where several code points share one: enough for the longest
// emoji (a kiss of two people with skin tones, 35 bytes in 2 cells) and for
// the stacked letters of Indic scripts. Beyond it, as in a letter with a
// thousand accents, a cell is cut early, with the ellipsis.
const BytesPerCell = 32

// clustersWithin measures s a grapheme cluster at a time, as far as it
// takes to tell whether it fits in width cells, as ansi.Truncate and
// displaywidth.TruncateString do. If it fits, w is its width. If not, s[:end]
// is the clusters that fit in budget cells, and w their width.
//
// It reads twice the bytes PrepareCell keeps, so a prepared cell is always
// measured to its end.
func clustersWithin(s string, width, budget int) (end, w int, fits bool) {
	whole := len(s)
	s = cutBytes(s, 2*BytesPerCell*(max(width, 64)+1))
	pos, total := 0, 0
	for g := graphemeWidth.StringGraphemes(s); g.Next(); {
		pos += len(g.Value())
		if pos == len(s) && pos < whole {
			return end, w, false // the cluster may go on past the cut
		}
		total += clusterWidth(g.Value(), g.Width())
		if total > width {
			return end, w, false
		}
		if total <= budget {
			end, w = pos, total
		}
	}
	return pos, total, true
}

// Truncate shortens s to fit within width display cells, appending an
// ellipsis when anything had to be cut. It never splits a double-width
// rune in half or a ZWJ/skin-tone cluster (see hasClusterRune) apart, and
// degrades gracefully (possibly to just the ellipsis, to cutMark when even
// the ellipsis does not fit, or to "" for width<=0) when width is too
// small to show any real content. The result is never wider than width.
//
// Like Width, it mostly truncates rune-by-rune rather than grapheme-
// cluster-by-grapheme-cluster (see Width's doc for why), falling back to
// TruncateWidth's cluster-aware branch only when needed, and never scans
// more than a width-proportional prefix of s, however long s is, for the
// same reason as WidthCapped.
func Truncate(s string, width int) string {
	out, _ := TruncateWidth(s, width)
	return out
}

// TruncateWidth is Truncate plus the exact display width of the result.
// Callers that need both (e.g. to pad a cell out to its column width after
// truncating it) get the width for free instead of paying for a second
// full-string scan via Width — measurably worth it under profiling, since
// a naive Truncate-then-Width pairing meant every rendered cell scanned
// twice.
func TruncateWidth(s string, width int) (string, int) {
	if width <= 0 {
		return "", 0
	}
	prefix := safePrefix(s, width+1+clusterByteMargin)
	rw, needsGraphemes := widthScan(prefix)
	if needsGraphemes || rw <= width && len(prefix) < len(s) {
		// Cutting rune-by-rune below would risk splitting a cluster in
		// half, leaving an orphaned modifier at the cut point, so input
		// with a trigger rune is cut a whole cluster at a time. The prefix
		// may hold fewer than width cells of it.
		end, w, fits := clustersWithin(s, width, width-ellipsisWidth)
		if fits {
			return s, w
		}
		if width < ellipsisWidth {
			return cutMark, 1
		}
		return s[:end] + ellipsis, w + ellipsisWidth
	}
	s = prefix
	if rw <= width {
		return s, rw
	}
	if width < ellipsisWidth {
		return cutMark, 1
	}

	budget := width - ellipsisWidth
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runeWidth(r)
		if w+rw > budget {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String() + ellipsis, w + ellipsisWidth
}

// Wrap splits s into lines that each fit within width display cells,
// breaking at rune boundaries (never mid double-width rune) and treating
// any existing "\n" as a hard paragraph break. Unlike Truncate, nothing is
// ever cut away: every rune of s appears in the output, which is what an
// unabridged "show the whole cell" view (unlike the grid, which always
// truncates) needs.
//
// The lines are parts of s, so a cell of hundreds of MB is not copied to
// wrap it.
func Wrap(s string, width int) []string {
	var lines []string
	for more := true; more; {
		var line string
		line, s, more = wrapLine(s, width)
		lines = append(lines, line)
	}
	return lines
}

// wrapLine is the first line s wraps to at width, and the rest of s. more
// is false when the line is the last: the rest is empty too after a line
// break that ends s, and an empty line follows that one.
func wrapLine(s string, width int) (line, rest string, more bool) {
	width = max(width, 1)
	w := 0
	for i := 0; i < len(s); {
		if c := s[i]; c >= 0x20 && c < 0x7f {
			if w >= width { // more, after a character wider than the line
				return s[:i], s[i:], true
			}
			w++
			i++
			continue
		}
		if s[i] == '\n' {
			return s[:i], s[i+1:], true
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if hasClusterRune(r) || r == '\uFF9E' || r == '\uFF9F' {
			// It may join the character before it, on this line. So does a
			// halfwidth voiced mark, though it has a cell of its own.
			return wrapClusters(s, width)
		}
		rw := runeWidth(r)
		if w+rw > width && i > 0 {
			return s[:i], s[i:], true
		}
		w += rw
		i += size
	}
	return s, "", false
}

// Wrapped is a text wrapped as far as it was asked for, for one too large
// to wrap whole before its first lines are shown. less, too, wraps from
// the lines on screen on.
type Wrapped struct {
	text  string
	width int
	// starts is where every wrappedStep-th line starts in text: millions
	// of short lines take little memory.
	starts []int
	lines  int  // wrapped so far
	next   int  // where the line after those starts
	all    bool // there is no such line
}

// wrappedStep is how many lines apart Wrapped notes where one starts.
const wrappedStep = 64

// NewWrapped is s, to be wrapped at width.
func NewWrapped(s string, width int) *Wrapped { return &Wrapped{text: s, width: width} }

// Lines is n lines from line from on, as Wrap gives them, or fewer at the
// end.
func (w *Wrapped) Lines(from, n int) []string {
	for !w.all && w.lines-from < n {
		w.wrapNext()
	}
	to := min(from+n, w.lines)
	if from >= to {
		return nil
	}
	i := from / wrappedStep * wrappedStep
	rest := w.text[w.starts[from/wrappedStep]:]
	lines := make([]string, 0, to-from)
	for ; i < to; i++ {
		var line string
		line, rest, _ = wrapLine(rest, w.width)
		if i >= from {
			lines = append(lines, line)
		}
	}
	return lines
}

// Known is how many lines were wrapped so far, and whether that is all.
func (w *Wrapped) Known() (lines int, all bool) { return w.lines, w.all }

// WrapStart wraps the first size bytes of the text.
func (w *Wrapped) WrapStart(size int) {
	for !w.all && w.next < size {
		w.wrapNext()
	}
}

func (w *Wrapped) wrapNext() {
	if w.lines%wrappedStep == 0 {
		w.starts = append(w.starts, w.next)
	}
	_, rest, more := wrapLine(w.text[w.next:], w.width)
	w.lines++
	w.next = len(w.text) - len(rest)
	w.all = !more
}

// wrapClusters is wrapLine for a line with characters that join others. A
// cluster is wrapped whole, at its grapheme width, so a VS16 emoji is
// neither split from its selector nor counted as the 1 cell its base alone
// measures.
func wrapClusters(s string, width int) (line, rest string, more bool) {
	w, i := 0, 0
	for g := graphemeWidth.StringGraphemes(s); g.Next(); {
		cluster := g.Value()
		if cluster == "\n" {
			return s[:i], s[i+1:], true
		}
		cw := clusterWidth(cluster, g.Width())
		if w+cw > width && i > 0 {
			return s[:i], s[i:], true
		}
		if cluster == "\r\n" {
			return s[:i+1], s[i+2:], true
		}
		w += cw
		i += len(cluster)
	}
	return s, "", false
}

// safePrefix returns a prefix of s of 4 bytes for each of width display
// cells, without decoding the whole string. It holds at least that many
// cells if s does, unless some of its runes have no cell of their own (see
// hasClusterRune); callers check for that. It never cuts in the middle of a
// rune.
func safePrefix(s string, width int) string {
	if width <= 0 {
		return s
	}
	return cutBytes(s, width*4)
}

// cutBytes is the first size bytes of s, or up to 3 fewer so as not to cut
// a rune apart.
func cutBytes(s string, size int) string {
	if len(s) <= size {
		return s
	}
	for i := size; i > size-utf8.UTFMax && i > 0; i-- {
		if utf8.RuneStart(s[i]) {
			return s[:i]
		}
	}
	return s[:size] // not UTF-8
}

// TruncateFront is Truncate's mirror: it shortens s to fit within width
// display cells by cutting from the front and keeping the tail, prefixing
// an ellipsis when anything had to be dropped. For a value whose
// identifying part is at the end — a file path, where the file name itself
// is the last path component — end-truncation (Truncate) would keep the
// least useful part ("/very/deep/…") and drop the most useful one; this is
// for exactly that case. Same degrade-gracefully conventions as Truncate:
// "" for width<=0, no ellipsis when s already fits, possibly just the
// ellipsis (or frontCutMark) when width is too small for any real content.
//
// It cuts only between grapheme clusters, found from the front of the
// whole s: a suffix taken by bytes first, as Truncate takes a prefix,
// could begin inside a cluster, or hold less than width cells where the
// clusters are long. So it takes time in proportion to len(s), unlike
// Truncate, and is for names and paths, not for cells.
func TruncateFront(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if Width(s) <= width {
		return s
	}
	if width < ellipsisWidth {
		return frontCutMark
	}

	budget := width - ellipsisWidth
	if strings.ContainsFunc(s, hasClusterRune) || strings.ContainsAny(s, "\uFF9E\uFF9F") {
		// Keep whole clusters from the end, measured as Width measures
		// them, so a VS16 emoji is never kept without its base. The
		// halfwidth voiced marks, which Width needs no clusters for, are
		// not cut off their kana either.
		var pieces []string
		var widths []int
		for g := graphemeWidth.StringGraphemes(s); g.Next(); {
			pieces = append(pieces, g.Value())
			widths = append(widths, clusterWidth(g.Value(), g.Width()))
		}
		w := 0
		start := len(pieces)
		for i := len(pieces) - 1; i >= 0; i-- {
			if w+widths[i] > budget {
				break
			}
			w += widths[i]
			start = i
		}
		for start < len(pieces) && joinsEllipsis(pieces[start]) {
			start++
		}
		return ellipsis + strings.Join(pieces[start:], "")
	}
	w := 0
	start := len(s)
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:start])
		if w += runeWidth(r); w > budget {
			break
		}
		start -= size
	}
	return ellipsis + s[start:]
}

// joinsEllipsis reports whether the cluster g, put after the ellipsis,
// would be one cluster with it: a mark that was a cluster of its own after
// a character marks don't join, such as a control.
func joinsEllipsis(g string) bool {
	first := graphemeWidth.StringGraphemes(ellipsis + g)
	return first.Next() && first.Value() != ellipsis
}

// configureAmbiguousWidth sets how wide East Asian Ambiguous characters
// ("…", "▲", "①") count, from the value of RUNEWIDTH_EASTASIAN: 2 cells
// when it parses as true, 1 otherwise. This is the rule the renderer's own
// cell model follows (charmbracelet/x/ansi reads the same variable), and
// the two must agree: a cell padded for one width but laid out at another
// shifts the rest of its row. go-runewidth, which csvless no longer
// measures with, also turns 2-cell ambiguous characters on from LANG (any
// ja/ko/zh locale); the renderer and csvless ignore LANG.
//
// Building bmpWidths takes about 0.4 ms. Profiling showed per-rune table
// searches eating ~28% of render CPU under CJK-heavy data, which a direct
// index removes; it costs 64 KB.
func configureAmbiguousWidth(env string) {
	wide, err := strconv.ParseBool(env)
	wide = err == nil && wide
	ambiguousWide = wide
	graphemeWidth.EastAsianWidth = wide
	for r := range bmpWidths {
		bmpWidths[r] = uint8(graphemeWidth.Rune(rune(r)))
	}
	ellipsisWidth = Width(ellipsis)
}
