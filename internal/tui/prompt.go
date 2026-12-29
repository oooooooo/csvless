package tui

import (
	"fmt"
	"strings"

	bubbleskey "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/layout"
)

// promptOpen reports whether m.input has the keys: a search, a filter or
// the path to save to is being typed.
func (m *Model) promptOpen() bool {
	return m.mode == modeSavePrompt || m.mode == modeSearch || m.mode == modeFilter
}

// updatePrompt gives msg, a key its prompt has no use of its own for, to
// m.input, except the one to paste: textinput reads the clipboard with no
// time limit, and sends itself the text in a message of its own (#21). The
// clipboard is read as p reads it, waiting, so that the keys after it come
// after the text.
func (m *Model) updatePrompt(msg tea.KeyPressMsg) tea.Cmd {
	if bubbleskey.Matches(msg, m.input.KeyMap.Paste) {
		text, err := m.readClipboard()
		if err != nil {
			m.input.Err = fmt.Errorf("paste failed: %s", clipboardError(err, pasteTimeout))
			return nil
		}
		return m.pasteIntoPrompt(text)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

// pasteIntoPrompt puts text where the cursor is. textinput makes each line
// break a space, so the one that ends a copied line is left out: a search
// for "word " would not find it. Many terminals paste a line break as "\r".
func (m *Model) pasteIntoPrompt(text string) tea.Cmd {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\r\n")
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(tea.PasteMsg{Content: text})
	return cmd
}

// shownInput is input as View draws it: text pasted into it can hold
// characters that would reorder or hide what is on the screen (see
// layout.Inert). input itself keeps them.
func shownInput(input textinput.Model) textinput.Model {
	value := input.Value()
	safe := layout.Inert(value)
	if safe == value {
		return input
	}
	runes := []rune(value)
	before := layout.Inert(string(runes[:clamp(input.Position(), 0, len(runes))]))
	err := input.Err // SetValue clears it
	input.SetValue(safe)
	input.SetCursor(len([]rune(before)))
	input.Err = err
	return input
}

// promptError is input's error after its text, cut to what is left of
// width, and "" when that is too little to say anything.
func promptError(input textinput.Model, width int) string {
	const gap, least = 2, 12
	room := width - layout.Width(input.Prompt) - layout.Width(input.Value()) - 1 - gap
	if room < least {
		return ""
	}
	return strings.Repeat(" ", gap) + footerErrorStyle.Render(footerText(input.Err.Error(), room))
}
