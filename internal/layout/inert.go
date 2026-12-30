package layout

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Text from a file (cell values, file and sheet names, error messages
// that quote them) must reach the terminal as text, never as commands:
// an ESC sequence in a cell could conceal what follows it ("\x1b[8m"),
// turn it into a hyperlink, set the clipboard (OSC 52) or clear the
// screen. And the renderer reads ESC sequences in the frame as styling,
// so a filter applied to the finished frame could not tell them apart
// from csvless's own. Every display path therefore runs such text through
// one of these before measuring it:
//
//   - C0 controls and DEL become their Unicode Control Pictures ("\x1b"
//     shows as "␛"), one cell wide, as layout and the renderer agree.
//   - C1 controls, bidirectional controls and invisible format characters
//     that could reorder or hide text become "\uXXXX".
//   - A byte that is not valid UTF-8 becomes "\xXX".
//
// Joiners and variation selectors are left alone: emoji and some scripts
// need them.

// inertMode says what happens to line breaks and tabs.
type inertMode int

const (
	inertGrid  inertMode = iota // a run of CR, LF and tab becomes one space
	inertLine                   // shown as symbols like other controls
	inertLines                  // LF kept; CR and tab shown as symbols
)

// Inert is s made safe to show on one line: every control character,
// line breaks included, is shown as a visible symbol (see above).
func Inert(s string) string { return inert(s, inertLine) }

// InertLines is Inert for text shown over several lines: line feeds are
// kept as line breaks.
func InertLines(s string) string { return inert(s, inertLines) }

func inert(s string, mode inertMode) string {
	if plainText(s, mode) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	inBreak := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, `\x%02x`, s[i])
			i++
			inBreak = false
			continue
		}
		i += size
		switch {
		case mode == inertGrid && (r == '\r' || r == '\n' || r == '\t'):
			if !inBreak {
				b.WriteByte(' ')
			}
			inBreak = true
			continue
		case mode == inertLines && r == '\n':
			b.WriteByte('\n')
		case r < 0x20:
			b.WriteRune(0x2400 + r)
		case r == 0x7f:
			b.WriteRune(0x2421)
		case hiddenRune(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		inBreak = false
	}
	return b.String()
}

// plainText reports whether s has nothing inert would change: the common
// case, checked without allocating.
func plainText(s string, mode inertMode) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x20 && c < 0x7f || c == '\n' && mode == inertLines {
			i++
			continue
		}
		if c < 0x80 {
			return false
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 || hiddenRune(r) {
			return false
		}
		i += size
	}
	return true
}

// hiddenRune reports whether r is a C1 control, a bidirectional control or
// an invisible format character that could reorder or hide text.
func hiddenRune(r rune) bool {
	switch {
	case r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x00ad, r == 0x061c, r == 0x200b, r == 0x200e, r == 0x200f,
		r == 0x2028, r == 0x2029, r == 0x2060, r == 0xfeff:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// EscapeControls is s with every control character written as an ASCII
// escape ("\x1b", "\u202e", "\xff" for a byte that is not UTF-8), except
// the characters in keep. It is for plain-text output such as error
// messages on stderr, where a visible symbol would need a font that has
// it and an escape can be searched for.
func EscapeControls(s, keep string) string {
	if plainText(s, inertLine) && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 }) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case strings.ContainsRune(keep, r):
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case hiddenRune(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}
