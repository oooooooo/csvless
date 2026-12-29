package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// screenLines is the screen m draws, line by line, as plain text.
func screenLines(m *Model) []string {
	lines := strings.Split(stripANSI(m.View().Content), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}

// TestHelp_ScrollsToItsLastLine: at 80x24 the help showed 24 of its 46
// lines, and no key showed the rest (#54).
func TestHelp_ScrollsToItsLastLine(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 24)
	m.handleKey(key("H"))
	seen := map[string]bool{}
	for range 60 {
		for _, l := range screenLines(m)[:23] {
			seen[l] = true
		}
		m.handleKey(key("j"))
	}
	for _, want := range []string{
		"csvless keybindings (vi/less-style)",
		"n / N              next / previous match",
		"q                  quit",
		"  right edge: <row>/<rows>:<col> <cell> Top/Bot/All/NN%",
	} {
		if !seen[want] {
			t.Errorf("never on the screen: %q", want)
		}
	}
}

// TestHelp_IsAsHighAsTheScreen: the lines past the screen's bottom were
// drawn and lost.
func TestHelp_IsAsHighAsTheScreen(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key("H"))
	for height := 1; height <= 60; height++ {
		resize(m, 80, height)
		if got := len(screenLines(m)); got != height {
			t.Errorf("height %d: %d lines drawn", height, got)
		}
	}
}

// wholeHelp is a height that has room for all of the help at width: it is
// about 1000 lines at width 1, and 44 where nothing wraps.
func wholeHelp(width int) int { return 100 + 1200/width }

// TestHelp_FitsEveryWidth: the renderer cuts what is wider than the
// screen, so below 79 columns the ends of the descriptions were lost.
func TestHelp_FitsEveryWidth(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key("H"))
	for width := 1; width <= 160; width++ {
		resize(m, width, wholeHelp(width))
		for _, l := range screenLines(m) {
			// "←" can be 2 cells, which no line of 1 has room for.
			if w := layout.Width(l); w > max(width, layout.Width("←")) {
				t.Errorf("width %d: a line is %d cells: %q", width, w, l)
				break
			}
		}
	}
}

// TestHelp_NarrowDescriptionsStayInTheirColumn: a description goes on
// under itself, so that the keys stand alone at the left.
func TestHelp_NarrowDescriptionsStayInTheirColumn(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key("H"))
	resize(m, 50, 70)
	want := `
g / < / gg         first row (bare "g" waits
                   ~400ms for gg/gt/gT before
                   firing)
G / >              last row
`
	if got := strings.Join(screenLines(m), "\n"); !strings.Contains(got, want) {
		t.Errorf("want%s\nin the help:\n%s", want, got)
	}
}

// TestHelp_NarrowScreenLosesNoWord: the same words in the same order as on
// a wide screen, none of them cut in two.
func TestHelp_NarrowScreenLosesNoWord(t *testing.T) {
	words := func(m *Model, width int) []string {
		resize(m, width, 400)
		return strings.Fields(strings.Join(screenLines(m)[:399], "\n"))
	}
	m := newTestModel(t, "a,b\n1,2\n")
	m.handleKey(key("H"))
	want := words(m, 200)
	for width := 20; width < 160; width++ {
		got := words(m, width)
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Errorf("width %d: %q where a wide screen has %q", width, got[i], want[i])
				break
			}
		}
		if len(got) != len(want) {
			t.Errorf("width %d: %d words, want %d", width, len(got), len(want))
		}
	}
}

func ctrlKey(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl} }

func codeKey(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r} }

// scrollKeys is how far each key scrolls a screen that shows 10 lines.
var scrollKeys = []struct {
	keys []tea.KeyPressMsg
	by   int
}{
	{[]tea.KeyPressMsg{key("j"), codeKey(tea.KeyDown), keyEnter()}, 1},
	{[]tea.KeyPressMsg{key("k"), codeKey(tea.KeyUp)}, -1},
	{[]tea.KeyPressMsg{key(" "), ctrlKey('f'), key("f"), codeKey(tea.KeyPgDown)}, 10},
	{[]tea.KeyPressMsg{ctrlKey('b'), key("b"), codeKey(tea.KeyPgUp)}, -10},
	{[]tea.KeyPressMsg{key("d"), ctrlKey('d')}, 5},
	{[]tea.KeyPressMsg{key("u"), ctrlKey('u')}, -5},
}

// TestHelp_ScrollKeys: the help scrolls with the keys that scroll V.
func TestHelp_ScrollKeys(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 100)
	m.handleKey(key("H"))
	all := screenLines(m)
	resize(m, 80, 11)
	for _, step := range scrollKeys {
		for _, k := range step.keys {
			m.handleKey(key("g"))
			for range 12 {
				m.handleKey(key("j"))
			}
			m.handleKey(k)
			if got, want := screenLines(m)[0], all[12+step.by]; m.mode != modeHelp || got != want {
				t.Errorf("%q from line 12: the top line is %q, want %q", k, got, want)
			}
			m.mode = modeHelp
		}
	}
}

// TestHelp_OpensAtItsTop: also after it was left scrolled down.
func TestHelp_OpensAtItsTop(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 24)
	m.handleKey(key("H"))
	m.handleKey(key("G"))
	m.handleKey(key("q"))
	m.handleKey(key("H"))
	if got, want := screenLines(m)[0], "csvless keybindings (vi/less-style)"; got != want {
		t.Errorf("the help opens at %q, want %q", got, want)
	}
}

// TestHelp_StopsAtItsEnds: keys pressed past an end are not made up for
// on the way back.
func TestHelp_StopsAtItsEnds(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 11)
	m.handleKey(key("H"))
	press := func(k string, times int) string {
		for range times {
			m.handleKey(key(k))
			m.View()
		}
		return screenLines(m)[0]
	}
	top := press("k", 5)
	second := press("j", 1)
	if top != "csvless keybindings (vi/less-style)" || second == top {
		t.Errorf("five k and a j at the top show %q, then %q", top, second)
	}
	end := press("G", 1)
	if last := screenLines(m)[9]; last != "  right edge: <row>/<rows>:<col> <cell> Top/Bot/All/NN%" {
		t.Errorf("G shows %q last", last)
	}
	beforeEnd := press("k", 1)
	if got := press("j", 50); got != end {
		t.Errorf("50 j show %q on top, want %q as G", got, end)
	}
	if got := press("k", 1); got != beforeEnd {
		t.Errorf("a k after them shows %q, want %q", got, beforeEnd)
	}
}

// TestHelp_OtherKeysGoBack: q too, which quits only from the grid.
func TestHelp_OtherKeysGoBack(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 24)
	grid := m.View().Content
	for _, k := range []tea.KeyPressMsg{key("q"), codeKey(tea.KeyEscape), key("H"), key("x"), key("2"), key("v")} {
		m.handleKey(key("H"))
		if m.View().Content == grid {
			t.Fatal("H shows no help")
		}
		if _, cmd := m.handleKey(k); cmd != nil {
			t.Errorf("%q in the help does more than go back", k)
		}
		if m.View().Content != grid {
			t.Errorf("%q leaves the help on the screen", k)
		}
	}
}

// TestHelp_GrownScreenIsFull: a screen made higher at the help's end shows
// more of it, not empty lines.
func TestHelp_GrownScreenIsFull(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 11)
	m.handleKey(key("H"))
	m.handleKey(key("G"))
	m.View()
	resize(m, 80, 24)
	if last := screenLines(m)[22]; last != "  right edge: <row>/<rows>:<col> <cell> Top/Bot/All/NN%" {
		t.Errorf("the last line of the help is %q", last)
	}
}

// TestHelp_LastLineSaysHowToGoBack: at every width that has room for it,
// and with the scroll keys at 80 columns.
func TestHelp_LastLineSaysHowToGoBack(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 24)
	m.handleKey(key("H"))
	if got, want := screenLines(m)[23], "line 1-23/44 | j/k/space/ctrl-b/g/G scroll | any other key: back"; got != want {
		t.Errorf("80 columns: %q, want %q", got, want)
	}
	for width := len("q: back"); width <= 160; width++ {
		resize(m, width, 24)
		if got := screenLines(m)[23]; !strings.HasSuffix(got, ": back") {
			t.Errorf("width %d: %q doesn't say how to go back", width, got)
		}
	}
}

// TestHelp_GWithSeveralSheets: g is the help's own top, not the start of
// the grid's gt.
func TestHelp_GWithSeveralSheets(t *testing.T) {
	m := manySheetTestWorkbookModel(t, 3)
	resize(m, 80, 11)
	m.handleKey(key("H"))
	top := screenLines(m)[0]
	m.handleKey(key("G"))
	m.View()
	m.handleKey(key("g"))
	if got := screenLines(m)[0]; got != top {
		t.Errorf("g shows %q on top, want %q", got, top)
	}
	m.handleKey(key("t"))
	if m.mode != modeNormal || m.sheetIndex != 0 {
		t.Errorf("t after g: mode %v, sheet %d; want the grid of sheet 0", m.mode, m.sheetIndex)
	}
}

// TestHelp_LongNamesStayReadable: the path, the sheets' names and S's
// details are data, so all of them is on the screen, however narrow.
func TestHelp_LongNamesStayReadable(t *testing.T) {
	long := "売上 2026 年度 long name"
	m := newTestWorkbookModel(t, map[string][][]string{
		"one": {{"a column with a long name"}, {"12345678901234"}, {"2"}},
		long:  {{"h"}, {"b"}},
	}, []string{"one", long})
	m.filename = longTestPath
	sumFor(t, m, 0)
	m.handleKey(key("H"))
	for width := 2; width <= 100; width++ {
		resize(m, width, wholeHelp(width))
		lines := screenLines(m)
		for _, l := range lines {
			if w := layout.Width(l); w > width {
				t.Errorf("width %d: a line is %d cells: %q", width, w, l)
				break
			}
		}
		text := strings.ReplaceAll(strings.Join(lines, ""), " ", "")
		for _, want := range []string{longTestPath, long, "12345678901236"} {
			if !strings.Contains(text, strings.ReplaceAll(want, " ", "")) {
				t.Errorf("width %d: %q isn't all on the screen", width, want)
			}
		}
		// The heading of S's details, and "Sort & Sum" of the keys.
		if n := strings.Count(text, "Sum"); n != 2 {
			t.Errorf("width %d: %d headings with \"Sum\", want 2", width, n)
		}
	}
}

// TestExpandedCell_LastLineSaysHowToGoBack: the line was cut below 71
// columns, first its "back".
func TestExpandedCell_LastLineSaysHowToGoBack(t *testing.T) {
	m := newTestModel(t, "a,b\n1,2\n")
	resize(m, 80, 24)
	m.handleKey(key("V"))
	if got, want := screenLines(m)[23], "line 1-1/1 | j/k/space/ctrl-b/g/G scroll | v edit | any other key: back"; got != want {
		t.Errorf("80 columns: %q, want %q", got, want)
	}
	for width := 1; width <= 160; width++ {
		resize(m, width, 24)
		got := screenLines(m)[23]
		if w := layout.Width(got); w > width {
			t.Errorf("width %d: %q is %d cells", width, got, w)
		}
		if width >= len("q: back") && !strings.HasSuffix(got, ": back") {
			t.Errorf("width %d: %q doesn't say how to go back", width, got)
		}
	}
}

// TestExpandedCell_FormulaFitsEverySize: the formula's line was drawn over
// the width below 9 columns, and pushed the screen past its height.
func TestExpandedCell_FormulaFitsEverySize(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	m.handleKey(key("G"))
	m.handleKey(key("$"))
	m.handleKey(key("V"))
	resize(m, 80, 24)
	if got, want := screenLines(m)[0], "formula: =B1+50"; got != want {
		t.Fatalf("the first line is %q, want %q", got, want)
	}
	for height := 1; height <= 5; height++ {
		for width := 1; width <= 40; width++ {
			resize(m, width, height)
			lines := screenLines(m)
			if len(lines) != height {
				t.Fatalf("%dx%d: %d lines drawn", width, height, len(lines))
			}
			for _, l := range lines {
				if w := layout.Width(l); w > width {
					t.Errorf("%dx%d: %q is %d cells", width, height, l, w)
				}
			}
			if width >= 3 && !strings.Contains(strings.Join(lines, "\n"), "150") {
				t.Errorf("%dx%d: no value on the screen: %q", width, height, lines)
			}
		}
	}
}

// TestExpandedCell_UnavailableFitsEverySize: the notice for a row that
// can't be read any more, its file having been cut short.
func TestExpandedCell_UnavailableFitsEverySize(t *testing.T) {
	m := openCutShort(t)
	resize(m, 80, 24)
	m.handleKey(key("V"))
	cutTo(t, "t.csv", "")
	want := []string{"(cell unavailable)", "", "press any other key to go back"}
	if got := screenLines(m); strings.Join(got[:3], "\n") != strings.Join(want, "\n") {
		t.Fatalf("80x24: %q", got)
	}
	for height := 1; height <= 5; height++ {
		for width := 1; width <= 40; width++ {
			resize(m, width, height)
			lines := screenLines(m)
			if len(lines) > height {
				t.Errorf("%dx%d: %d lines drawn", width, height, len(lines))
			}
			for _, l := range lines {
				if w := layout.Width(l); w > width {
					t.Errorf("%dx%d: %q is %d cells", width, height, l, w)
				}
			}
		}
	}
}

// TestScreensFit_AmbiguousIsWide: the same where "←" and "…" take 2 cells.
func TestScreensFit_AmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	TestHelp_FitsEveryWidth(t)
	TestHelp_NarrowScreenLosesNoWord(t)
	TestHelp_LongNamesStayReadable(t)
	TestExpandedCell_LastLineSaysHowToGoBack(t)
	TestExpandedCell_FormulaFitsEverySize(t)
}
