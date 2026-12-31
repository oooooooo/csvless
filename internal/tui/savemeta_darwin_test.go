package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, out)
	}
	return string(out)
}

// aclEntries is the ACL of the file at path as ls -e prints it, a line for
// each entry.
func aclEntries(t *testing.T, path string) string {
	t.Helper()
	_, entries, _ := strings.Cut(run(t, "/bin/ls", "-led", path), "\n")
	return entries
}

// TestSave_KeepsTheACL covers a file's ACL on macOS, which is no xattr: a
// save dropped it, and gave the file its directory's inheritable entries,
// which could let in users the file kept out.
func TestSave_KeepsTheACL(t *testing.T) {
	const inheritable = "everyone allow read,file_inherit"
	for name, c := range map[string]struct {
		file []string // the file's ACL entries
		dir  string   // its directory's
	}{
		"file with an ACL":                                    {[]string{"everyone deny append", "staff allow read"}, ""},
		"file without an ACL, inheritable entry":              {nil, inheritable},
		"file with its own ACL, inheritable entry":            {[]string{"staff allow read"}, inheritable},
		"file whose ACL denies changing it":                   {[]string{"everyone deny writeattr,writeextattr,writesecurity,chown"}, ""},
		"file without an ACL, directory without one":          {nil, ""},
		"file with an entry it inherited, directory with one": {[]string{"everyone allow read,file_inherit"}, inheritable},
	} {
		t.Run(name, func(t *testing.T) {
			path, m := newTestModelAt(t, "test.csv", "h\na\n")
			if err := os.Chmod(path, 0o640); err != nil {
				t.Fatal(err)
			}
			if err := unix.Setxattr(path, "user.csvless", []byte("kept"), 0); err != nil {
				t.Fatal(err)
			}
			for _, entry := range c.file {
				run(t, "/bin/chmod", "+a", entry, path)
			}
			if c.dir != "" {
				run(t, "/bin/chmod", "+a", c.dir, filepath.Dir(path))
			}
			before := aclEntries(t, path)
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			if got := readFile(t, path); got != "h\nEDIT\n" {
				t.Fatalf("file = %q, want the edit saved: %s", got, m.statusMsg)
			}
			if strings.Contains(m.statusMsg, "but") {
				t.Errorf("status = %q, want a plain success", m.statusMsg)
			}
			if after := aclEntries(t, path); after != before {
				t.Errorf("ACL after save:\n%s\nwant the original's:\n%s", after, before)
			}
			if mode := fileMode(t, path); mode != 0o640 {
				t.Errorf("mode after save = %o, want 0640", mode)
			}
			buf := make([]byte, 64)
			if n, err := unix.Getxattr(path, "user.csvless", buf); err != nil || string(buf[:n]) != "kept" {
				t.Errorf("xattr after save = %q, %v; want %q", buf[:max(n, 0)], err, "kept")
			}
		})
	}
}

// TestSave_NewFileInheritsTheACL covers piped input saved to a path with
// no file: like any new file there it gets the directory's entries.
func TestSave_NewFileInheritsTheACL(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	dir := t.TempDir()
	run(t, "/bin/chmod", "+a", "everyone allow read,file_inherit", dir)
	ref := filepath.Join(dir, "ref")
	if err := os.WriteFile(ref, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "copy.csv")
	runCmd(t, m, saveVia(m, path))
	if got, want := aclEntries(t, path), aclEntries(t, ref); got != want || want == "" {
		t.Errorf("new file's ACL:\n%s\nwant the one any new file gets:\n%s", got, want)
	}
}

// TestSaveTemp_IsPrivate: what a save writes can't be read through the
// directory's inheritable entries, which count whatever the mode, before
// it has the original's ACL.
func TestSaveTemp_IsPrivate(t *testing.T) {
	path, _ := newTestModelAt(t, "test.csv", "h\na\n")
	run(t, "/bin/chmod", "+a", "everyone allow read,file_inherit", filepath.Dir(path))
	tmp, err := createSaveTemp(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tmp.Close() }()
	if acl := aclEntries(t, tmp.Name()); acl != "" {
		t.Errorf("the temp file has the ACL\n%s", acl)
	}
}

// TestSave_RefusedLeavesNoTempFile covers a file whose ACL denies deleting
// it, and so replacing it: the temp file with that ACL is removed all the
// same.
func TestSave_RefusedLeavesNoTempFile(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	run(t, "/bin/chmod", "+a", "everyone deny delete", path)
	t.Cleanup(func() { run(t, "/bin/chmod", "-N", path) })
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	t.Logf("status %q, file %q", m.statusMsg, readFile(t, path))
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".csvless-save-") {
			t.Errorf("%s is left", e.Name())
		}
	}
}

// TestSave_KeepsAFileHidden covers the flag that hides a file in Finder.
func TestSave_KeepsAFileHidden(t *testing.T) {
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	run(t, "/usr/bin/chflags", "hidden", path)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Fatalf("file = %q, want the edit saved: %s", got, m.statusMsg)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Sys().(*syscall.Stat_t).Flags&unix.UF_HIDDEN == 0 {
		t.Error("the file is no longer hidden")
	}
}
