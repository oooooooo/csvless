package keymap

import "testing"

func TestVi_CoreBindings(t *testing.T) {
	m := Vi()

	cases := map[string]Action{
		"h":      MoveLeft,
		"left":   MoveLeft,
		"j":      MoveDown,
		"down":   MoveDown,
		"enter":  MoveDown,
		"k":      MoveUp,
		"up":     MoveUp,
		"l":      MoveRight,
		"right":  MoveRight,
		"space":  PageDown,
		"f":      PageDown,
		"pgdown": PageDown,
		"b":      PageUp,
		"pgup":   PageUp,
		"d":      HalfPageDown,
		"u":      HalfPageUp,
		"g":      GoToTop,
		"<":      GoToTop,
		"G":      GoToBottom,
		">":      GoToBottom,
		"V":      ExpandCell,
		"v":      EditCell,
		"s":      ToggleSort,
		"/":      Search,
		"?":      SearchBackward,
		"n":      SearchNext,
		"N":      SearchPrev,
		"&":      Filter,
		"S":      Sum,
		"q":      Quit,
		"H":      Help,
		"y":      CopyCell,
		"p":      PasteCell,
	}
	for key, want := range cases {
		got, ok := m[key]
		if !ok {
			t.Errorf("Vi()[%q] missing", key)
			continue
		}
		if got != want {
			t.Errorf("Vi()[%q] = %v, want %v", key, got, want)
		}
	}
}

func TestLookup_ExactMatch(t *testing.T) {
	m := Vi()

	action, exact, prefix := m.Lookup("q")
	if !exact {
		t.Fatal("q should be an exact match")
	}
	if prefix {
		t.Error("q should not be a prefix of any other sequence")
	}
	if action != Quit {
		t.Errorf("action = %v, want Quit", action)
	}
}

// TestLookup_ExactAndPrefixBothTrueForG covers "g": since less's own "jump
// to first line" convention was layered onto vi's "gg", bare "g" is now
// both a complete action (GoToTop) on its own and the start of three longer
// sequences ("gg", "gt", "gT"). Both being true at once is the case
// callers must handle by buffering with a timeout rather than dispatching
// immediately — see Lookup's doc.
func TestLookup_ExactAndPrefixBothTrueForG(t *testing.T) {
	m := Vi()

	action, exact, prefix := m.Lookup("g")
	if !exact {
		t.Fatal("g alone should be an exact match (less's jump-to-first-line)")
	}
	if !prefix {
		t.Fatal("g should also be a prefix of gg/gt/gT")
	}
	if action != GoToTop {
		t.Errorf("action = %v, want GoToTop", action)
	}

	action, exact, prefix = m.Lookup("gg")
	if !exact {
		t.Fatal("gg should be an exact match")
	}
	if prefix {
		t.Error("gg should not itself be a prefix of a longer sequence")
	}
	if action != GoToTop {
		t.Errorf("action = %v, want GoToTop", action)
	}
}

func TestLookup_CaseSensitive_GDoesNotClashWithGG(t *testing.T) {
	m := Vi()

	action, exact, prefix := m.Lookup("G")
	if !exact {
		t.Fatal("G should be an exact match")
	}
	if prefix {
		t.Error("G should not be treated as a prefix of gg (case-sensitive)")
	}
	if action != GoToBottom {
		t.Errorf("action = %v, want GoToBottom", action)
	}
}

// TestLookup_GtGTResolveUnambiguously covers that once a second key
// arrives, "gt"/"gT" are exact matches with no further ambiguity (no key
// starts with "gt"/"gT" plus more), so a caller buffering "g" can dispatch
// these the moment they complete rather than waiting out any timeout.
func TestLookup_GtGTResolveUnambiguously(t *testing.T) {
	m := Vi()

	action, exact, prefix := m.Lookup("gt")
	if !exact || prefix {
		t.Errorf("gt: exact=%v prefix=%v, want exact=true prefix=false", exact, prefix)
	}
	if action != NextSheet {
		t.Errorf("action = %v, want NextSheet", action)
	}

	action, exact, prefix = m.Lookup("gT")
	if !exact || prefix {
		t.Errorf("gT: exact=%v prefix=%v, want exact=true prefix=false", exact, prefix)
	}
	if action != PrevSheet {
		t.Errorf("action = %v, want PrevSheet", action)
	}
}

func TestLookup_Unbound(t *testing.T) {
	m := Vi()

	_, exact, prefix := m.Lookup("z")
	if exact {
		t.Error("z should not be bound")
	}
	if prefix {
		t.Error("z should not be a prefix of any bound sequence")
	}
}

// TestLookup_UndoIsCapitalized pins that undo is "U", not vi/csvi's "u":
// lowercase "u" is less's half-page-up here and must stay that way, so a
// regression that quietly swapped them would break paging.
func TestLookup_UndoIsCapitalized(t *testing.T) {
	m := Vi()

	action, exact, _ := m.Lookup("U")
	if !exact || action != UndoCell {
		t.Errorf("U: action=%v exact=%v, want UndoCell, true", action, exact)
	}

	action, exact, _ = m.Lookup("u")
	if !exact || action != HalfPageUp {
		t.Errorf("u: action=%v exact=%v, want HalfPageUp, true", action, exact)
	}
}
