package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/tui"
)

// TestProgram_ShowsAFileOfBlankLines runs csvless on a file whose every
// line is blank, with -header=true, -header=false, and its header
// detected, as runFile does. The program died of a panic drawing the
// first screen; now it shows one column, "col 1", and the footer counts
// the rows below the header (a file of the header alone has none, and
// names no cell: "0/0:1"). G takes the cursor to the last row; l, then $, keep it on the
// one column while k and j move it a row; and "q" quits.
func TestProgram_ShowsAFileOfBlankLines(t *testing.T) {
	for _, c := range []struct {
		content             string
		noHeader, headerSet bool
		footer, last, up    string // up is the place one row above last
	}{
		{"\n", false, false, "1/1:1 A1 All", "", ""},
		{"\r\n", false, false, "1/1:1 A1 All", "", ""},
		{"\n\n\n", false, false, "1/3:1 A1 All", "3/3:1 A3", "2/3:1 A2"},
		{"\n\n\n", false, true, "1/2:1 A2 All", "2/2:1 A3", "1/2:1 A2"},
		{"\n\n\n", true, true, "1/3:1 A1 All", "3/3:1 A3", "2/3:1 A2"},
		{"\n", false, true, "0/0:1 All", "", ""},
	} {
		content := c.content
		t.Run(fmt.Sprintf("%q/noHeader=%v,set=%v", content, c.noHeader, c.headerSet), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "blank.csv")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			file, err := csvindex.Open(path, csvindex.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			noHeader := resolveHeader(file, c.noHeader, c.headerSet)

			var out syncBuffer
			p := newProgram(tui.New(path, path, file, true, false, noHeader, false),
				tea.WithOutput(&out), tea.WithInput(nil), tea.WithWindowSize(80, 10))
			done := make(chan error, 1)
			go func() {
				_, err := p.Run()
				done <- err
			}()
			// waitFor waits until the screen shows all of texts. The
			// program redraws only what changed, down to a few cells of
			// a line, so the output is replayed onto a screen first.
			waitFor := func(texts ...string) {
				t.Helper()
				shown := func() bool {
					var screen strings.Builder
					for row := range 10 {
						screen.WriteString(screenRowOf(out.String(), row, 80) + "\n")
					}
					for _, text := range texts {
						if !strings.Contains(screen.String(), text) {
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
			waitFor("col 1", c.footer)
			// press sends keys and, unless want is "", waits for the
			// footer to show want. A file of one row has nowhere to
			// move: its screen stays as it is.
			press := func(want string, keys ...string) {
				t.Helper()
				for _, k := range keys {
					p.Send(tea.KeyPressMsg{Text: k, Code: []rune(k)[0]})
				}
				if want != "" {
					waitFor(want)
				}
			}
			press(c.last, "G")
			press(c.up, "l", "k")
			press(c.last, "$", "j")
			p.Send(tea.KeyPressMsg{Text: "q", Code: 'q'})
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("the program ended with %v; output %q", err, out.String())
				}
			case <-time.After(5 * time.Second):
				p.Kill()
				t.Fatal("q didn't quit")
			}
		})
	}
}
