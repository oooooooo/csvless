package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/csvindex"
)

const onlyBOM = "\xef\xbb\xbf"

// openContent opens a file holding content, with row 0 as data if noHeader.
func openContent(t *testing.T, content string, noHeader bool) (path string, m *Model) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m = openWithOptions(t, path, csvindex.Options{}, noHeader)
	m.indexingDone = true
	resize(m, 80, 10)
	return path, m
}

// TestEmptyFile_ShowsAnEmptyGrid opens files with no row at all. The screen
// was "error reading header: row 0 out of range (have 0)" alone; it is the
// grid of one column that a file of one blank line has, with its footer.
func TestEmptyFile_ShowsAnEmptyGrid(t *testing.T) {
	for _, content := range []string{"", onlyBOM} {
		for _, noHeader := range []bool{false, true} {
			for _, border := range []bool{false, true} {
				t.Run(fmt.Sprintf("%q/noHeader=%v/border=%v", content, noHeader, border), func(t *testing.T) {
					_, m := openContent(t, content, noHeader)
					m.border = border
					view := viewText(t, m)
					if !strings.Contains(view, "col 1") || strings.Contains(view, "col 2") {
						t.Errorf("want the one column \"col 1\":\n%s", view)
					}
					assertFooter(t, view, "0/0:1")

					_, blank := openContent(t, "\n", false)
					blank.border = border
					// From 7: below, -border is wider than the screen on any file (#7).
					for width := 7; width <= 100; width++ {
						for height := 1; height <= 9; height++ {
							resize(m, width, height)
							resize(blank, width, height)
							lines := strings.Split(m.View().Content, "\n")
							if want := len(strings.Split(blank.View().Content, "\n")); len(lines) != want {
								t.Fatalf("%dx%d: %d lines, want %d", width, height, len(lines), want)
							}
							for _, l := range lines {
								if w := ansi.StringWidth(l); w > width {
									t.Fatalf("%dx%d: a line of %d: %q", width, height, w, l)
								}
							}
						}
					}
				})
			}
		}
	}
}

// TestEmptyFile_EveryKey presses each key on an empty file: the grid is
// back after it, and the file as it was.
func TestEmptyFile_EveryKey(t *testing.T) {
	setForTest(t, &clipboardWrite, func(context.Context, string) error { t.Error("something was copied"); return nil })
	setForTest(t, &clipboardRead, func(context.Context) (string, error) { return "EDIT", nil })
	for _, noHeader := range []bool{false, true} {
		for _, keys := range []string{"j", "k", "h", "l", "f", "b", "d", "u", "g", "G", "0", "$", "5G", "v", "V", "U", "y", "p", "s", "S", "w", "n", "N", "H"} {
			t.Run(fmt.Sprintf("%s/noHeader=%v", keys, noHeader), func(t *testing.T) {
				path, m := openContent(t, "", noHeader)
				var cmd tea.Cmd
				for _, k := range keys {
					_, cmd = m.handleKey(key(string(k)))
				}
				if cmd != nil && keys != "g" { // g waits for a second key
					runCmd(t, m, cmd)
				}
				m.View()
				if m.mode == modeHelp {
					m.handleKey(key("x"))
				}
				view := viewText(t, m)
				if m.mode != modeNormal || strings.Contains(view, "error reading") || strings.Contains(view, "failed") {
					t.Errorf("mode %v:\n%s", m.mode, view)
				}
				if m.row != 0 || m.col != 0 {
					t.Errorf("the cursor is at %d,%d", m.row, m.col)
				}
				if got := readFile(t, path); got != "" {
					t.Errorf("the file holds %q", got)
				}
			})
		}
	}
}

// TestEmptyFile_SearchAndFilter find nothing.
func TestEmptyFile_SearchAndFilter(t *testing.T) {
	for _, k := range []string{"/", "?", "&"} {
		_, m := openContent(t, "", false)
		m.handleKey(key(k))
		m.input.SetValue("x")
		if _, cmd := m.handleKey(keyEnter()); cmd != nil {
			runCmd(t, m, cmd)
		}
		if view := viewText(t, m); !strings.Contains(view, "col 1") || m.searching || m.filtering {
			t.Errorf("%s:\n%s", k, view)
		}
	}
}

// TestEmptyFile_Saves: "w" with row 0 taken for a header failed with "row 0
// unavailable for save". The file stays as it was, its BOM included.
func TestEmptyFile_Saves(t *testing.T) {
	for _, content := range []string{"", onlyBOM} {
		for _, noHeader := range []bool{false, true} {
			path, m := openContent(t, content, noHeader)
			_, cmd := m.handleKey(key("w"))
			runCmd(t, m, cmd)
			if m.statusKind == statusError || readFile(t, path) != content {
				t.Errorf("%q, noHeader=%v: status %q, the file holds %q", content, noHeader, m.statusMsg, readFile(t, path))
			}
		}
	}
}

// TestEmptyFile_RowsArriving: a file with no row found yet shows the empty
// grid, and its header once there is one. The rows found later are another
// file's here, put in its place.
func TestEmptyFile_RowsArriving(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	none, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = none.Close() })
	m := New(path, path, none, true, false, false, false)
	resize(m, 80, 10)
	assertOneColumn(t, viewText(t, m))

	_, later := openContent(t, "name,n\nfoo,1\n", false)
	m.file = later.file
	m.rowsChanged()
	view := viewText(t, m)
	if first := strings.Split(view, "\n")[0]; strings.Join(strings.Fields(first), " ") != "name n" {
		t.Errorf("the header line is %q:\n%s", first, view)
	}
}

// TestEmptyFile_SheetWithNoCell switches to an xlsx sheet with no cell.
func TestEmptyFile_SheetWithNoCell(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"data":  {{"a", "b"}, {"1", "2"}},
		"empty": {},
	}, []string{"data", "empty"})
	m.View()
	m.switchSheet(1, 1)
	if m.sheetIndex != 1 {
		t.Fatalf("on sheet %d: %s", m.sheetIndex, m.statusMsg)
	}
	view := viewText(t, m)
	assertOneColumn(t, view)
	assertFooter(t, view, "0/0:1")
}

// TestMissingField_IsAnEmptyCell: on a cell its row has no field for, V
// showed "(cell unavailable)" and y failed, though the grid draws it blank
// and v edits it.
func TestMissingField_IsAnEmptyCell(t *testing.T) {
	var copied []string
	setForTest(t, &clipboardWrite, func(_ context.Context, s string) error { copied = append(copied, s); return nil })
	for _, tc := range []struct {
		content  string
		row, col int
		saved    string // after EDIT is pasted into the cell
	}{
		{"a,b\nc\n", 1, 1, "a,b\nc,EDIT\n"},
		{"a,b,c\nd\n", 1, 2, "a,b,c\nd,,EDIT\n"},
		{"a,b\n\n", 1, 0, "a,b\nEDIT\n"},
		{"\n\n", 1, 0, "\nEDIT\n"},
	} {
		t.Run(fmt.Sprintf("%q", tc.content), func(t *testing.T) {
			path, m := openContent(t, tc.content, true)
			m.View()
			m.row, m.col = tc.row, tc.col

			m.handleKey(key("V"))
			lines := strings.Split(viewText(t, m), "\n")
			if m.mode != modeExpandedCell || strings.TrimSpace(lines[0]) != "" || !strings.HasPrefix(lines[len(lines)-1], "line 1-1/1 ") {
				t.Errorf("V shows:\n%s", strings.Join(lines, "\n"))
			}
			m.handleKey(key("x"))

			copied = nil
			pressClipboardKey(t, m, "y")
			if len(copied) != 1 || copied[0] != "" || m.statusKind != statusSuccess {
				t.Errorf("y copied %q: %s", copied, m.statusMsg)
			}

			setForTest(t, &clipboardRead, func(context.Context) (string, error) { return "EDIT", nil })
			runCmd(t, m, pressClipboardKey(t, m, "p"))
			if got := readFile(t, path); got != tc.saved {
				t.Errorf("after p the file holds %q, want %q (%s)", got, tc.saved, m.statusMsg)
			}
		})
	}
}
