package tui

import (
	"os"
	"syscall"
)

// pathSeparators are the characters that end a path's directory part.
const pathSeparators = "\\/:"

// hardLinked reports whether the file at path has another name. Windows's
// FileInfo carries no link count, so it is read from the file, opened
// through os so a long path works as it does for the rest of the save.
// A count that can't be read (no access, a share that refuses the
// handle, a sharing violation) counts as linked: the user is then asked,
// where "not linked" would split the names without a word.
func hardLinked(path string, _ os.FileInfo) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	var d syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &d) != nil {
		return true
	}
	return d.NumberOfLinks > 1
}

// readOnly reports whether cur has Windows's read-only attribute.
func readOnly(_ string, cur os.FileInfo) bool {
	return cur.Mode().Perm()&0o200 == 0
}

// copyMetadata gives tmp cur's read-only attribute; Windows has no other
// mode bits, and its ACLs and owner are out of reach without cgo.
func copyMetadata(tmp *os.File, _ string, cur os.FileInfo) (warn, err error) {
	if cur.Mode().Perm()&0o200 == 0 {
		return nil, tmp.Chmod(0o444)
	}
	return nil, nil
}

// syncDirectory is a no-op: Windows can't open a directory for syncing
// without write access, and NTFS journals the rename.
func syncDirectory(string) error { return nil }

// makeReplaceable clears the read-only attribute of the file at path,
// which MoveFileEx refuses to replace; the new file gets it back
// (copyMetadata). restore puts it back on the old file if the rename then
// fails (a file Excel has open, say), so the file isn't left writable.
func makeReplaceable(path string, cur os.FileInfo) (restore func(), err error) {
	if cur.Mode().Perm()&0o200 != 0 {
		return func() {}, nil
	}
	if err := os.Chmod(path, 0o666); err != nil {
		return nil, err
	}
	return func() { _ = os.Chmod(path, 0o444) }, nil
}
