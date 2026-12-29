package main

import (
	"bytes"
	"fmt"
	"io"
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

// widthProbe draws text and "b" over "zz" and then, once told to, text and
// "X". switched gets a value once the renderer has been told how to measure.
type widthProbe struct {
	text     string
	changed  bool
	switched chan struct{}
}

type changeMsg struct{}

func (p *widthProbe) Init() tea.Cmd { return nil }

func (p *widthProbe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case changeMsg:
		p.changed = true
		return p, tea.Quit
	case tea.ModeReportMsg: // Bubble Tea has acted on it by now
		select {
		case p.switched <- struct{}{}:
		default:
		}
	}
	return p, nil
}

func (p *widthProbe) View() tea.View {
	if p.changed {
		return tea.NewView(p.text + "X\nzz")
	}
	return tea.NewView(p.text + "b\nzz")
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
	return screenRows(out, row+1, 20)[row]
}

// onTestTerminal has a program write to out for a terminal of width by
// height cells that no key comes from. Its TERM has none of the shortcuts
// the renderer takes on terminals it knows, such as repeating a character,
// so what it writes is what screenRows can replay, wherever the tests run.
func onTestTerminal(out io.Writer, width, height int) []tea.ProgramOption {
	return []tea.ProgramOption{
		tea.WithOutput(out), tea.WithInput(nil), tea.WithWindowSize(width, height),
		tea.WithEnvironment([]string{"TERM=vt100"}),
	}
}

// waitScreen waits until the screen of p, 80 cells by 10, shows all of
// texts. The program redraws only what changed, down to a few cells of a
// line, so its output is replayed onto a screen first: a text that is
// partly there already may not be in the output whole. out is where p
// writes, and done gets what its Run returns.
func waitScreen(t *testing.T, p *tea.Program, out *syncBuffer, done <-chan error, texts ...string) {
	t.Helper()
	shown := func() bool {
		screen := strings.Join(screenRows(out.String(), 10, 80), "\n")
		for _, text := range texts {
			if !strings.Contains(screen, text) {
				return false
			}
		}
		return true
	}
	for deadline := time.Now().Add(5 * time.Second); !shown(); time.Sleep(time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("the program ended before showing %q: %v; output %q", texts, err, out.String())
		default:
		}
		if time.Now().After(deadline) {
			p.Kill()
			t.Fatalf("%q never shown; output %q", texts, out.String())
		}
	}
}

// screenRows is screenRow for the first rows rows of a terminal cols cells
// wide.
func screenRows(out string, rows, cols int) []string {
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
		case seq == "\x1bM": // reverse index: up a row
			y--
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
			case 'm': // colors
			default:
				// A mode or a query ("\x1b[?25l") moves and draws nothing.
				if ansi.Cmd(p.Command()).Prefix() == 0 {
					panic(fmt.Sprintf("screenRows can't replay %q", seq))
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
	screen := make([]string, rows)
	for row := range screen {
		var b strings.Builder
		for i := range cols {
			if s, ok := grid[[2]int{i, row}]; ok {
				b.WriteString(s)
			} else {
				b.WriteByte(' ')
			}
		}
		screen[row] = strings.TrimRight(b.String(), " ")
	}
	return screen
}

// TestNewProgram_LaysOutCellsAtGraphemeWidth checks that the renderer's
// cell model counts characters of several runes as layout.Width does and as
// terminals draw them. Bubble Tea's own default (ansi.WcWidth) counts the
// family as 6 cells, not 2, so it takes a row that fills the screen for one
// too long and leaves its end out: the footer of a file so named lost the
// cell name at its right end.
func TestNewProgram_LaysOutCellsAtGraphemeWidth(t *testing.T) {
	for _, prefix := range []string{
		"\u2618\uFE0F",
		"\U0001F468\u200D\U0001F469\u200D\U0001F467",
		"\U0001F44D\U0001F3FD",
		"किताब",
	} {
		checkProbeRow(t, prefix)
	}
}

// TestNewProgram_LaysOutAmbiguousCellsAsWideWhenAmbiguousIsWide checks the
// renderer's cell model against layout.Width under RUNEWIDTH_EASTASIAN=1,
// where both count "…" as 2 cells: a model that counted more would leave
// the end of a full row out.
func TestNewProgram_LaysOutAmbiguousCellsAsWideWhenAmbiguousIsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	checkProbeRow(t, "\u2026")
}

// checkProbeRow runs widthProbe with prefix and as many letters as fill the
// row, and checks that its update shows to the last cell.
func checkProbeRow(t *testing.T, prefix string) {
	t.Helper()
	var out syncBuffer
	text := prefix + strings.Repeat("a", 19-layout.Width(prefix))
	switched := make(chan struct{}, 1)
	p := newProgram(&widthProbe{text: text, switched: switched},
		onTestTerminal(&out, 20, 3)...)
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
		// newProgram's switch comes from a goroutine of its own. If it
		// never comes, the row shows what is lost without it.
		select {
		case <-switched:
		case <-time.After(5 * time.Second):
		}
		p.Send(changeMsg{})
	}()
	if _, err := p.Run(); err != nil {
		t.Fatalf("%v: %q", err, out.String())
	}
	if got, want := screenRow(t, out.String(), 0), text+"X"; got != want {
		t.Errorf("row 0 = %q, want %q; output %q", got, want, out.String())
	}
}
