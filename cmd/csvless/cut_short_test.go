package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/testenv"
	"github.com/oooooooo/csvless/internal/tui"
)

// TestProgram_AsksToReopenAFileCutShort runs csvless on t.csv while
// another program cuts it short. Drawing a row past the cut killed the
// process with SIGBUS and left the terminal raw. Now the program asks to
// reopen, though the cut was found while drawing the screen, with no key
// or job left to wake it; "y" shows the file as it is now, a cut of that
// file asks again the same way, and "q" quits.
func TestProgram_AsksToReopenAFileCutShort(t *testing.T) {
	// The footer can show the last 40 cells of the path when the question
	// is drawn over it. This name puts the "eopen" of "Reopen" where the
	// question's "y: reopen" has it, and those cells are then not drawn
	// again; t.TempDir's own name, a random number in it, did so now and
	// then.
	dir := filepath.Join(t.TempDir(), "ToReopen"+strings.Repeat("x", 25))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "t.csv")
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
		onTestTerminal(&out, 80, 10)...)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	waitFor := func(text string) {
		t.Helper()
		waitScreen(t, p, &out, done, text)
	}
	press := func(k string) { p.Send(tea.KeyPressMsg{Text: k, Code: []rune(k)[0]}) }
	cut := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			testenv.SkipIfMapped(t, err)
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
		cut(content)
		for _, k := range []string{"3", "0", "0", "0", "0", "G"} {
			press(k)
		}
	}

	waitFor("name0")
	// The index poll stops only once the file is indexed.
	for deadline := time.Now().Add(5 * time.Second); !file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("t.csv never indexed")
		}
	}
	cutWhenIdle("id,name\n7,seven\n")
	waitFor("y: reopen")
	cut(rows("new"))
	press("y")
	waitFor("new0")

	cutWhenIdle("")
	waitFor("y: reopen")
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

// TestProgram_ReopenGuessesTheHeaderAgain is "y" to the reopen question
// with one file open: whether row 0 is a header is guessed from what the
// file holds now, as with several files. With the answer for the old
// contents, the first row of data stood as the header, out of every count.
// -header, when given, stays in force.
func TestProgram_ReopenGuessesTheHeaderAgain(t *testing.T) {
	var rows strings.Builder
	for i := range 40000 {
		fmt.Fprintf(&rows, "%d,%d\n", 100000+i, i)
	}
	const labels, data = "id,name\n101,x\n102,y\n", "101,55\n102,66\n103,77\n"
	for _, tc := range []struct {
		name, before, after string
		noHeader, headerSet bool
		grid, position      string // on the screen
	}{
		{"a header, then none", "id,name\n" + rows.String(), data, false, false, "col 1 col 2\n101 55\n102 66\n103 77", "1/3:1"},
		{"none, then a header", rows.String(), labels, false, false, "id name\n101 x\n102 y", "1/2:1"},
		{"a quote out of place in the new row 0", "id,name\n" + rows.String(), "101,5\"\n102,66\n103,77\n", false, false, "col 1 col 2\n101 5\"\n102 66\n103 77", "1/3:1"},
		{"a header still", "id,name\n" + rows.String(), labels, false, false, "id name\n101 x\n102 y", "1/2:1"},
		{"-header", "id,name\n" + rows.String(), data, false, true, "101 55\n102 66\n103 77", "1/2:1"},
		{"-header=false", rows.String(), labels, true, true, "col 1 col 2\nid name\n101 x\n102 y", "1/3:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.csv")
			if err := os.WriteFile(path, []byte(tc.before), 0o644); err != nil {
				t.Fatal(err)
			}
			file, err := csvindex.Open(path, csvindex.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			for deadline := time.Now().Add(5 * time.Second); !file.Indexed(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("t.csv never indexed")
				}
			}
			m := fileModel(path, file, true, false, tc.noHeader, tc.headerSet, false)
			t.Cleanup(func() { m.Close(context.Background()) })
			size := tea.WindowSizeMsg{Width: 80, Height: 10}
			press := func(k string) string {
				m.Update(tea.KeyPressMsg{Text: k, Code: []rune(k)[0]})
				_ = m.View()   // where a cut is found
				m.Update(size) // and any message asks about it
				return ansi.Strip(m.View().Content)
			}
			m.Update(size)
			if err := os.WriteFile(path, []byte(tc.after), 0o644); err != nil {
				testenv.SkipIfMapped(t, err)
				t.Fatal(err)
			}
			if screen := press("G"); !strings.Contains(screen, "y: reopen") {
				t.Fatalf("the screen doesn't ask to reopen:\n%s", screen)
			}
			var got []string
			for _, line := range strings.Split(press("y"), "\n") {
				if line = strings.Join(strings.Fields(line), " "); line != "" {
					got = append(got, line)
				}
			}
			// "1/2+:1" is the count while the file is still being indexed.
			if len(got) == 0 || !strings.Contains(strings.Replace(got[len(got)-1], "+:", ":", 1), tc.position) {
				t.Errorf("the footer doesn't say %s: %q", tc.position, got)
			}
			if grid := strings.Join(got[:max(len(got)-1, 0)], "\n"); grid != tc.grid {
				t.Errorf("reopened, the grid is\n%s\nwant\n%s", grid, tc.grid)
			}
		})
	}
}
