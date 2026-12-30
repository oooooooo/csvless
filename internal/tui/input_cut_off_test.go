package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
)

// cutOffModel shows piped input that stopped early for why, or all of it
// if why is nil.
func cutOffModel(t *testing.T, why error) *Model {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.csv")
	if err := os.WriteFile(path, []byte("id,n\na,1\nb,2\nc"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)
	f, err := csvindex.OpenGrowing(path, done, csvindex.Options{InputErr: func() error { return why }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	m := New("(stdin)", "", f, false, false, false, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 100, 8
	m.Update(tickMsg(time.Now()))
	return m
}

func lastLine(m *Model) string {
	lines := strings.Split(stripANSI(m.View().Content), "\n")
	return lines[len(lines)-1]
}

var errDiskFull = errors.New("no space left on device")

func TestInputCutOff_StaysOnScreen(t *testing.T) {
	m := cutOffModel(t, errDiskFull)
	want := "input cut off: no space left on device"
	for _, k := range []string{"", "j", "l", "G"} {
		if k != "" {
			m.handleKey(key(k))
		}
		if got := lastLine(m); !strings.Contains(got, want) {
			t.Errorf("after %q the footer is %q, want %q in it", k, got, want)
		}
	}
	pressAndWait(m, key("S"))
	if got := lastLine(m); m.sumCol < 0 || !strings.Contains(got, "input cut off") {
		t.Errorf("with the profile on, the footer is %q", got)
	}
	m.handleKey(key("H"))
	m.height = 200
	if got := stripANSI(m.View().Content); !strings.Contains(got, want) {
		t.Errorf("the help doesn't say %q:\n%s", want, got)
	}
}

func TestInputCutOff_FitsANarrowScreen(t *testing.T) {
	for _, sum := range []bool{false, true} {
		m := cutOffModel(t, errDiskFull)
		if sum {
			pressAndWait(m, key("S"))
		}
		for width := 1; width <= 100; width++ {
			m.width = width
			got := lastLine(m)
			if w := layout.Width(got); w > width {
				t.Errorf("sum %v, width %d: the footer is %d wide: %q", sum, width, w, got)
			}
			if width >= len("input cut off")+2 && !strings.Contains(got, "input cut off") {
				t.Errorf("sum %v, width %d: footer %q", sum, width, got)
			}
		}
	}
}

// TestInputCutOff_SaveSaysSoFirst: before anything is written, on its own
// and on the way out.
func TestInputCutOff_SaveSaysSoFirst(t *testing.T) {
	for _, quitting := range []bool{false, true} {
		m := cutOffModel(t, errDiskFull)
		out := filepath.Join(t.TempDir(), "out.csv")
		if err := os.WriteFile(out, []byte("whole\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if quitting {
			m.overlay.Set(0, 0, "x")
			m.dirty = true
			m.handleKey(key("q"))
		}
		m.handleKey(key("w"))
		if got := lastLine(m); !strings.HasPrefix(got, "input cut off; save to: ") {
			t.Errorf("quitting %v: the prompt is %q", quitting, got)
		}
		m.width = 200
		typeKeys(m, out)
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		if got := stripANSI(m.View().Content); m.mode != modeConfirmOverwrite || !strings.Contains(got, "input cut off, file exists: "+out) {
			t.Errorf("quitting %v: the question is\n%s", quitting, got)
		}
		if b, _ := os.ReadFile(out); string(b) != "whole\n" {
			t.Errorf("quitting %v: written before the answer", quitting)
		}
		pressAndWait(m, key("y"))
		if b, _ := os.ReadFile(out); !strings.HasSuffix(string(b), "b,2\nc") {
			t.Errorf("quitting %v: saved %q", quitting, b)
		}
	}
}

// TestInputCutOff_QuestionOnASmallScreen: with the file's name and the
// keys, wherever the three fit.
func TestInputCutOff_QuestionOnASmallScreen(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("out.csv", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{60, 3}, {30, 8}, {40, 8}, {52, 3}} {
		m := cutOffModel(t, errDiskFull)
		m.width, m.height = size[0], size[1]
		m.handleKey(key("w"))
		typeKeys(m, "out.csv")
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		got := stripANSI(m.View().Content)
		for _, want := range []string{"input cut off", "out.csv", "y: overwrite, other: cancel"} {
			if m.mode != modeConfirmOverwrite || !strings.Contains(got, want) {
				t.Errorf("%v: no %q in\n%s", size, want, got)
			}
		}
	}
}

// TestInputCutOff_HelpScrolled: the help says so however far it is
// scrolled, on its last line.
func TestInputCutOff_HelpScrolled(t *testing.T) {
	for _, size := range [][2]int{{80, 3}, {80, 8}, {30, 8}, {23, 2}} {
		m := cutOffModel(t, errDiskFull)
		m.width, m.height = size[0], size[1]
		m.handleKey(key("H"))
		for _, k := range []string{"j", "G"} {
			got := lastLine(m)
			if !strings.Contains(got, "input cut off") || !strings.HasSuffix(got, ": back") || layout.Width(got) > size[0] {
				t.Errorf("%v before %q: %q", size, k, got)
			}
			m.handleKey(key(k))
		}
		if got := lastLine(m); !strings.Contains(got, "input cut off") {
			t.Errorf("%v at the end: %q", size, got)
		}
	}
}

func TestInputCutOff_NotWhenAllOfItCame(t *testing.T) {
	m := cutOffModel(t, nil)
	if got := stripANSI(m.View().Content); strings.Contains(got, "cut off") {
		t.Errorf("the screen says so:\n%s", got)
	}
	m.handleKey(key("w"))
	if got := lastLine(m); !strings.HasPrefix(got, "save to: ") {
		t.Errorf("the prompt is %q", got)
	}
}
