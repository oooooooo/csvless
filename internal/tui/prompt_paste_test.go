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
			if !strings.Contains(view, "paste failed: no") || strings.Contains(view, "\x1b") || m.input.Value() != "a" {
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
