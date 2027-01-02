package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/japanese"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
)

// refuseMapped makes this test's file system one like exFAT or WSL's
// share, which don't replace a file that is mapped.
func refuseMapped(t *testing.T) {
	t.Helper()
	renameFile = func(from, to string) error {
		// Windows cuts no mapped file short, on any file system.
		if err := os.Truncate(to, 0); errors.Is(err, windows.ERROR_USER_MAPPED_FILE) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: windows.ERROR_ACCESS_DENIED}
		}
		return os.Rename(from, to)
	}
	replacesMapped = func(string) bool { return false }
	t.Cleanup(func() { renameFile, replacesMapped = os.Rename, volumeReplacesMapped })
}

// TestSave_WhereAMappedFileCannotBeReplaced covers exFAT and WSL's share:
// csvless itself has the file mapped, and every save failed with "Access
// is denied". On exFAT a rename can also change what identifies the file,
// and the next save took csvless's own file for another program's. NTFS
// can't show that: set CSVLESS_TEST_DIR to a folder on the file system to
// try, and the files are put there.
func TestSave_WhereAMappedFileCannotBeReplaced(t *testing.T) {
	sjis, err := japanese.ShiftJIS.NewEncoder().String("名前\n日本\n東京\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"UTF-8": "名前\n日本\n東京\n", "BOM": "\ufeff名前\r\n日本\r\n東京\r\n", "Shift_JIS": sjis} {
		t.Run(name, func(t *testing.T) {
			real := os.Getenv("CSVLESS_TEST_DIR")
			dir := t.TempDir()
			if real != "" {
				var err error
				if dir, err = os.MkdirTemp(real, "csvless-trial-"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(dir) })
			}
			path := filepath.Join(dir, "a.csv")
			if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
				t.Fatal(err)
			}
			temp := t.TempDir()
			t.Setenv("TMP", temp)
			m := newTestModelOpening(t, path)
			if real == "" {
				refuseMapped(t)
			}
			original := "日本"
			for _, value := range []string{"ONE", "TWO", "THREE"} {
				editAndAutosave(t, m, 0, 0, original, value)
				original = value
				from := "日本"
				if name == "Shift_JIS" {
					from = "\x93\xfa\x96\x7b"
				}
				if got, want := readFile(t, path), strings.Replace(text, from, value, 1); got != want {
					t.Fatalf("file = %q, want %q: %s", got, want, m.statusMsg)
				}
				if frame := ansi.Strip(m.View().Content); m.dirty || !strings.Contains(frame, value) || !strings.Contains(frame, "東京") {
					t.Errorf("dirty = %v, screen after the save:\n%s", m.dirty, frame)
				}
			}
			// Another program's file is still told apart from csvless's own.
			if err := os.WriteFile(path, []byte("theirs\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			editAndAutosave(t, m, 0, 0, "THREE", "FOUR")
			if got := readFile(t, path); got != "theirs\n" {
				t.Errorf("another program's file was replaced: %q", got)
			}
			if left, err := os.ReadDir(temp); err != nil || len(left) > 0 {
				t.Errorf("left in the temp folder: %v, %v", left, err)
			}
		})
	}
}

// TestSave_OverAnotherOpenFile covers a copy saved over another file of
// the session, which that tab has mapped.
func TestSave_OverAnotherOpenFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.csv"), filepath.Join(dir, "b.csv")
	for path, text := range map[string]string{a: "h\na\n", b: "h\nold b\n"} {
		if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	set, err := fileset.Open([]string{a, b}, csvindex.Options{}, func(*csvindex.File) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	m := NewFiles(set, true, false, false)
	t.Cleanup(func() { _ = set.Close() })
	m.width, m.height = 40, 8
	other, ready, err := set.Sheet(1)
	for ; !ready; other, ready, err = set.Sheet(1) {
		time.Sleep(time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	for !m.file.Indexed() {
		time.Sleep(time.Millisecond)
	}
	refuseMapped(t)
	runCmd(t, m, m.requestSave(b, m.saves.found(b, allowance{}), false))
	if got := readFile(t, b); got != "h\na\n" {
		t.Fatalf("b.csv = %q, want a's rows: %s", got, m.statusMsg)
	}
	if row, err := other.Row(1); err != nil || row[0] != "old b" {
		t.Errorf("the other tab reads %q, %v, want what it showed", row, err)
	}
}

// hold opens path as a virus scanner or Excel does, letting others do no
// more than share.
func hold(t *testing.T, path string, share uint32) (release func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = windows.CloseHandle(h) })
	t.Cleanup(release)
	return release
}

// TestSave_WaitsForABrieflyHeldFile covers another program that has the
// file open for a moment.
func TestSave_WaitsForABrieflyHeldFile(t *testing.T) {
	for name, share := range map[string]uint32{"others may read and write": windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE, "others may do nothing": 0} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.csv")
			if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			m := newTestModelOpening(t, path)
			save := edit(m, 0, 0, "a", "EDIT")
			release := hold(t, path, share)
			go func() {
				time.Sleep(100 * time.Millisecond)
				release()
			}()
			runCmd(t, m, save)
			if got := readFile(t, path); got != "h\nEDIT\n" || m.dirty {
				t.Errorf("file = %q, dirty = %v, want it saved: %s", got, m.dirty, m.statusMsg)
			}
		})
	}
}

// TestSave_HeldFile covers a file that stays open elsewhere: the save
// gives up, and meanwhile the screen doesn't wait for it.
func TestSave_HeldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, path)
	save := edit(m, 0, 0, "a", "EDIT")
	release := hold(t, path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCmd(t, m, save)
	}()
	time.Sleep(200 * time.Millisecond)
	asked := time.Now()
	m.saves.found(path, allowance{})
	if waited := time.Since(asked); waited > 500*time.Millisecond {
		t.Errorf("the screen waited %v for the save", waited)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the save never gave up")
	}
	if frame := ansi.Strip(m.View().Content); !m.dirty || !strings.Contains(frame, "EDIT") {
		t.Errorf("dirty = %v, want the edit kept:\n%s", m.dirty, frame)
	}
	release()
	if got := readFile(t, path); got != "h\na\n" {
		t.Errorf("file = %q", got)
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
		t.Errorf("the folder holds %v, %v, want test.csv only", left, err)
	}
	m.handleKey(key("w")) // asks: try again, or save a copy
	_, again := m.handleKey(key("w"))
	runCmd(t, m, again)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("after the other program let go, w saved %q: %s", got, m.statusMsg)
	}
}

// TestSave_ChecksAgainAfterWaiting covers what changes while a save waits.
func TestSave_ChecksAgainAfterWaiting(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, path string)
		saved  bool
		acl    string
	}{
		"written by another program": {func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("theirs\n"), 0o666); err != nil {
				t.Fatal(err)
			}
		}, false, ""},
		"made read-only": {func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o444); err != nil {
				t.Fatal(err)
			}
		}, false, ""},
		"made private": {func(t *testing.T, path string) { restrict(t, path, onlyOwner) }, true, "D:PAI(A;;FA;;;OW)(A;;FA;;;SY)"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.csv")
			if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			m := newTestModelOpening(t, path)
			tries := 0
			renameFile = func(from, to string) error {
				if tries++; tries > 1 {
					return os.Rename(from, to)
				}
				// The mapping would keep the write from happening.
				if err := m.file.Detach(m.file.OpenedInfo()); err != nil {
					t.Error(err)
				}
				c.change(t, path)
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: windows.ERROR_SHARING_VIOLATION}
			}
			t.Cleanup(func() {
				renameFile = os.Rename
				_ = os.Chmod(path, 0o666)
			})
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			if got := readFile(t, path); (got == "h\nEDIT\n") != c.saved || m.dirty == c.saved {
				t.Errorf("file = %q, dirty = %v, want saved: %v (%s)", got, m.dirty, c.saved, m.statusMsg)
			}
			if c.acl != "" {
				if got := aclOf(t, path); got != c.acl {
					t.Errorf("ACL = %s, want %s", got, c.acl)
				}
			}
		})
	}
}
