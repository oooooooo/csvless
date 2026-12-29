package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

var ctrlV = tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}

// promptModel is a file with one of the prompts open: "/", "&", or "w",
// which asks where to save an edit of piped input.
func promptModel(t *testing.T, prompt string) *Model {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.csv")
	if err := os.WriteFile(path, []byte("name,n\nfoo,1\nbar,2\nbaz,3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := openWithOptions(t, path, csvindex.Options{}, false)
	if prompt == "w" {
		m.savePath = ""
		m.overlay.Set(0, 0, "edited")
		m.dirty = true
	}
	m.handleKey(key(prompt))
	if !m.promptOpen() {
		t.Fatalf("%q opened no prompt (mode %v, status %q)", prompt, m.mode, m.statusMsg)
	}
	m.input.SetValue("")
	return m
}

func setClipboard(t *testing.T, text string, err error) {
	t.Helper()
	setForTest(t, &clipboardRead, func(context.Context) (string, error) { return text, err })
}

// TestPrompt_Paste: text pasted into a prompt, with Ctrl+V or by the
// terminal, was dropped on its way to the prompt. It goes where the cursor
// is, and the keys after it follow it.
func TestPrompt_Paste(t *testing.T) {
	for _, prompt := range []string{"/", "&", "w"} {
		for _, tc := range []struct{ name, text, want string }{
			{"a word", "日本", "a日本bc"},
			{"a copied line", "word\n", "awordbc"},
			{"a copied line of Windows", "word\r\n", "awordbc"},
			{"a copied line, as many terminals paste it", "word\r", "awordbc"},
			{"lines and a tab", "x\r\ny\tz", "ax y zbc"},
			{"control characters", "x\x1b[31m\x00y", "ax[31mybc"},
			{"nothing", "", "abc"},
		} {
			for how, paste := range map[string]func(m *Model){
				"ctrl+v":   func(m *Model) { m.Update(ctrlV) },
				"terminal": func(m *Model) { m.Update(tea.PasteMsg{Content: tc.text}) },
			} {
				t.Run(prompt+" "+tc.name+" "+how, func(t *testing.T) {
					setClipboard(t, tc.text, nil)
					m := promptModel(t, prompt)
					for _, k := range []string{"a", "c"} {
						m.Update(key(k))
					}
					m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
					paste(m)
					m.Update(key("b"))
					if got := m.input.Value(); got != tc.want {
						t.Errorf("the prompt holds %q, want %q", got, tc.want)
					}
				})
			}
		}
	}
}

// TestPrompt_PastedSearchFinds presses Enter on a pasted query.
func TestPrompt_PastedSearchFinds(t *testing.T) {
	setClipboard(t, "baz\n", nil)
	m := promptModel(t, "/")
	m.Update(ctrlV)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("no search started: %q", m.statusMsg)
	}
	m.Update(cmd())
	if m.row != 2 {
		t.Errorf("the search went to row %d, want 2 (%q)", m.row, m.statusMsg)
	}
}

// TestPrompt_PasteFails: the prompt keeps its text and says why nothing was
// pasted, until the next key, whichever it is.
func TestPrompt_PasteFails(t *testing.T) {
	for _, prompt := range []string{"/", "&", "w"} {
		for _, next := range []tea.KeyPressMsg{key("x"), {Code: tea.KeyLeft}, {Code: tea.KeyTab}} {
			setClipboard(t, "", errors.New("no \x1b[31mclipboard here"))
			m := promptModel(t, prompt)
			m.width = 100
			m.Update(key("a"))
			m.Update(ctrlV)
			view := stripANSI(m.View().Content)
			if !strings.Contains(view, "paste failed: no ␛[31mclipboard here") || m.input.Value() != "a" {
				t.Errorf("%s: the prompt holds %q on\n%q", prompt, m.input.Value(), view)
			}
			for _, line := range strings.Split(view, "\n") {
				if w := len([]rune(line)); w > m.width+1 {
					t.Errorf("%s: a line of %d columns: %q", prompt, w, line)
				}
			}
			m.Update(next)
			if view := stripANSI(m.View().Content); strings.Contains(view, "paste failed") {
				t.Errorf("%s: still there after %s:\n%s", prompt, next, view)
			}
		}
	}
}

// TestPrompt_ShowsHiddenCharacters: a character that would reorder or hide
// text is shown as its escape, with the cursor after it, and stays as it is
// in what was typed.
func TestPrompt_ShowsHiddenCharacters(t *testing.T) {
	for _, prompt := range []string{"/", "&", "w"} {
		m := promptModel(t, prompt)
		m.width = 100
		m.Update(tea.PasteMsg{Content: "abc\u202ecsv"})
		m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
		view := m.View()
		line := m.input.Prompt + `abc\u202ecsv`
		if frame := stripANSI(view.Content); strings.ContainsRune(frame, 0x202e) || !strings.Contains(frame, line) {
			t.Errorf("%s: want %q on\n%q", prompt, line, frame)
		}
		if view.Cursor == nil || view.Cursor.X != len(line)-1 {
			t.Errorf("%s: the cursor is at %+v, want column %d", prompt, view.Cursor, len(line)-1)
		}
		if got := m.input.Value(); got != "abc\u202ecsv" {
			t.Errorf("%s: the prompt holds %q", prompt, got)
		}
	}
}

// TestPrompt_PasteFromAHungHelper is issue #21: the helper had no time
// limit, and went on running after csvless.
func TestPrompt_PasteFromAHungHelper(t *testing.T) {
	shortClipboardTimeouts(t, 50*time.Millisecond)
	calls := hangClipboard(t)
	m := promptModel(t, "/")
	m.width = 100
	_, cmd := m.Update(ctrlV)
	if cmd != nil {
		t.Error("something is still reading the clipboard")
	}
	select {
	case err := <-calls:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the helper was stopped by %v", err)
		}
	default:
		t.Fatal("the clipboard was not read the way p reads it")
	}
	if view := stripANSI(m.View().Content); !strings.Contains(view, "paste failed: xclip gave no answer in 50ms") {
		t.Errorf("the screen doesn't say why:\n%s", view)
	}
}

// TestPrompt_PasteWaitsForTheCopy pastes what y copied just before.
func TestPrompt_PasteWaitsForTheCopy(t *testing.T) {
	boardClipboard(t, 20*time.Millisecond)
	m := promptModel(t, "/")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	_, copying := m.handleKey(key("y"))
	go copying()
	m.handleKey(key("/"))
	m.Update(ctrlV)
	if got := m.input.Value(); got != "foo" {
		t.Errorf("the prompt holds %q, want foo", got)
	}
}

// TestPaste_OutsideAPromptIsIgnored: text the terminal pastes with no
// prompt open is not keys.
func TestPaste_OutsideAPromptIsIgnored(t *testing.T) {
	m := promptModel(t, "/")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	before := m.View().Content
	_, cmd := m.Update(tea.PasteMsg{Content: "jjq"})
	if cmd != nil || m.row != 0 || m.View().Content != before {
		t.Error("the text did something")
	}
}

// TestPrompt_PasteFailsBesideALongText: with no room beside the text the
// failure was not told at all. It takes the line until the next key.
func TestPrompt_PasteFailsBesideALongText(t *testing.T) {
	for _, prompt := range []string{"/", "&", "w"} {
		setClipboard(t, "", errors.New("no clipboard here"))
		m := promptModel(t, prompt)
		resize(m, 40, 10)
		typeKeys(m, "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMN")
		before, cursor := promptLine(t, m)
		m.handleKey(ctrlV)
		if line, at := promptLine(t, m); line != "paste failed: no clipboard here" || at != 31 {
			t.Errorf("%s: %q, cursor at %d; want the failure, the cursor at its end", prompt, line, at)
		}
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnd})
		if line, at := promptLine(t, m); line != before || at != cursor {
			t.Errorf("%s: after the next key %q, cursor at %d; want %q, %d", prompt, line, at, before, cursor)
		}
	}
}

// TestPrompt_PasteFailsBesideTheText: where the whole failure has room, the
// text stays, and the cursor on it.
func TestPrompt_PasteFailsBesideTheText(t *testing.T) {
	setClipboard(t, "", errors.New("no clipboard here"))
	m := promptModel(t, "/")
	typeKeys(m, "abc")
	for _, tc := range []struct {
		width  int
		line   string
		cursor int
	}{
		{38, "/abc   paste failed: no clipboard here", 4},
		{37, "paste failed: no clipboard here", 31},
	} {
		resize(m, tc.width, 10)
		m.handleKey(ctrlV)
		if line, at := promptLine(t, m); line != tc.line || at != tc.cursor {
			t.Errorf("width %d: %q, cursor at %d; want %q, %d", tc.width, line, at, tc.line, tc.cursor)
		}
	}
}

// TestPrompt_PasteFailsBesideAShiftedText: a text shifted left can leave
// room for the failure, however long the whole of it is.
func TestPrompt_PasteFailsBesideAShiftedText(t *testing.T) {
	setClipboard(t, "", errors.New("no clipboard here"))
	m := promptModel(t, "/")
	resize(m, 100, 10)
	typeKeys(m, strings.Repeat("0123456789", 11))
	before, cursor := promptLine(t, m)
	m.handleKey(ctrlV)
	line, at := promptLine(t, m)
	if want := strings.TrimRight(before, " ") + "   paste failed: no clipboard here"; line != want || at != cursor {
		t.Errorf("%q, cursor at %d; want %q, %d", line, at, want, cursor)
	}
}

// TestPrompt_PasteFailsBesideVoicedKana: a halfwidth kana and its voiced
// mark are 2 cells on the screen, though lipgloss counts 1. With the
// cursor at the start, only the text tells how much room is left.
func TestPrompt_PasteFailsBesideVoicedKana(t *testing.T) {
	setClipboard(t, "", errors.New("no clipboard here"))
	m := promptModel(t, "/")
	typeKeys(m, "\uff76\uff9e\uff76\uff9e\uff76\uff9e")
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyHome})
	for _, tc := range []struct {
		width  int
		line   string
		cursor int
	}{
		{40, "/ガガガ  paste failed: no clipboard here", 1},
		{39, "paste failed: no clipboard here", 31},
	} {
		resize(m, tc.width, 10)
		m.handleKey(ctrlV)
		if line, at := promptLine(t, m); line != tc.line || at != tc.cursor {
			t.Errorf("width %d: %q, cursor at %d; want %q, %d", tc.width, line, at, tc.line, tc.cursor)
		}
	}
}

// TestPrompt_PasteFailsAtEveryWidth: the failure fits the screen, with the
// cursor on it, beside a text or in its place; so it does low down.
func TestPrompt_PasteFailsAtEveryWidth(t *testing.T) {
	setClipboard(t, "", errors.New("クリップボード \x1b[31mhelper isn't there…"))
	for _, p := range promptsToOpen {
		for _, text := range []string{"", "abc", "売上の集計ファイル2026年度その2とその3の続き"} {
			m := p.open(t)
			m.input.SetValue("")
			typeKeys(m, text)
			for width := 1; width <= 100; width++ {
				resize(m, width, 1+width%4)
				m.View()
				m.handleKey(ctrlV)
				v := m.View()
				lines := strings.Split(stripANSI(v.Content), "\n")
				line := lines[len(lines)-1]
				if w := layout.Width(strings.TrimRight(line, " ")); w > width {
					t.Errorf("%s, %q, width %d: %d cells: %q", p.name, text, width, w, line)
				}
				if v.Cursor.X < 0 || v.Cursor.X >= width || v.Cursor.Y != len(lines)-1 {
					t.Errorf("%s, %q, width %d: cursor at %d,%d", p.name, text, width, v.Cursor.X, v.Cursor.Y)
				}
				if width >= layout.Width("paste failed…") && !strings.Contains(line, "paste failed") {
					t.Errorf("%s, %q, width %d: %q doesn't say that the paste failed", p.name, text, width, line)
				}
			}
		}
	}
}

// TestPrompt_PasteFailsAmbiguousIsWide: the same where "…" takes 2 cells.
func TestPrompt_PasteFailsAmbiguousIsWide(t *testing.T) {
	if testenv.Wide(t) {
		TestPrompt_PasteFailsAtEveryWidth(t)
	}
}
