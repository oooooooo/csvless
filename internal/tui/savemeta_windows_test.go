package tui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// onlyOwner is an ACL that lets in the file's owner and the system, and
// takes nothing from the folder.
const onlyOwner = "D:P(A;OICI;FA;;;OW)(A;OICI;FA;;;SY)"

// restrict gives the file or folder at path the ACL sddl.
func restrict(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// aclOf is the ACL of the file at path, as text.
func aclOf(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// TestSave_KeepsTheACL covers a file fewer people may read than its folder
// lets in: a save put a new file in its place, with the folder's ACL.
func TestSave_KeepsTheACL(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, path string){
		"the file's own": func(t *testing.T, path string) { restrict(t, path, onlyOwner) },
		// Its ACL is still the private folder's, whose entries are marked
		// as inherited: asked to, Windows would take the new folder's.
		"moved from a private folder": func(t *testing.T, path string) {
			private := t.TempDir()
			restrict(t, private, onlyOwner)
			made := filepath.Join(private, "test.csv")
			if err := os.WriteFile(made, []byte("h\na\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(made, path); err != nil {
				t.Fatal(err)
			}
		},
		"the folder's": func(*testing.T, string) {},
		// As on a network share that lets this user change files but not
		// their permissions.
		"one this user can't change": func(t *testing.T, path string) {
			restrict(t, path, "D:P(A;;0x1301bf;;;OW)(A;;FA;;;SY)")
		},
		"one with nobody in it but this user, and entries that deny": func(t *testing.T, path string) {
			restrict(t, path, "D:P(D;;FA;;;AN)(D;;FA;;;BG)(A;;FA;;;OW)")
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.csv")
			if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			prepare(t, path)
			before := aclOf(t, path)
			m := newTestModelOpening(t, path)
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			if got := readFile(t, path); got != "h\nEDIT\n" {
				t.Fatalf("file = %q, want the edit saved: %s", got, m.statusMsg)
			}
			after := aclOf(t, path)
			if name == "one this user can't change" {
				// The entries can only be set as the file is made, which
				// drops the auto-inherited mark. It means nothing for an
				// ACL that takes no entries from the folder.
				before = strings.Replace(before, "D:PAI", "D:P", 1)
			}
			if after != before {
				t.Errorf("ACL after the save = %s, want %s", after, before)
			}
		})
	}
}

// TestCreateSaveTemp_KeepsOthersOut covers the time a save takes: the temp
// file holds the contents in full before it is renamed. Its ACL is there
// from the start, as a program that opened the file before would keep its
// access.
func TestCreateSaveTemp_KeepsOthersOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	restrict(t, path, onlyOwner)
	tmp, err := createSaveTemp(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tmp.Close() }()
	if got, want := aclOf(t, tmp.Name()), "D:P(A;;FA;;;OW)(A;;FA;;;SY)"; got != want {
		t.Errorf("ACL of the temp file = %s, want %s", got, want)
	}
}

// TestSave_RefusedLeavesNoTempFile covers a file this user may write but
// not delete, in a folder that doesn't let them either: it can't be
// replaced, and the temp file, with the same ACL, was as hard to remove.
func TestSave_RefusedLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	const writeOnly = "D:P(A;;0x1201bf;;;WD)" // all but DELETE and FILE_DELETE_CHILD
	restrict(t, path, writeOnly)
	restrict(t, dir, writeOnly)
	t.Cleanup(func() {
		restrict(t, dir, onlyOwner)
		restrict(t, path, onlyOwner)
	})
	m := newTestModelOpening(t, path)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\na\n" || !m.dirty {
		t.Fatalf("file = %q, dirty = %v, want the save refused: %s", got, m.dirty, m.statusMsg)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the folder holds %v, want test.csv only", entries)
	}
}

// fileAttributes is the attributes and creation time of the file at path.
func fileAttributes(t *testing.T, path string) (attrs uint32, created time.Time) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	d := info.Sys().(*syscall.Win32FileAttributeData)
	return d.FileAttributes, time.Unix(0, d.CreationTime.Nanoseconds())
}

// TestSave_KeepsAttributes covers what else Windows keeps with a file: the
// hidden and system attributes, the day it was made, and its alternate
// streams, among them the mark of a file from the internet.
func TestSave_KeepsAttributes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	streams := map[string]string{"Zone.Identifier": "[ZoneTransfer]\r\nZoneId=3\r\n", "big": strings.Repeat("x", 300_000), "empty": ""}
	for name, text := range streams {
		if err := os.WriteFile(path+":"+name, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	made := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ft := windows.NsecToFiletime(made.UnixNano())
	if err := windows.SetFileTime(h, &ft, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = windows.CloseHandle(h)
	const want = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
	if err := windows.SetFileAttributes(p, want); err != nil {
		t.Fatal(err)
	}
	m := newTestModelOpening(t, path)

	original := "a"
	for _, value := range []string{"ONE", "TWO"} {
		editAndAutosave(t, m, 0, 0, original, value)
		original = value
		if got := readFile(t, path); got != "h\n"+value+"\n" {
			t.Fatalf("file = %q, want the edit saved: %s", got, m.statusMsg)
		}
		if strings.Contains(m.statusMsg, ", but ") {
			t.Errorf("status = %q", m.statusMsg)
		}
		attrs, created := fileAttributes(t, path)
		// Archive: changed since the last backup, as any write sets it.
		if attrs != want|windows.FILE_ATTRIBUTE_ARCHIVE {
			t.Errorf("attributes after the save = %#x, want %#x", attrs, want|windows.FILE_ATTRIBUTE_ARCHIVE)
		}
		if !created.Equal(made) {
			t.Errorf("made at %v after the save, want %v", created, made)
		}
		for name, text := range streams {
			if got, err := os.ReadFile(path + ":" + name); err != nil || string(got) != text {
				t.Errorf("stream %s after the save: %d bytes, %v; want %d", name, len(got), err, len(text))
			}
		}
	}
}

// TestSave_ReadOnlyKeepsAttributes: written over after "o", a read-only
// file stays read-only, with the rest.
func TestSave_ReadOnlyKeepsAttributes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.csv")
	if err := os.WriteFile(path, []byte("h\na\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+":note", []byte("n"), 0o666); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_NORMAL) })
	m := newTestModelOpening(t, path)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	m.handleKey(key("w"))
	_, save := m.handleKey(key("o"))
	runCmd(t, m, save)
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Fatalf("file = %q, want it written over: %s", got, m.statusMsg)
	}
	const want = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_ARCHIVE
	if attrs, _ := fileAttributes(t, path); attrs != want {
		t.Errorf("attributes after the save = %#x, want %#x", attrs, want)
	}
	if got, err := os.ReadFile(path + ":note"); err != nil || string(got) != "n" {
		t.Errorf("stream after the save = %q, %v", got, err)
	}
}

// TestSave_LongPath covers a path longer than MAX_PATH (260).
func TestSave_LongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", 200), strings.Repeat("e", 200))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.csv")
	for name, text := range map[string]string{path: "h\na\n", path + ":note": "n"} {
		if err := os.WriteFile(name, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	m := newTestModelOpening(t, path)
	editAndAutosave(t, m, 0, 0, "a", "EDIT")
	if got := readFile(t, path); got != "h\nEDIT\n" {
		t.Errorf("file = %q: %s", got, m.statusMsg)
	}
	if got := readFile(t, path+":note"); got != "n" {
		t.Errorf("stream = %q", got)
	}
}
