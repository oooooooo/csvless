package tui

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestFailedSave_OffersACopy covers a save that fails for its folder, as one
// that can't be written to: "w" only failed again, so the edits could go
// nowhere, and the footer's path left no room for why.
func TestFailedSave_OffersACopy(t *testing.T) {
	for _, width := range []int{80, 40} {
		t.Chdir(t.TempDir())
		if err := os.Mkdir("folder", 0o755); err != nil {
			t.Fatal(err)
		}
		writeSJIS(t, "folder/t.csv", "h\na\n")
		m := openWithOptions(t, "folder/t.csv", csvindex.Options{}, false)
		m.Init()
		resize(m, width, 10)
		failing := true
		setForTest(t, &syncFile, func(*os.File) error {
			if failing {
				return &os.PathError{Op: "sync", Path: "/a/long/path/to/folder/.csvless-save-abcdefg", Err: os.ErrPermission}
			}
			return nil
		})
		runCmd(t, m, typeCell(t, m, "EDIT"))
		last := func(n int) string {
			lines := screenLines(m)
			return strings.Join(lines[len(lines)-n:], "\n")
		}
		want := "t.csv: save failed: permission denied — w to try again or save a copy"
		if width == 40 {
			want = "t.csv: save failed: permission denied"
		}
		if got := last(1); got != want {
			t.Errorf("the footer is %q, want %q", got, want)
		}
		m.Update(key("w"))
		if got, want := last(2), "t.csv\nw: "; !strings.Contains(got, want) || !strings.Contains(got, "c: ") {
			t.Errorf("w asks %q", got)
		}
		pressSave(t, m, "w") // again, and it fails again
		failing = false
		m.Update(key("w"))
		m.Update(key("c"))
		m.input.SetValue("copy.csv")
		pressSave(t, m, "enter")
		if got := readFile(t, "copy.csv"); got != "h\nEDIT\n" {
			t.Errorf("the copy is %q", got)
		}
		if !m.dirty {
			t.Error("a copy counts as saved")
		}
		pressSave(t, m, "w", "w")
		if got := readFile(t, "folder/t.csv"); got != "h\nEDIT\n" || m.dirty {
			t.Errorf("the file is %q, dirty %v (%s)", got, m.dirty, m.statusMsg)
		}
		if _, asked := m.startSaveOrPrompt(); !asked || m.mode != modeNormal {
			t.Errorf("w still asks once a save has landed (mode %v)", m.mode)
		}
	}
}

// TestFailedSave_ForAnotherReason covers a save that fails for its folder and
// then for something else: "w" asked about the folder still.
func TestFailedSave_ForAnotherReason(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "h\na\n")
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	m.Init()
	resize(m, 80, 10)
	why := error(&os.PathError{Op: "sync", Path: "t.csv", Err: os.ErrPermission})
	setForTest(t, &syncFile, func(*os.File) error { return why })
	runCmd(t, m, typeCell(t, m, "EDIT"))
	m.Update(key("w"))
	if m.mode != modeConfirmConflict {
		t.Fatalf("w asks nothing (mode %v, %s)", m.mode, m.statusMsg)
	}
	why = errors.New("something else")
	pressSave(t, m, "w")
	if _, asked := m.startSaveOrPrompt(); !asked || m.mode != modeNormal {
		t.Errorf("w asks about %q after another failure", m.questionFailed)
	}
}

// TestSave_SaysWhatTheFileIsOpenedWith covers an edit that takes away what
// the delimiter or the encoding was told by: the file was read in other
// columns, or as other characters, when it was next opened.
func TestSave_SaysWhatTheFileIsOpenedWith(t *testing.T) {
	for name, tc := range map[string]struct {
		content, value string
		opts           csvindex.Options
		want           string
	}{
		"delimiter":       {"3;4,5\n1,5;2,5\n", "2", csvindex.Options{}, "-d ';'"},
		"named delimiter": {"3;4,5\n1,5;2,5\n", "2", csvindex.Options{Delimiter: ';'}, ""},
		"unchanged":       {"x;y\n3;4,5\n1;2\n", "2", csvindex.Options{}, ""},
		"one column":      {"x\n3\n", "a;b", csvindex.Options{}, ""},
		"encoding":        {"x\n\x82\xa0\n" + "\xc2\xb1\n", "2", csvindex.Options{}, "-encoding=sjis"},
		"ASCII now":       {"x\n\x82\xa0\n", "2", csvindex.Options{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", tc.content)
			m := openWithOptions(t, "t.csv", tc.opts, false)
			m.Init()
			resize(m, 80, 10)
			runCmd(t, m, typeCell(t, m, tc.value))
			if m.dirty {
				t.Fatalf("not saved: %s", m.statusMsg)
			}
			lines := screenLines(m)
			want := "saved to t.csv"
			if tc.want != "" {
				want += "; open it with " + tc.want + " from now on"
			}
			if got := lines[len(lines)-1]; !strings.Contains(got, want) || tc.want == "" && strings.Contains(got, "open it with") {
				t.Errorf("the footer is %q, want %q", got, want)
			}
		})
	}
}
