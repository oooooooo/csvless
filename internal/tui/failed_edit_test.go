package tui

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// failedEdit presses v in m, has the editor leave text in the temp file
// (nothing if nil) and fail, and returns the file's path.
func failedEdit(t *testing.T, m *Model, text *string) string {
	t.Helper()
	t.Setenv("EDITOR", "true")
	if _, cmd := m.Update(key("v")); cmd == nil {
		t.Fatalf("v started no editor: %s", m.statusMsg)
	}
	path := m.editPath
	t.Cleanup(func() { _ = os.Remove(path) })
	if text != nil {
		if err := os.WriteFile(path, []byte(*text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.Update(m.editorDone(path, 0, 0, "1")(errors.New("exit status 1")))
	return path
}

// TestFailedEdit_KeepsTheText: an editor that saved and then failed, or was
// killed, lost what was written: the cell isn't changed, as in git, but the
// text stays in its file and csvless says where, as kubectl and sudoedit
// do.
func TestFailedEdit_KeepsTheText(t *testing.T) {
	file, m := newTestModelAt(t, "t.csv", "a\n1\n")
	m.width, m.height = 200, 10
	text := "a long text\n"
	path := failedEdit(t, m, &text)
	if b, err := os.ReadFile(path); err != nil || string(b) != text {
		t.Fatalf("the text: %q, %v", b, err)
	}
	if got := footerNow(m); !strings.Contains(got, "exit status 1") || !strings.Contains(got, path) {
		t.Errorf("the footer is %q; want the failure and %s", got, path)
	}
	if b, _ := os.ReadFile(file); string(b) != "a\n1\n" || m.dirty {
		t.Errorf("the file holds %q, dirty %v", b, m.dirty)
	}
	m.Update(key("j"))
	m.Close(context.Background())
	if got := m.KeptEdits(); len(got) != 1 || got[0] != path {
		t.Errorf("KeptEdits = %q, want %s", got, path)
	}
}

// TestFailedEdit_AtEveryWidth: a path cut short is no path.
func TestFailedEdit_AtEveryWidth(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a\n1\n")
	m.width, m.height = 80, 10
	text := "x\n"
	path := failedEdit(t, m, &text)
	for w := 1; w <= 200; w++ {
		m.width = w
		got := footerNow(m)
		if !strings.Contains(got, path) && strings.Contains(got, path[:5]) {
			t.Errorf("at %d columns the path is cut: %q", w, got)
		}
		if w >= len(path)+len("your text is in ") && !strings.Contains(got, path) {
			t.Errorf("at %d columns there is room for the path: %q", w, got)
		}
		if w >= 11 && !strings.Contains(got, "edit failed") && !strings.Contains(got, path) {
			t.Errorf("at %d columns: %q", w, got)
		}
	}
}

// TestFailedEdit_LeavesNoFileOfNothingWritten: vim's :cq, or an editor
// that isn't there. One that only changed the line breaks wrote nothing
// either, and there is nothing to keep of a cell emptied.
func TestFailedEdit_LeavesNoFileOfNothingWritten(t *testing.T) {
	crlf, empty, lineBreak := "1\r\n", "", "\n"
	for name, text := range map[string]*string{"untouched": nil, "line breaks": &crlf, "emptied": &empty, "emptied, by vim": &lineBreak} {
		t.Run(name, func(t *testing.T) {
			_, m := newTestModelAt(t, "t.csv", "a\n1\n")
			m.width, m.height = 200, 10
			path := failedEdit(t, m, text)
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the temp file is still there (%v)", err)
			}
			if got := footerNow(m); !strings.Contains(got, "edit failed: exit status 1") || strings.Contains(got, path) {
				t.Errorf("the footer is %q", got)
			}
			if got := m.KeptEdits(); len(got) != 0 {
				t.Errorf("KeptEdits = %q", got)
			}
		})
	}
}

// TestEdit_ThatWentLeavesNoFile: the temp file goes once the cell has the
// text.
func TestEdit_ThatWentLeavesNoFile(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a\n1\n")
	t.Setenv("EDITOR", "true")
	m.Update(key("v"))
	path := m.editPath
	if err := os.WriteFile(path, []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd := m.Update(m.editorDone(path, 0, 0, "1")(nil))
	runCmd(t, m, cmd)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file is still there (%v)", err)
	}
	if got, _ := m.cellValue(0, 0); got != "2" || len(m.KeptEdits()) != 0 {
		t.Errorf("the cell holds %q, KeptEdits %q", got, m.KeptEdits())
	}
}

// TestClose_KeepsATextWritten: a signal ends csvless while $EDITOR runs,
// and the editor's result is dropped, whether its callback ran or not.
func TestClose_KeepsATextWritten(t *testing.T) {
	for _, ran := range []bool{false, true} {
		_, m := newTestModelAt(t, "t.csv", "a\n1\n")
		t.Setenv("EDITOR", "true")
		m.Update(key("v"))
		path := m.editPath
		t.Cleanup(func() { _ = os.Remove(path) })
		if err := os.WriteFile(path, []byte("2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if ran {
			m.editorDone(path, 0, 0, "1")(nil)
		}
		m.Close(context.Background())
		if b, err := os.ReadFile(path); err != nil || string(b) != "2\n" {
			t.Errorf("callback run %v: the text: %q, %v", ran, b, err)
		}
		if got := m.KeptEdits(); len(got) != 1 || got[0] != path {
			t.Errorf("callback run %v: KeptEdits = %q", ran, got)
		}
	}
}
