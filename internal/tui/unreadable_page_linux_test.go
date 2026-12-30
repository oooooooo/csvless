package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// failReads makes reads of the page at offset of path, which csvless has
// mapped, fault as they do on a failing disk or a network mount that
// dropped out, the file's length unchanged. It returns what ends that.
func failReads(t *testing.T, path string, offset uintptr) (restore func()) {
	t.Helper()
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	maps, err := os.Open("/proc/self/maps")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = maps.Close() }()
	for lines := bufio.NewScanner(maps); lines.Scan(); {
		if !strings.HasSuffix(lines.Text(), " "+path) {
			continue
		}
		var from, to uintptr
		if _, err := fmt.Sscanf(lines.Text(), "%x-%x", &from, &to); err != nil {
			t.Fatal(err)
		}
		size := uintptr(os.Getpagesize())
		page := from + offset/size*size
		protect := func(prot uintptr) {
			if _, _, errno := syscall.Syscall(syscall.SYS_MPROTECT, page, size, prot); errno != 0 {
				t.Fatal(errno)
			}
		}
		protect(syscall.PROT_NONE)
		return func() { protect(syscall.PROT_READ) }
	}
	t.Fatalf("%s is not mapped", path)
	return nil
}

// TestUnreadableCell_IsNotAnEmptyOne is a long cell with a page in its
// middle that can't be read: V says so, y copies nothing and v opens no
// editor, since saving it would write over a value never seen.
func TestUnreadableCell_IsNotAnEmptyOne(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("EDITOR", "true")
	writeSJIS(t, "t.csv", "id,text\n1,"+strings.Repeat("x", 1<<20)+"\n2,b\n")
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	m.width, m.height = 200, 8
	m.row, m.col = 0, 1
	setForTest(t, &clipboardWrite, func(_ context.Context, s string) error {
		t.Errorf("y copied %d bytes of a cell that can't be read", len(s))
		return nil
	})
	defer failReads(t, "t.csv", 1<<19)()

	m.handleKey(key("V"))
	if view := strings.Join(screenLines(m), "\n"); !strings.Contains(view, "(cell unavailable)") {
		t.Errorf("V shows %q", view)
	}
	m.handleKey(key("q"))
	m.mode = modeNormal // the reopen question, answered
	pressClipboardKey(t, m, "y")
	if !strings.Contains(m.statusMsg, "copy failed") {
		t.Errorf("y says %q", m.statusMsg)
	}
	m.mode = modeNormal // asked again by the copy
	m.handleKey(key("v"))
	if m.editing {
		t.Error("v opened an editor on a cell that can't be read")
	} else if !strings.Contains(m.statusMsg, "cut short") {
		t.Errorf("v says %q", m.statusMsg)
	}
}

// TestHeader_ComesBackOnceItCanBeRead is a header that can't be read for
// one draw: the columns are numbered then, and named again on the next.
func TestHeader_ComesBackOnceItCanBeRead(t *testing.T) {
	t.Chdir(t.TempDir())
	writeSJIS(t, "t.csv", "id,"+strings.Repeat("n", 1<<20)+",price\n1,a,3\n")
	m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
	m.width, m.height = 200, 8
	restore := failReads(t, "t.csv", 1<<19)
	if got := screenLines(m)[0]; !strings.HasPrefix(got, "col 1") {
		t.Errorf("a header that can't be read is drawn as %q", got)
	}
	restore()
	if got := screenLines(m)[0]; !strings.HasPrefix(got, "id") || !strings.HasSuffix(got, "price") {
		t.Errorf("once it can be read, the header is drawn as %q", got)
	}
}
