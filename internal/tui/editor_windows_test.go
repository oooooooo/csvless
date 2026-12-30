package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// program puts an empty file named name.exe, which counts as a program, in
// a new folder, and returns its path.
func program(t *testing.T, folder, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), folder)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".exe")
	if err := os.WriteFile(path, nil, 0o777); err != nil {
		t.Fatal(err)
	}
	return path
}

// onBuild makes this test's Windows the build given.
func onBuild(t *testing.T, build uint32) {
	t.Helper()
	windowsBuild = func() uint32 { return build }
	t.Cleanup(func() { windowsBuild = buildNumber })
}

const windows10, windows11 = 19045, 22631

func TestEditorCommand_Default(t *testing.T) {
	onBuild(t, windows10)
	t.Setenv("PATH", t.TempDir())
	if name, args := editorCommand(""); name != "notepad" || len(args) != 0 {
		t.Errorf("without edit: %q %q, want notepad", name, args)
	}
	t.Setenv("PATH", filepath.Dir(program(t, "bin", "edit")))
	for _, build := range []uint32{windows10, windows11} {
		onBuild(t, build)
		if name, args := editorCommand(" "); name != "edit" || len(args) != 0 {
			t.Errorf("with edit: %q %q, want edit", name, args)
		}
	}
}

// TestEdit_NoEditor covers a Windows 11 without edit: its Notepad may end
// at once and leave the file to a window already open, and what is typed
// there would be lost.
func TestEdit_NoEditor(t *testing.T) {
	onBuild(t, windows11)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("EDITOR", "")
	m := newTestModel(t, "h\na\n")
	m.width, m.height = 60, 8
	if _, cmd := m.handleKey(key("v")); cmd != nil {
		t.Error("v ran something")
	}
	if frame := ansi.Strip(m.View().Content); !strings.Contains(frame, "set EDITOR") {
		t.Errorf("the screen doesn't say to set EDITOR:\n%s", frame)
	}
}

// TestEditorCommand_Windows covers $EDITOR split by Windows's rules: a
// path under "C:\Program Files" was cut at its space, quoted or not.
func TestEditorCommand_Windows(t *testing.T) {
	path := program(t, "Program Files", "my editor")
	for _, c := range []struct {
		spec string
		want []string
	}{
		{path, []string{path}},
		{`"` + path + `"`, []string{path}},
		{`"` + path + `" --wait`, []string{path, "--wait"}},
		{`"` + path + `" "a b"  c`, []string{path, "a b", "c"}},
		{`code --wait`, []string{"code", "--wait"}},
		{`C:\bin\vim.exe -u NONE`, []string{`C:\bin\vim.exe`, "-u", "NONE"}},
	} {
		name, args := editorCommand(c.spec)
		if got := append([]string{name}, args...); !slices.Equal(got, c.want) {
			t.Errorf("EDITOR=%s runs %q, want %q", c.spec, got, c.want)
		}
	}
}
