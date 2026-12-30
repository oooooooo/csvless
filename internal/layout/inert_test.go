package layout

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestSanitize_ShowsTerminalControlsInsteadOfObeyingThem covers cell
// contents that are terminal commands: Sanitize only turned line breaks
// and tabs into spaces, so an ESC sequence in a cell reached the screen
// and the terminal obeyed it. "\x1b[8m" concealed the value after it, and
// "\x1b]8;;…" turned it into a hyperlink. Every control character is now
// shown as a visible symbol instead.
func TestSanitize_ShowsTerminalControlsInsteadOfObeyingThem(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[8mHIDDEN\x1b[0m":   "␛[8mHIDDEN␛[0m",
		"\x1b]52;c;QVVESVQ=\x07": "␛]52;c;QVVESVQ=␇",
		"a\x00b\x7fc":            "a␀b␡c",
		"a\u0085b\u009bc":        `a\u0085b\u009bc`,
		"abc\u202edcba":          "abc\\u202edcba",
		"x\u200by\ufeffz":        "x\\u200by\\ufeffz",
		"bad\xffbyte":            `bad\xffbyte`,
		"line1\r\nline2\tend":    "line1 line2 end",
		"\u65e5\u672c\uff83\uff9e\U0001F44D\U0001F3FD\u2618\uFE0F e\u0301 \u200d keep": "\u65e5\u672c\uff83\uff9e\U0001F44D\U0001F3FD\u2618\uFE0F e\u0301 \u200d keep",
	} {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestInert_EncodesLineBreaksToo covers one-line text that is not a cell
// (a file or sheet name, an error message): a line break in it would
// start a new screen line, so it is shown as a symbol as well.
func TestInert_EncodesLineBreaksToo(t *testing.T) {
	if got, want := Inert("a\nb\tc\x1b[2J"), "a␊b␉c␛[2J"; got != want {
		t.Errorf("Inert = %q, want %q", got, want)
	}
	if got, want := InertLines("a\nb\tc\r\x1b"), "a\nb␉c␍␛"; got != want {
		t.Errorf("InertLines = %q, want %q", got, want)
	}
	if s := "plain ascii, 日本"; Inert(s) != s || InertLines(s) != s {
		t.Error("text without controls changed")
	}
}

// TestInert_WidthAgreesWithTheRenderer checks the symbols are measured by
// layout the way the renderer measures them, so a cell holding them is
// padded to the width it is drawn at.
func TestInert_WidthAgreesWithTheRenderer(t *testing.T) {
	var b strings.Builder
	for r := rune(0); r < 0x20; r++ {
		b.WriteRune(r)
	}
	b.WriteString("\x7f\u0090\u202e\xff")
	s := Inert(b.String())
	if got, want := Width(s), ansi.StringWidth(s); got != want {
		t.Errorf("Width(%q) = %d, renderer %d", s, got, want)
	}
	if strings.ContainsAny(s, "\x1b\x07\x00") {
		t.Errorf("Inert left a control character in %q", s)
	}
}

// TestInertLines_CopiesNoPlainText is text of several lines with nothing
// to hide: it is given back as it is.
func TestInertLines_CopiesNoPlainText(t *testing.T) {
	s := strings.Repeat("abc\n日本語\n", 1000)
	if n := testing.AllocsPerRun(5, func() { InertLines(s) }); n != 0 {
		t.Errorf("%.0f allocations, want none", n)
	}
	if got := Inert("a\nb"); got != "a␊b" {
		t.Errorf("Inert shows a line break as %q", got)
	}
}
