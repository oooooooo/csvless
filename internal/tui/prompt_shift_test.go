package tui

import (
	"math/rand/v2"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// promptLine is the line of an open prompt on the screen, which has no more
// of it than the width, and the column of the terminal's cursor.
func promptLine(t *testing.T, m *Model) (line string, cursor int) {
	t.Helper()
	v := m.View()
	if v.Cursor == nil {
		t.Fatal("no cursor in the prompt")
	}
	lines := strings.Split(stripANSI(v.Content), "\n")
	return ansi.Truncate(lines[v.Cursor.Y], m.width, ""), v.Cursor.X
}

func typeKeys(m *Model, text string) {
	for _, r := range text {
		m.handleKey(key(string(r)))
	}
}

// TestPrompt_LongTextShiftsLeft: past the right edge the text typed was
// cut off, and the cursor was drawn elsewhere on the line (#54).
func TestPrompt_LongTextShiftsLeft(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 40, 10)
	typeKeys(m, "/abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG")
	line, cursor := promptLine(t, m)
	if before := line[:min(cursor, len(line))]; !strings.HasSuffix(before, "0123456789ABCDEFG") {
		t.Errorf("before the cursor (column %d) is %q, want the end of the text", cursor, before)
	}
}

// TestPrompt_CursorStaysOnItsCharacter: moving back through a long text
// shows each character under the cursor, up to the prompt's own start.
func TestPrompt_CursorStaysOnItsCharacter(t *testing.T) {
	const text = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 20, 10)
	typeKeys(m, "/"+text)
	for i := len(text) - 1; i >= 0; i-- {
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
		line, cursor := promptLine(t, m)
		if cursor >= len(line) || line[cursor] != text[i] {
			t.Errorf("cursor on %q: column %d of %q", text[i], cursor, line)
		}
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyHome})
	if line, cursor := promptLine(t, m); line != "/abcdefghijklmnopqrs" || cursor != 1 {
		t.Errorf("Home shows %q, cursor at %d", line, cursor)
	}
}

// promptsToOpen is every prompt with a line to type, opened by its keys.
var promptsToOpen = []struct {
	name string
	open func(t *testing.T) *Model
}{
	{"search", func(t *testing.T) *Model { return openPrompt(t, "/") }},
	{"search backward", func(t *testing.T) *Model { return openPrompt(t, "?") }},
	{"filter", func(t *testing.T) *Model { return openPrompt(t, "&") }},
	{"extended filter", func(t *testing.T) *Model {
		m := openPrompt(t, "&")
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyTab})
		return m
	}},
	{"save", func(t *testing.T) *Model {
		m := newTestModel(t, "a,b\n1,2\n")
		m.savePath = "" // as from standard input
		m.handleKey(key("w"))
		return m
	}},
	{"save a copy", func(t *testing.T) *Model {
		_, m := conflicted(t)
		m.handleKey(key("w"))
		m.handleKey(key("c"))
		return m
	}},
}

func openPrompt(t *testing.T, k string) *Model {
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key(k))
	return m
}

// TestPrompt_EveryPromptAndWidth: the line fits the screen, and the cursor
// is on it, on the character it is at.
func TestPrompt_EveryPromptAndWidth(t *testing.T) {
	for _, text := range []string{"", "abc", "売上2026年度の集計ファイル…その2とその3", "a👨‍👩‍👧‍👦b❤️c", "a\u202eb"} {
		plain := text != "" && !strings.ContainsAny(text, "\u200d\ufe0f\u202e")
		for _, p := range promptsToOpen {
			m := p.open(t)
			if !m.promptOpen() {
				t.Fatalf("%s: no prompt", p.name)
			}
			m.input.SetValue("")
			m.Update(tea.PasteMsg{Content: text})
			runes := []rune(text)
			for pos := len(runes); pos >= 0; pos-- {
				for width := 1; width <= 60; width++ {
					resize(m, width, 10)
					v := m.View()
					line := strings.Split(stripANSI(v.Content), "\n")[v.Cursor.Y]
					if w := layout.Width(strings.TrimRight(line, " ")); w > width {
						t.Errorf("%s, %q at %d, width %d: %d cells drawn: %q", p.name, text, pos, width, w, line)
					}
					if v.Cursor.X < 0 || v.Cursor.X >= width {
						t.Errorf("%s, %q at %d, width %d: cursor in column %d", p.name, text, pos, width, v.Cursor.X)
					}
					if !plain || pos == len(runes) || layout.Width(string(runes[pos])) > width {
						continue
					}
					at := ansi.Cut(ansi.Truncate(line, width, ""), v.Cursor.X, width)
					if !strings.HasPrefix(at, string(runes[pos])) {
						t.Errorf("%s, %q at %d, width %d: the cursor is on %q, want %q", p.name, text, pos, width, at, runes[pos])
					}
				}
				m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
			}
		}
	}
}

// TestPrompt_AmbiguousIsWide: the same where "…" takes 2 cells.
func TestPrompt_AmbiguousIsWide(t *testing.T) {
	if testenv.Wide(t) {
		TestPrompt_EveryPromptAndWidth(t)
	}
}

// TestPrompt_ShiftedKeepsItsSymbol: as in less, only the text shifts.
// Without its symbol a search looks like a filter.
func TestPrompt_ShiftedKeepsItsSymbol(t *testing.T) {
	for _, k := range []string{"/", "?", "&"} {
		m := newTestModel(t, "a,b\n1,2\n")
		resize(m, 40, 10)
		typeKeys(m, k+"abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG")
		line, cursor := promptLine(t, m)
		if !strings.HasPrefix(line, k) || !strings.HasSuffix(line[:cursor], "ABCDEFG") {
			t.Errorf("%s: %q, cursor at %d; want the symbol and the end of the text", k, line, cursor)
		}
	}
}

// TestPrompt_ViewStaysWhileTheCursorMovesInIt: as in less, moving the
// cursor over text already on the screen doesn't shift it.
func TestPrompt_ViewStaysWhileTheCursorMovesInIt(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 40, 10)
	typeKeys(m, "/")
	for _, r := range "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG" {
		m.handleKey(key(string(r)))
		m.View() // as the program draws after each key
	}
	want, cursor := promptLine(t, m)
	for cursor > 1 {
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
		line, at := promptLine(t, m)
		if line != want || at != cursor-1 {
			t.Fatalf("a step left of column %d: %q, cursor at %d; want %q still", cursor, line, at, want)
		}
		cursor = at
	}
}

// TestPrompt_ShiftFollowsEveryChange: whatever was on the screen before,
// the cursor and its character are on it after each key and each resize.
func TestPrompt_ShiftFollowsEveryChange(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 54))
	m := openPrompt(t, "/")
	for step := range 5000 {
		switch rnd.IntN(8) {
		case 0:
			resize(m, 1+rnd.IntN(50), 10)
		case 1:
			m.handleKey(tea.KeyPressMsg{Code: tea.KeyHome})
		case 2:
			m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnd})
		case 3, 4:
			for range rnd.IntN(12) {
				m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
			}
		case 5:
			for range rnd.IntN(12) {
				m.handleKey(tea.KeyPressMsg{Code: tea.KeyBackspace})
			}
		default:
			typeKeys(m, []string{"abcdefghij", "売上の集計", "0123"}[rnd.IntN(3)])
		}
		line, cursor := promptLine(t, m)
		value, pos := []rune(m.input.Value()), m.input.Position()
		if cursor < 0 || cursor >= m.width {
			t.Fatalf("step %d: cursor in column %d of %d", step, cursor, m.width)
		}
		if pos == len(value) || layout.Width(string(value[pos])) > m.width {
			continue
		}
		if at := ansi.Cut(line, cursor, m.width); !strings.HasPrefix(at, string(value[pos])) {
			t.Fatalf("step %d, width %d: the cursor is on %q, want %q", step, m.width, at, value[pos])
		}
	}
}

// TestPrompt_OpensUnshifted: a prompt opened after a shifted one starts at
// its own beginning.
func TestPrompt_OpensUnshifted(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 20, 10)
	typeKeys(m, "/abcdefghijklmnopqrstuvwxyz")
	m.View()
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.View()
	typeKeys(m, "?abc")
	if line, cursor := promptLine(t, m); !strings.HasPrefix(line, "?abc") || cursor != 4 {
		t.Errorf("%q, cursor at %d", line, cursor)
	}
}

// TestPrompt_HalfwidthVoicedKanaStaysWhole: a halfwidth kana and its voiced
// mark shift out of a narrow prompt together, with other text that joins
// or not. Split, the mark was drawn alone and the cursor beside the text.
func TestPrompt_HalfwidthVoicedKanaStaysWhole(t *testing.T) {
	for _, text := range []string{"ｶﾞe\u0301", "ｶﾞab", "aｶﾞﾊﾟ"} {
		m := newTestModel(t, "a,b\n1,2\n")
		resize(m, 4, 10)
		typeKeys(m, "/"+text)
		for range len([]rune(text)) + 1 {
			line, cursor := promptLine(t, m)
			after := strings.TrimPrefix(line, "/")
			if strings.HasPrefix(after, "ﾞ") || strings.HasPrefix(after, "ﾟ") {
				t.Errorf("%q: the prompt shows %q, a mark without its kana", text, line)
			}
			if cursor > m.width-1 {
				t.Errorf("%q: the cursor is at column %d of %d", text, cursor, m.width)
			}
			m.handleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
		}
	}
}
