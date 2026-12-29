package tui

import (
	"fmt"
	"strings"

	bubbleskey "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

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

// promptWindow is input's line as a screen of width cells shows it, and
// the column of the cursor there. Where the line is too long its text
// shifts beside the prompt as less's does (cmd_lshift, cmd_rshift): by half
// the room at a time, and only when the cursor, or the character it is on,
// would leave the screen. shift is how many runes of the text were left out
// at the left before, and next how many are now. A long prompt is cut to
// half the width.
func promptWindow(input textinput.Model, width, shift int) (line string, cursor, next int) {
	value := []rune(input.Value())
	pos := clamp(input.Position(), 0, len(value))
	if used := layout.Width(input.Prompt + string(value)); used < width {
		return input.View(), layout.Width(input.Prompt + string(value[:pos])), 0
	}
	prompt := ""
	if most := min(width/2, width-2); most > 0 { // 2 cells hold any character of the text
		prompt = layout.Wrap(input.Prompt, most)[0]
	}
	room := max(width-layout.Width(prompt), 1)

	// chars are the characters of the text, each with the rune it starts
	// at; the last one, of no runes, is where the text ends.
	type char struct{ start, width int }
	var chars []char
	start, first, at := 0, 0, 0
	if len(value) > 0 {
		for _, c := range layout.Wrap(string(value), 1) {
			chars = append(chars, char{start, layout.Width(c)})
			start += len([]rune(c))
		}
	}
	chars = append(chars, char{start, 1})
	for i, c := range chars {
		if c.start <= shift {
			first = i
		}
		if c.start <= pos {
			at = i
		}
	}

	half := max(room/2, 1)
	for first > at {
		for cells := 0; first > 0 && cells < half; {
			first--
			cells += chars[first].width
		}
	}
	for i := first; i < at; i++ {
		cursor += chars[i].width
	}
	for first < at && cursor+min(chars[at].width, room) > room {
		for cells := 0; first < at && cells < half; first++ {
			cells += chars[first].width
			cursor -= chars[first].width
		}
	}
	next = chars[first].start

	text := layout.Wrap(string(value[next:]), room)[0]
	if layout.Width(text) > room { // a character of 2 cells in a room of 1
		text = ""
	}
	return input.Styles().Focused.Prompt.Render(prompt) + text, layout.Width(prompt) + cursor, next
}

// withPromptError is line, input's as promptWindow draws it, with input's
// error after it. An error with no room there takes the line, so that it
// can be read: the text is back with the next key, which ends the error.
func withPromptError(input textinput.Model, width int, line string, cursor int) (string, int) {
	const gap = 2
	msg := footerText(input.Err.Error(), width)
	drawn := layout.Width(ansi.Strip(line))
	used := max(drawn, cursor+1) // the cursor can be after the text
	if used+gap+layout.Width(msg) <= width {
		pad := strings.Repeat(" ", used-drawn+gap)
		return line + pad + footerErrorStyle.Render(msg), cursor
	}
	return footerErrorStyle.Render(msg), min(layout.Width(msg), max(width-1, 0))
}
