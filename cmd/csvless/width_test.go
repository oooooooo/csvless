package main

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/displaywidth"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// widthProbe draws prefix+"ab" over "zz" and then, once told to,
// prefix+"aX": the renderer rewrites only the changed cell, moving the
// cursor there from the end of "zz", so the column X lands in is where the
// renderer's own cell model puts it.
type widthProbe struct {
	prefix  string
	changed bool
}

type changeMsg struct{}

func (p *widthProbe) Init() tea.Cmd { return nil }

func (p *widthProbe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(changeMsg); ok {
		p.changed = true
		return p, tea.Quit
	}
	return p, nil
}

func (p *widthProbe) View() tea.View {
	if p.changed {
		return tea.NewView(p.prefix + "aX\nzz")
	}
	return tea.NewView(p.prefix + "ab\nzz")
}

// syncBuffer lets the test read what the program goroutine writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// screenRow replays out on a minimal terminal that, like herdr, tmux and
// Windows Terminal, advances the cursor by each grapheme's width, and
// returns the text of the given row. Like a terminal set to match
// RUNEWIDTH_EASTASIAN, it draws East Asian Ambiguous characters 2 cells
// wide when layout.AmbiguousWide says so.
func screenRow(t *testing.T, out string, row int) string {
	t.Helper()
	return screenRowOf(out, row, 20)
}

// screenRowOf is screenRow on a terminal cols cells wide.
func screenRowOf(out string, row, cols int) string {
	grid := map[[2]int]string{}
	x, y := 0, 0
	p := ansi.NewParser()
	state := byte(0)
	for len(out) > 0 {
		seq, width, n, newState := ansi.DecodeSequence(out, state, p)
		state = newState
		out = out[n:]
		switch {
		case seq == "\r":
			x = 0
		case seq == "\n":
			// Output that is not a terminal gets no raw mode, and the
			// renderer then counts on the tty turning "\n" into "\r\n".
			x, y = 0, y+1
		case ansi.HasCsiPrefix(seq):
			arg := func(i, def int) int {
				if v, ok := p.Param(i, def); ok && v > 0 {
					return v
				}
				return def
			}
			switch p.Command() {
			case 'A':
				y -= arg(0, 1)
			case 'B':
				y += arg(0, 1)
			case 'C':
				x += arg(0, 1)
			case 'D':
				x -= arg(0, 1)
			case 'G':
				x = arg(0, 1) - 1
			case 'H':
				y, x = arg(0, 1)-1, arg(1, 1)-1
			case 'J': // 0: to the end of the screen, 2: all of it
				for k := range grid {
					if arg(0, 0) == 2 || k[1] > y || k[1] == y && k[0] >= x {
						delete(grid, k)
					}
				}
			case 'K': // 0: to the end of the line, 1: to its start, 2: all of it
				for k := range grid {
					if k[1] == y && (arg(0, 0) == 2 || arg(0, 0) == 1 && k[0] <= x || arg(0, 0) == 0 && k[0] >= x) {
						delete(grid, k)
					}
				}
			}
		case width > 0 || len(seq) > 0 && seq[0] >= 0x20 && seq[0] != 0x7f && !strings.HasPrefix(seq, "\x1b"):
			w := displaywidth.Options{EastAsianWidth: layout.AmbiguousWide()}.String(seq)
			grid[[2]int{x, y}] = seq
			for i := 1; i < w; i++ {
				grid[[2]int{x + i, y}] = ""
			}
			x += w
		}
	}
	var b strings.Builder
	for i := 0; i < cols; i++ {
		if s, ok := grid[[2]int{i, row}]; ok {
			b.WriteString(s)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// TestNewProgram_LaysOutCellsAtGraphemeWidth checks that the renderer's
// cell model counts a VS16 emoji such as "☘️" as the 2 cells that
// layout.Width pads it to and that terminals draw it at. Bubble Tea's own
// default (ansi.WcWidth) counts it as 1, so an update the renderer
// positioned by its model wrote "X" over the "a" next to the emoji and left
// "☘️Xb" on screen.
func TestNewProgram_LaysOutCellsAtGraphemeWidth(t *testing.T) {
	checkProbeRow(t, "\u2618\uFE0F")
}

// TestNewProgram_LaysOutAmbiguousCellsAsWideWhenAmbiguousIsWide checks the
// renderer's cell model against layout.Width under RUNEWIDTH_EASTASIAN=1,
// where both count "…" as 2 cells: a disagreement would put the X of a
// later update one cell off.
func TestNewProgram_LaysOutAmbiguousCellsAsWideWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	checkProbeRow(t, "\u2026")
}

// checkProbeRow runs widthProbe with prefix and checks that its update
// lands right after prefix+"a".
func checkProbeRow(t *testing.T, prefix string) {
	t.Helper()
	var out syncBuffer
	p := newProgram(&widthProbe{prefix: prefix},
		tea.WithOutput(&out), tea.WithInput(nil), tea.WithWindowSize(20, 3))
	go func() {
		// A change made before the first frame is drawn is not a diff.
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(out.String(), "zz") {
			if time.Now().After(deadline) {
				p.Kill()
				return
			}
			time.Sleep(time.Millisecond)
		}
		p.Send(changeMsg{})
	}()
	if _, err := p.Run(); err != nil {
		t.Fatalf("%v: %q", err, out.String())
	}
	if got, want := screenRow(t, out.String(), 0), prefix+"aX"; got != want {
		t.Errorf("row 0 = %q, want %q; output %q", got, want, out.String())
	}
}
