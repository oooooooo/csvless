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

// TestProgram_AsksToReopenAFileCutShort runs csvless on t.csv while
// another program cuts it short. Drawing a row past the cut killed the
// process with SIGBUS and left the terminal raw. Now the program asks to
// reopen, though the cut was found while drawing the screen, with no key
// or job left to wake it; "y" shows the file as it is now, a cut of that
// file asks again the same way, and "q" quits.
func TestProgram_AsksToReopenAFileCutShort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.csv")
	// rows is a file of 40000 rows named prefix0 to prefix39999, about
	// 700 KB.
	rows := func(prefix string) string {
		var b strings.Builder
		b.WriteString("id,name\n")
		for i := range 40000 {
			fmt.Fprintf(&b, "%d,%s%d\n", i, prefix, i)
		}
		return b.String()
	}
	if err := os.WriteFile(path, []byte(rows("name")), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })

	var out syncBuffer
	p := newProgram(tui.New(path, path, file, true, false, false, false),
		tea.WithOutput(&out), tea.WithInput(nil), tea.WithWindowSize(80, 10))
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	// from is how much output came before the step a waitOutput is for.
	from := 0
	waitOutput := func(s string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String()[from:], s); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				p.Kill()
				t.Fatalf("%q never shown; output %q", s, out.String())
			}
		}
	}
	press := func(k string) { p.Send(tea.KeyPressMsg{Text: k, Code: []rune(k)[0]}) }
	cut := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// cutWhenIdle cuts the file once the index poll has stopped, at its
	// first tick after the file is indexed: past three ticks, nothing but
	// the cut can wake the program. 30000G then moves without reading a
	// row, and drawing row 30000, over 400 KB in, finds it: past the page
	// the cut ends in at any page size, which reads as zeros, not a fault.
	cutWhenIdle := func(content string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		from = len(out.String())
		cut(content)
		for _, k := range []string{"3", "0", "0", "0", "0", "G"} {
			press(k)
		}
	}

	waitOutput("name0")
	// The index poll stops only once the file is indexed.
	for deadline := time.Now().Add(5 * time.Second); !file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("t.csv never indexed")
		}
	}
	cutWhenIdle("id,name\n7,seven\n")
	waitOutput("y: reopen")
	from = len(out.String())
	cut(rows("new"))
	press("y")
	waitOutput("new0")

	cutWhenIdle("")
	waitOutput("y: reopen")
	press("q")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("q didn't quit")
	}
}
