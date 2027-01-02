package tui

import (
	"context"
	"strings"
	"testing"
)

// TestPaste_FinalLineBreak: what a program prints ends in a line break, which
// is no part of the value. One that y copied from a cell is.
func TestPaste_FinalLineBreak(t *testing.T) {
	board := ""
	setForTest(t, &clipboardRead, func(context.Context) (string, error) { return board, nil })
	setForTest(t, &clipboardWrite, func(_ context.Context, s string) error { board = s; return nil })
	for text, want := range map[string]string{
		"a\n": "a", "a\r\n": "a", "a": "a", "a\nb\n": "a\nb", "a\n\n": "a\n", "a\nb": "a\nb", "a\r": "a\r", "\n": "", "": "",
	} {
		m := newTestModel(t, "h\nx\n")
		board = text
		m.Update(key("p"))
		if got, _ := m.overlay.Get(0, 0); got != want {
			t.Errorf("%q pasted as %q, want %q", text, got, want)
		}
	}

	m := newTestModel(t, "h,i\n\"a\n\",x\n")
	m.col = 0
	press(t, m, "y")
	m.col = 1
	m.Update(key("p"))
	if got, _ := m.overlay.Get(0, 1); got != "a\n" {
		t.Errorf("a cell copied and pasted became %q", got)
	}
	// As a clipboard that holds CRLFs gives it back.
	board = strings.ReplaceAll(board, "\n", "\r\n")
	m.Update(key("p"))
	if got, _ := m.overlay.Get(0, 1); !strings.HasSuffix(got, "\n") {
		t.Errorf("with CRLFs it became %q", got)
	}
	// Another copy since, elsewhere.
	board = "b\n"
	m.Update(key("p"))
	if got, _ := m.overlay.Get(0, 1); got != "b" {
		t.Errorf("another program's text pasted as %q", got)
	}
}
