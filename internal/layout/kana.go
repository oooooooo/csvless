package layout

import "strings"

// voicedKana maps a halfwidth katakana rune to its precomposed fullwidth
// form when followed by the halfwidth voiced sound mark ﾞ (U+FF9E);
// semiVoicedKana likewise for the semi-voiced mark ﾟ (U+FF9F). Only runes
// with a real precomposed counterpart appear; any other rune before a mark
// is left alone, mark and all.
var voicedKana = map[rune]rune{
	'ｶ': 'ガ', 'ｷ': 'ギ', 'ｸ': 'グ', 'ｹ': 'ゲ', 'ｺ': 'ゴ',
	'ｻ': 'ザ', 'ｼ': 'ジ', 'ｽ': 'ズ', 'ｾ': 'ゼ', 'ｿ': 'ゾ',
	'ﾀ': 'ダ', 'ﾁ': 'ヂ', 'ﾂ': 'ヅ', 'ﾃ': 'デ', 'ﾄ': 'ド',
	'ﾊ': 'バ', 'ﾋ': 'ビ', 'ﾌ': 'ブ', 'ﾍ': 'ベ', 'ﾎ': 'ボ',
	'ｳ': 'ヴ', 'ﾜ': 'ヷ', 'ｦ': 'ヺ',
}

var semiVoicedKana = map[rune]rune{
	'ﾊ': 'パ', 'ﾋ': 'ピ', 'ﾌ': 'プ', 'ﾍ': 'ペ', 'ﾎ': 'ポ',
}

// ComposeVoicedKana rewrites halfwidth-katakana + voiced-mark pairs (ｶﾞ,
// ﾊﾟ, …) into their precomposed fullwidth equivalents (ガ, パ, …), for
// display only. The pair and its replacement are both exactly 2 display
// cells (1+1 vs one double-width rune), so grid layout math is unaffected.
//
// This exists to sidestep an upstream rendering bug csvless cannot
// otherwise reach (the known limitation recorded in AGENTS.md): the
// grapheme-cluster width counting inside bubbletea's renderer merges the
// halfwidth mark with the preceding kana into one cluster counted as 1
// cell instead of the 2 real terminals draw, and the renderer's
// skip-unchanged-span cursor jumps then land short by one column per mark
// on affected lines. A precomposed rune is a single-codepoint cluster
// whose width every party agrees on, so the divergence can't arise.
// Bare halfwidth kana without a following mark must NOT be widened
// (ｱ is 1 cell, ア is 2 — that would change layout), which is also why
// NFKC normalization is not usable here. A mark left over, with no kana to
// compose with, is widened instead (see fullwidthMark).
func ComposeVoicedKana(s string) string {
	return composeVoiced(s, true)
}

// ComposeVoicedPairs is ComposeVoicedKana without widening leftover marks:
// every change it makes keeps the display width, so it can run over a
// whole frame that has already been laid out. A leftover mark it passes
// through still joins the character before it in the renderer.
func ComposeVoicedPairs(s string) string {
	return composeVoiced(s, false)
}

func composeVoiced(s string, widenLeftover bool) string {
	// Fast path: the marks are the trigger, and virtually all real data
	// has none — bytes.Contains-level scan only, no allocation.
	if !strings.Contains(s, "ﾞ") && !strings.Contains(s, "ﾟ") {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	havePrev := false
	for _, r := range s {
		if havePrev {
			if r == 'ﾞ' {
				if c, ok := voicedKana[prev]; ok {
					b.WriteRune(c)
					havePrev = false
					continue
				}
			} else if r == 'ﾟ' {
				if c, ok := semiVoicedKana[prev]; ok {
					b.WriteRune(c)
					havePrev = false
					continue
				}
			}
			b.WriteRune(leftover(prev, widenLeftover))
		}
		prev = r
		havePrev = true
	}
	if havePrev {
		b.WriteRune(leftover(prev, widenLeftover))
	}
	return b.String()
}

func leftover(r rune, widen bool) rune {
	if widen {
		return fullwidthMark(r)
	}
	return r
}

// fullwidthMark turns a halfwidth voiced mark that had no kana to compose
// with into its fullwidth form (ﾞ→゛, ﾟ→゜), and leaves any other rune
// alone. Left halfwidth, the mark would join whatever precedes it into one
// grapheme the renderer counts as 1 cell and terminals draw in 2; the
// fullwidth marks join nothing and are 2 cells to everyone.
func fullwidthMark(r rune) rune {
	switch r {
	case 'ﾞ':
		return '\u309B'
	case 'ﾟ':
		return '\u309C'
	}
	return r
}
