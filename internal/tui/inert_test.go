package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
)

// conceal and osc52 are terminal commands planted in file contents and
// names: SGR 8 hides the text after it, OSC 52 sets the clipboard.
// csvless's own styling uses neither, so finding them in a frame means
// file text reached the terminal as commands.
const (
	conceal = "\x1b[8mHIDDEN\x1b[0m"
	osc52   = "\x1b]52;c;Zm9v\x07"
)

func checkInert(t *testing.T, where, frame string) {
	t.Helper()
	for _, cmd := range []string{"\x1b[8m", "\x1b]52", "\x07"} {
		if strings.Contains(frame, cmd) {
			t.Errorf("%s: the frame carries %q from the file to the terminal:\n%q", where, cmd, frame)
		}
	}
}

// TestView_FileTextNeverReachesTheTerminalAsCommands covers every place a
// cell value, file name or message built from them is drawn. The grid
// turned only line breaks and tabs into spaces, and other places did not
// even that, so an ESC sequence in a file was obeyed by the terminal.
func TestView_FileTextNeverReachesTheTerminalAsCommands(t *testing.T) {
	t.Run("grid and header", func(t *testing.T) {
		m := newTestModel(t, osc52+",b\n"+conceal+",x\n")
		checkInert(t, "grid", m.View().Content)
	})
	t.Run("expanded cell", func(t *testing.T) {
		m := newTestModel(t, "a\n"+conceal+"\n")
		m.Update(key("V"))
		checkInert(t, "V", m.View().Content)
	})
	t.Run("file name in the footer and help", func(t *testing.T) {
		m := New("a"+conceal+osc52+".csv", "a.csv", openTestFile(t, "a\n1\n"), true, false, false, false)
		m.width, m.height = 120, 10
		checkInert(t, "footer", m.View().Content)
		m.Update(key("H"))
		checkInert(t, "H", m.View().Content)
	})
	t.Run("status message", func(t *testing.T) {
		m := newTestModel(t, "a\n1\n")
		m.setStatus(statusError, "save failed: open %s: permission denied", "x"+conceal+osc52)
		checkInert(t, "status", m.View().Content)
	})
	t.Run("most frequent value in help", func(t *testing.T) {
		m := newTestModel(t, "a\n"+conceal+"\n"+conceal+"\nz\n")
		waitIndexed(t, m)
		m.Update(m.toggleSum()())
		checkInert(t, "profile footer", m.View().Content)
		m.Update(key("H"))
		checkInert(t, "H profile", m.View().Content)
	})
	t.Run("file names as sheets", func(t *testing.T) {
		t.Chdir(t.TempDir())
		paths := []string{"one" + conceal + ".csv", "two" + osc52 + ".csv"}
		for _, p := range paths {
			if err := os.WriteFile(p, []byte("a\n1\n"), 0o644); err != nil {
				t.Skipf("this file system refuses the name: %v", err)
			}
		}
		set, err := fileset.Open(paths, csvindex.Options{}, func(*csvindex.File) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = set.Close() })
		m := NewFiles(set, true, false, false)
		m.width, m.height = 120, 10
		checkInert(t, "footer", m.View().Content)
		m.Update(key("g")) // shows the tab strip
		checkInert(t, "tab strip", m.View().Content)
		m.Update(key("H"))
		checkInert(t, "H file list", m.View().Content)
	})
	t.Run("formula banner", func(t *testing.T) {
		m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
		m.Update(editorFinishedMsg{row: 0, col: 0, original: "1", value: `="` + conceal + `"`})
		settlePreview(t, m)
		m.Update(key("V"))
		checkInert(t, "V formula", m.View().Content)
	})
	t.Run("overwrite question", func(t *testing.T) {
		m := newTestStdinModel(t, "a\n1\n")
		m.width = 400
		path := filepath.Join(t.TempDir(), "abc\u202ecsv.txt") // typed or pasted into the save prompt
		if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if saveVia(m, path); m.mode != modeConfirmOverwrite {
			t.Fatalf("the save prompt did not ask (mode %v)", m.mode)
		}
		if frame := m.View().Content; strings.ContainsRune(frame, 0x202e) || !strings.Contains(frame, "csv.txt") {
			t.Errorf("the overwrite question carries a raw right-to-left override, or no name: %q", frame)
		}
	})
	t.Run("overwrite question, symlink target", func(t *testing.T) {
		m := newTestStdinModel(t, "a\n1\n")
		m.width = 400
		dir := t.TempDir()
		target := filepath.Join(dir, "t"+conceal+osc52+".csv")
		if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
			t.Skipf("a file name with control characters: %v", err)
		}
		link := filepath.Join(dir, "link.csv")
		symlink(t, target, link)
		if saveVia(m, link); m.mode != modeConfirmOverwrite {
			t.Fatalf("the save prompt did not ask (mode %v)", m.mode)
		}
		frame := m.View().Content
		if !strings.Contains(frame, "HIDDEN") {
			t.Fatalf("the question does not show the link's target:\n%q", frame)
		}
		checkInert(t, "overwrite question", frame)
	})
	t.Run("changed-on-disk question", func(t *testing.T) {
		probe := filepath.Join(t.TempDir(), "c"+conceal+osc52+".csv")
		if err := os.WriteFile(probe, []byte("h\n"), 0o644); err != nil {
			t.Skipf("a file name with control characters: %v", err)
		}
		path, m := newTestModelAt(t, "c"+conceal+osc52+".csv", "h\na\nb\n")
		replaceFile(t, path, "h\nOTHER\nb\n")
		_, save := m.Update(editorFinishedMsg{row: 1, col: 0, original: "b", value: "EDIT"})
		runCmd(t, m, save)
		if m.handleKey(key("w")); m.mode != modeConfirmConflict {
			t.Fatalf("w did not ask about the change on disk (mode %v)", m.mode)
		}
		m.width = 400 // the name comes last; a narrow footer cuts it off
		frame := m.View().Content
		if !strings.Contains(frame, "HIDDEN") {
			t.Fatalf("the question does not show the file's name:\n%q", frame)
		}
		checkInert(t, "conflict question", frame)
	})
}

func waitIndexed(t *testing.T, m *Model) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never finished indexing")
		}
	}
	m.indexingDone = true
}
