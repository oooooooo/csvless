package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// TestSave_KeepsExtendedAttributes covers xattrs on a file saved over
// (user tags, and on Linux the POSIX ACL and SELinux label are xattrs
// too): the renamed temp file had none, so a save dropped them all.
func TestSave_KeepsExtendedAttributes(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	setUserXattr(t, path, "user.csvless", "kept")
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Fatalf("file = %q, want the edit saved", got)
	}
	buf := make([]byte, 64)
	n, err := unix.Getxattr(path, "user.csvless", buf)
	if err != nil || string(buf[:n]) != "kept" {
		t.Errorf("xattr after save = %q, %v; want %q", buf[:max(n, 0)], err, "kept")
	}
}

// statAs is info reporting another owner and group.
type statAs struct {
	os.FileInfo
	st *syscall.Stat_t
}

func (s statAs) Sys() any { return s.st }

// TestCopyMetadata_DroppedGroupBitsStayDropped covers a file whose group
// can't be given to the new file (not one of the user's groups): its
// group bits are dropped rather than granted to the user's own group.
// The POSIX ACL was copied last, as an xattr, and its group entry put
// the bits back.
func TestCopyMetadata_DroppedGroupBitsStayDropped(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can give the file any group")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, nil, 0o660); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("setfacl", "-m", "u:nobody:r", src).CombinedOutput(); err != nil {
		t.Skipf("setfacl: %v %s", err, out)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	cur := statAs{info, &syscall.Stat_t{Uid: 0, Gid: 0}} // root's
	tmp, err := os.OpenFile(filepath.Join(dir, "tmp"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tmp.Close() }()
	if _, err := copyMetadata(tmp, src, cur); err != nil {
		t.Fatal(err)
	}
	got, err := tmp.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if perm := got.Mode().Perm(); perm&0o070 != 0 {
		t.Errorf("mode = %o, want the group bits dropped", perm)
	}
}

// aclOf is the POSIX ACL of the file at path as getfacl prints it.
func aclOf(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("getfacl", "-n", "-c", "-e", path).Output()
	if err != nil {
		t.Fatalf("getfacl %s: %v", path, err)
	}
	return string(out)
}

// setfacl runs setfacl. Only a file system without ACLs (or no setfacl)
// skips the test; any other failure is the test's own.
func setfacl(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("setfacl", args...).CombinedOutput()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		t.Skip("no setfacl")
	case err != nil && strings.Contains(string(out), "Operation not supported"):
		t.Skipf("this file system has no ACLs: %s", out)
	case err != nil:
		t.Fatalf("setfacl %v: %v %s", args, err, out)
	}
}

// setUserXattr gives the file at path a user xattr, skipping the test
// where the file system has none.
func setUserXattr(t *testing.T, path, name, value string) {
	t.Helper()
	if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) {
			t.Skipf("this file system has no user xattrs: %v", err)
		}
		t.Fatal(err)
	}
}

// userXattr is the value of the user xattr name of the file at path.
func userXattr(t *testing.T, path, name string) string {
	t.Helper()
	buf := make([]byte, 256)
	n, err := unix.Getxattr(path, name, buf)
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(buf[:n])
}

// grantingDefaultACL is a directory default ACL letting UID 65534 read
// every file created in it, and no one else but the owner.
const grantingDefaultACL = "d:u:65534:r,d:g::---,d:o::---,d:m::r"

// TestSave_KeepsTheOriginalACLNotTheDirectoryDefault covers a file saved
// over in a directory with a default ACL: the temp file the save renames
// into place inherited that default ACL, and copying the mode made its
// entries effective, so UID 65534, denied by the file, could read it
// after the save. vim and GNU sed end with the original's ACL instead.
func TestSave_KeepsTheOriginalACLNotTheDirectoryDefault(t *testing.T) {
	type result struct {
		path, content string
		m             *Model
	}
	// Each save gets the file at path to save over from open(t), then
	// sets it up with prepare before saving an edit.
	saves := map[string]struct {
		save func(t *testing.T, prepare func(path string)) result
		want string
	}{
		"csv autosave": {func(t *testing.T, prepare func(string)) result {
			path, m := newTestModelAt(t, "test.csv", "h\nsecret\n")
			prepare(path)
			editAndAutosave(t, m, 0, 0, "secret", "EDIT")
			return result{path, readFile(t, path), m}
		}, "h\nEDIT\n"},
		"xlsx w": {func(t *testing.T, prepare func(string)) result {
			m := newTestWorkbookModel(t, map[string][][]string{"one": {{"h"}, {"secret"}}}, []string{"one"})
			path := m.savePath
			prepare(path)
			m.Update(editorFinishedMsg{row: 0, col: 0, original: "secret", value: "EDIT"})
			_, save := m.Update(key("w"))
			runCmd(t, m, save)
			return result{path, workbookCell(t, path, "one", "A2"), m}
		}, "EDIT"},
		"piped input saved over another file": {func(t *testing.T, prepare func(string)) result {
			m := newTestStdinModel(t, "h\nEDIT\n")
			path := filepath.Join(t.TempDir(), "out.csv")
			if err := os.WriteFile(path, []byte("h\nsecret\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			prepare(path)
			if saveVia(m, path); m.mode != modeConfirmOverwrite {
				t.Fatalf("saving over %s didn't ask (mode %v)", path, m.mode)
			}
			_, save := m.handleKey(key("y"))
			runCmd(t, m, save)
			return result{path, readFile(t, path), m}
		}, "h\nEDIT\n"},
	}
	starts := map[string]struct{ fileACL, dirDefault string }{
		"file without an ACL, directory default":    {"", grantingDefaultACL},
		"file with its own ACL, directory default":  {"u:65533:r", grantingDefaultACL},
		"file without an ACL, no directory default": {"", ""},
	}
	for saveName, s := range saves {
		for startName, start := range starts {
			t.Run(saveName+"/"+startName, func(t *testing.T) {
				var before string
				got := s.save(t, func(path string) {
					setfacl(t, "-b", path)
					if start.fileACL != "" {
						setfacl(t, "-m", start.fileACL, path)
					}
					if err := os.Chmod(path, 0o640); err != nil {
						t.Fatal(err)
					}
					setUserXattr(t, path, "user.csvless", "kept")
					if start.dirDefault != "" {
						setfacl(t, "-m", start.dirDefault, filepath.Dir(path))
					}
					before = aclOf(t, path)
				})
				if got.content != s.want {
					t.Fatalf("saved %q, want %q: %s", got.content, s.want, got.m.statusMsg)
				}
				if strings.Contains(got.m.statusMsg, "but") {
					t.Errorf("status = %q, want a plain success", got.m.statusMsg)
				}
				if after := aclOf(t, got.path); after != before {
					t.Errorf("ACL after save:\n%s\nwant the original's:\n%s", after, before)
				}
				if mode := fileMode(t, got.path); mode != 0o640 {
					t.Errorf("mode after save = %o, want 0640", mode)
				}
				if v := userXattr(t, got.path, "user.csvless"); v != "kept" {
					t.Errorf("user.csvless after save = %q, want %q", v, "kept")
				}
			})
		}
	}
}

// TestSave_NewFileGetsTheDirectoryDefaultACL covers piped input saved to
// a path with no file in a directory with a default ACL: like any program
// creating a file there, the save gives it the directory's default ACL
// and the mode 0666 less the umask. Only a file saved over keeps its own
// ACL instead.
func TestSave_NewFileGetsTheDirectoryDefaultACL(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	dir := t.TempDir()
	setfacl(t, "-m", grantingDefaultACL, dir)
	ref := filepath.Join(dir, "ref")
	f, err := os.OpenFile(ref, os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	path := filepath.Join(dir, "copy.csv")
	runCmd(t, m, saveVia(m, path))
	if got := readFile(t, path); got != "h\na\n" {
		t.Fatalf("file = %q, want the input saved: %s", got, m.statusMsg)
	}
	if got, want := aclOf(t, path), aclOf(t, ref); got != want {
		t.Errorf("new file's ACL:\n%s\nwant the one any program creating it gets:\n%s", got, want)
	}
	if got, want := fileMode(t, path), fileMode(t, ref); got != want {
		t.Errorf("new file's mode = %o, want %o", got, want)
	}
}

// TestSave_AnXattrRemovedDuringTheSave covers another program removing an
// extended attribute of the file while a save copies them. Gone between
// asking its size and reading it, the failed read's -1 was used to slice
// the value and the save panicked; gone between listing and asking its
// size, the save reported it as not kept. Gone from the original, it has
// nothing to keep. The removal is made at that exact point through
// getxattr; the attributes and the file are real.
func TestSave_AnXattrRemovedDuringTheSave(t *testing.T) {
	const gone = "user.csvless-gone"
	cases := map[string]struct {
		read       bool  // remove it before reading the value, not before asking the size
		fail       error // instead of removing it, the read fails so
		wantStatus string
	}{
		"gone before its size is asked": {
			wantStatus: "saved to %s",
		},
		"gone before its value is read": {
			read:       true,
			wantStatus: "saved to %s",
		},
		"its value can't be read": {
			read:       true,
			fail:       unix.EIO,
			wantStatus: "saved to %s, but extended attributes not kept: " + gone + ": input/output error",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path, m := newTestModelAt(t, "test.csv", "h\na\n")
			setUserXattr(t, path, "user.csvless", "kept")
			setUserXattr(t, path, gone, "soon gone")
			hit := 0
			real := getxattr
			t.Cleanup(func() { getxattr = real })
			getxattr = func(p, attr string, dest []byte) (int, error) {
				if attr == gone && (dest != nil) == c.read {
					hit++
					if c.fail != nil {
						return -1, c.fail
					}
					if err := unix.Removexattr(p, gone); err != nil {
						t.Errorf("Removexattr: %v", err)
					}
				}
				return real(p, attr, dest)
			}
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			if hit != 1 {
				t.Fatalf("the save read %s %d times at the point it goes, want 1", gone, hit)
			}
			if got := readFile(t, path); got != "h\nEDIT\n" {
				t.Fatalf("file = %q, want the edit saved: %s", got, m.statusMsg)
			}
			if want := fmt.Sprintf(c.wantStatus, path); m.statusMsg != want {
				t.Errorf("status = %q, want %q", m.statusMsg, want)
			}
			if v := userXattr(t, path, "user.csvless"); v != "kept" {
				t.Errorf("user.csvless after save = %q, want %q", v, "kept")
			}
		})
	}
}
