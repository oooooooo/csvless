package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
)

// TestLowScreen_PromptIsTheLastLine: a screen too low for the grid and the
// prompt drew the grid, and the cursor on it (#58).
func TestLowScreen_PromptIsTheLastLine(t *testing.T) {
	for _, p := range promptsToOpen {
		for height := 1; height <= 3; height++ {
			m := p.open(t)
			m.input.SetValue("")
			resize(m, 40, height)
			typeKeys(m, "abc")
			lines, cursor := screenLines(m), m.View().Cursor
			if len(lines) != height {
				t.Fatalf("%s, height %d: %d lines drawn", p.name, height, len(lines))
			}
			if last := lines[height-1]; !strings.Contains(last, m.input.Prompt+"abc") || cursor.Y != height-1 {
				t.Errorf("%s, height %d: last line %q, cursor on line %d", p.name, height, last, cursor.Y)
			}
		}
	}
}

// TestLowScreen_BorderLeavesRoom: the border's three lines are left out
// where they would take the place of the header, a row or the footer.
func TestLowScreen_BorderLeavesRoom(t *testing.T) {
	for height := 1; height <= 8; height++ {
		m := newTestModel(t, "a,b\n1,2\n3,4\n")
		m.border = true
		resize(m, 40, height)
		typeKeys(m, "/abc")
		screen := strings.Join(screenLines(m), "\n")
		if got, want := strings.Contains(screen, "┌"), height >= 6; got != want {
			t.Errorf("height %d: border drawn %v, want %v:\n%s", height, got, want, screen)
		}
		if want := "a b\n"; height >= 3 && height < 6 && !strings.HasPrefix(screen, want) {
			t.Errorf("height %d: no header on top:\n%s", height, screen)
		}
	}
}

// TestLowScreen_HalfPageMoves: half of one row was no row, so d and u did
// nothing. less moves at least one line.
func TestLowScreen_HalfPageMoves(t *testing.T) {
	for height := 1; height <= 4; height++ {
		m := newTestModel(t, "a,b\n1,2\n3,4\n5,6\n")
		resize(m, 40, height)
		m.handleKey(key("d"))
		if m.row != 1 {
			t.Errorf("height %d: d moves to row %d, want 1", height, m.row)
		}
		m.handleKey(key("u"))
		if m.row != 0 {
			t.Errorf("height %d: u moves back to row %d, want 0", height, m.row)
		}
	}
	for _, open := range []string{"H", "V"} {
		for height := 1; height <= 2; height++ {
			m := newTestModel(t, "a\n\"l1\nl2\nl3\nl4\"\n")
			resize(m, 40, height)
			m.handleKey(key(open))
			top := screenLines(m)[0]
			m.handleKey(key("d"))
			if screenLines(m)[0] == top {
				t.Errorf("%s, height %d: d doesn't scroll", open, height)
			}
			m.handleKey(key("u"))
			if got := screenLines(m)[0]; got != top {
				t.Errorf("%s, height %d: u scrolls to %q, want %q", open, height, got, top)
			}
		}
	}
}

// TestLowScreen_EveryScreenFits: no screen draws more or fewer lines than
// the terminal has, and heights 1 and 2 keep the last line of height 3,
// where the footer, the prompt or the question is.
func TestLowScreen_EveryScreenFits(t *testing.T) {
	type screen struct {
		name string
		open func(t *testing.T) *Model
	}
	press := func(content string, keys ...string) func(*testing.T) *Model {
		return func(t *testing.T) *Model {
			m := newTestModel(t, content)
			for _, k := range keys {
				m.handleKey(key(k))
			}
			return m
		}
	}
	screens := []screen{
		{"grid", press("a,b\n1,2\n3,4\n")},
		{"last row", press("a,b\n1,2\n3,4\n", "G")},
		{"header alone", press("a,b\n")},
		{"empty file", press("")},
		{"no header", func(t *testing.T) *Model { return newTestModelNoHeader(t, "1,2\n3,4\n") }},
		{"message", func(t *testing.T) *Model {
			m := newTestModel(t, "a,b\n1,2\n")
			m.setStatus(statusError, "something failed")
			return m
		}},
		{"column profile", func(t *testing.T) *Model {
			m := newTestModel(t, "a,b\n1,2\n")
			sumFor(t, m, 0)
			return m
		}},
		{"sheet tabs", func(t *testing.T) *Model {
			m := manySheetTestWorkbookModel(t, 3)
			m.handleKey(key("g"))
			return m
		}},
		{"quit question", func(t *testing.T) *Model {
			m := newTestModel(t, "a,b\n1,2\n")
			m.overlay.Set(0, 0, "edited")
			m.dirty = true
			m.handleKey(key("q"))
			return m
		}},
	}
	for _, p := range promptsToOpen {
		screens = append(screens, screen{"prompt: " + p.name, p.open})
	}
	for _, v := range questionVariants() {
		screens = append(screens, screen{v.name, func(t *testing.T) *Model { return openQuestion(t, v, "sales.csv") }})
	}
	for _, s := range screens {
		t.Run(s.name, func(t *testing.T) {
			m := s.open(t)
			for _, border := range []bool{false, true} {
				m.border = border
				resize(m, 80, 3)
				bottom := screenLines(m)[2]
				if bottom == "" {
					t.Errorf("border %v: nothing on the last line", border)
				}
				for height := 1; height <= 10; height++ {
					resize(m, 80, height)
					lines := screenLines(m)
					if len(lines) != height {
						t.Errorf("border %v, height %d: %d lines drawn", border, height, len(lines))
					}
					if last := lines[len(lines)-1]; height < 3 && last != bottom {
						t.Errorf("border %v, height %d: last line %q, want %q", border, height, last, bottom)
					}
				}
			}
		})
	}
}

// TestLowScreen_ShowsTheCursorsRow: above the footer, wherever the keys and
// a resize take it.
func TestLowScreen_ShowsTheCursorsRow(t *testing.T) {
	m := newTestModel(t, "n\nr1\nr2\nr3\nr4\nr5\nr6\n")
	for _, height := range []int{2, 3, 2, 9, 2} {
		resize(m, 40, height)
		for _, step := range []struct{ key, row string }{
			{"<", "r1"}, {"j", "r2"}, {"f", ""}, {"G", "r6"}, {"k", "r5"}, {"u", ""},
		} {
			m.handleKey(key(step.key))
			want := step.row
			if want == "" {
				want = fmt.Sprintf("r%d", m.row+1)
			}
			if above := screenLines(m)[:height-1]; !slices.Contains(above, want) {
				t.Errorf("height %d, after %s: %q, want %s", height, step.key, above, want)
			}
		}
	}
}

// TestHeaderError_FitsEveryScreen: the notice in place of a grid whose
// header can't be read was cut at the right.
func TestHeaderError_FitsEveryScreen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := openWithOptions(t, path, csvindex.Options{Delimiter: '"'}, false)
	resize(m, 30, 10)
	if got, want := strings.Join(screenLines(m), " "), "error reading header: csv: invalid field or comment delimiter"; got != want {
		t.Errorf("30 columns: %q, want %q", got, want)
	}
	for height := 1; height <= 5; height++ {
		for width := 1; width <= 70; width++ {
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
