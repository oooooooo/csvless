// Package keymap decouples key presses from the actions they trigger, so
// the TUI can ship a vi-style preset now and offer a qsv-lens-style (or
// user-defined) preset later without touching the input handling code.
package keymap

import "strings"

// Action is something the TUI can be asked to do, independent of which key
// (or key sequence) triggers it.
type Action int

const (
	MoveLeft Action = iota
	MoveDown
	MoveUp
	MoveRight
	PageDown
	PageUp
	HalfPageDown
	HalfPageUp
	GoToTop
	GoToBottom
	LineStart
	LineEnd
	ExpandCell
	EditCell
	UndoCell
	Save
	ToggleSort
	Search
	SearchBackward
	SearchNext
	SearchPrev
	Filter
	Sum
	Quit
	Help
	CopyCell
	PasteCell
	NextSheet
	PrevSheet
	Cancel
	Suspend
)

// Map binds key strings (as reported by bubbletea's key.String(), e.g. "h",
// "space" for the space bar, "ctrl+f") to actions. A key may be a single key
// or a short sequence typed in order (e.g. "gg"), matched via Lookup.
type Map map[string]Action

// Vi is the default keybinding preset, modeled on less/vi conventions —
// "less"'s own paging/search keys (f/b/d/u, g/</G/>, ?) are layered on top
// of vi's movement and search conventions rather than replacing them, so
// muscle memory from either tool carries over.
func Vi() Map {
	return Map{
		"h":      MoveLeft,
		"left":   MoveLeft,
		"j":      MoveDown,
		"down":   MoveDown,
		"enter":  MoveDown, // less: Enter/j/down all advance one line
		"k":      MoveUp,
		"up":     MoveUp,
		"l":      MoveRight,
		"right":  MoveRight,
		"space":  PageDown, // space bar; bubbletea's KeyPressMsg.String() reports it as "space" (v2; v1 used a literal " ")
		"ctrl+f": PageDown,
		"f":      PageDown, // less: f/space/ctrl-f/PageDown all page forward
		"pgdown": PageDown,
		"ctrl+b": PageUp,
		"b":      PageUp, // less: b/ctrl-b/PageUp all page back
		"pgup":   PageUp,
		"d":      HalfPageDown, // less: half a screen forward
		"ctrl+d": HalfPageDown, // less: d/ctrl-d both half-page forward
		"u":      HalfPageUp,   // less: half a screen back
		"ctrl+u": HalfPageUp,   // less: u/ctrl-u both half-page back
		"gg":     GoToTop,      // vim's own two-key convention, kept as an alias of bare "g"
		"g":      GoToTop,      // less: jump to the first line
		"<":      GoToTop,      // less: same as "g"
		"G":      GoToBottom,
		">":      GoToBottom, // less: same as "G"
		"gt":     NextSheet,  // vim tab-page convention, repurposed for xlsx sheets; no-op on a single-sheet source
		"gT":     PrevSheet,
		":n":     NextSheet, // less: next file; a sheet here, and a file when several CSVs are open
		":p":     PrevSheet, // less: previous file
		"0":      LineStart,
		"$":      LineEnd,
		"V":      ExpandCell, // capitalized so plain "v" is free for EditCell, matching less's read-only-by-default feel
		"v":      EditCell,
		"U":      UndoCell, // vi/csvi undo is "u", but that's less's half-page-up here, so it's capitalized like "V" and "H" were for the same reason
		"w":      Save,
		"s":      ToggleSort,
		"/":      Search,
		"?":      SearchBackward, // less: search upward
		"n":      SearchNext,
		"N":      SearchPrev,
		"&":      Filter,
		"S":      Sum,
		"q":      Quit,
		"H":      Help, // capitalized since "?" now means SearchBackward, not help
		"y":      CopyCell,
		"p":      PasteCell,
		"esc":    Cancel,
		"ctrl+c": Cancel, // less: ^C stops a search
		"ctrl+z": Suspend,
	}
}

// Lookup resolves a buffered sequence of key presses (joined into a single
// string, e.g. "g" then "gg") against the map. exact reports whether
// pending is a bound action outright; prefix reports whether pending is the
// start of some longer bound sequence, so the caller knows whether to keep
// buffering more keys. Both can be true at once — e.g. "g" (GoToTop) is
// also a prefix of "gg"/"gt"/"gT" — in which case, unlike an unambiguous
// exact match, the caller can't safely dispatch immediately: a real second
// "g"/"t"/"T" keypress might still be on its way, indistinguishable at this
// point from the sequence simply ending here. Callers are expected to
// buffer and give the rest of the sequence a short chance to arrive (e.g. a
// brief timeout) before falling back to the exact action, mirroring vim's
// own timeoutlen.
//
// atomicKeyName entries are deliberately never considered as a prefix
// target: bubbletea reports each of these for a single physical keypress,
// never one built up by typing separate characters in sequence the way
// "gg" is, so a shared leading character with an unrelated single-key
// binding (e.g. "left" vs "l", "up" vs "u", "down" vs "d", "space" vs "s")
// must never be mistaken for the start of a real sequence — that would
// buffer the single-key binding and delay it behind a timeout for no
// reason, since no continuation is ever actually coming.
func (m Map) Lookup(pending string) (action Action, exact bool, prefix bool) {
	if a, ok := m[pending]; ok {
		action, exact = a, true
	}
	for seq := range m {
		if seq == pending || len(seq) <= len(pending) || atomicKeyName(seq) {
			continue
		}
		if seq[:len(pending)] == pending {
			prefix = true
			break
		}
	}
	return action, exact, prefix
}

// atomicKeyName reports whether key is one of the multi-character strings
// bubbletea's KeyPressMsg.String() reports for a single physical keypress
// (a named key like "left" or a modifier combo like "ctrl+f"), as opposed
// to a sequence a preset expects to be typed one character at a time (like
// "gg"). Modifier combos are recognized structurally (they always contain
// "+"); plain named keys are listed explicitly since nothing about the
// string itself distinguishes them from a typed sequence.
func atomicKeyName(key string) bool {
	if strings.Contains(key, "+") {
		return true
	}
	switch key {
	case "left", "right", "up", "down", "space", "enter",
		"pgup", "pgdown", "tab", "esc", "backspace", "delete",
		"home", "end", "insert":
		return true
	}
	return false
}
