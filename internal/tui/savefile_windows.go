package tui

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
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

// copyMetadata gives tmp, about to replace cur (the file at path), cur's
// ACL, alternate streams, attributes and creation time. An ACL that can't
// be kept is an error: the folder's may let in someone it kept out. warn
// is what else could not be kept: the save goes ahead without it. The
// attributes come last, as a read-only file takes no streams.
func copyMetadata(tmp *os.File, path string, cur os.FileInfo) (warn, err error) {
	if err := copyACL(tmp, path); err != nil {
		return nil, err
	}
	if err := copyStreams(tmp, path); err != nil {
		warn = fmt.Errorf("alternate streams not kept: %w", err)
	}
	return warn, copyAttributes(tmp, cur)
}

// createTemp creates the file name, which must not exist, to replace the
// file at path. perm 0600, over an existing file, gives it that file's ACL
// as it is made: anyone who opened it with the folder's ACL first would
// keep that access.
func createTemp(name string, perm os.FileMode, path string) (*os.File, error) {
	var sa *windows.SecurityAttributes
	if perm == 0o600 {
		sd, err := aclAt(path)
		if err != nil {
			return nil, aclError(err)
		}
		// Protected, or Windows adds the folder's entries.
		if sd != nil {
			if err := sd.SetControl(windows.SE_DACL_PROTECTED, windows.SE_DACL_PROTECTED); err != nil {
				return nil, aclError(err)
			}
			sa = &windows.SecurityAttributes{SecurityDescriptor: sd}
			sa.Length = uint32(unsafe.Sizeof(*sa))
		}
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}

// removeTemp removes the temp file of a save that failed. Its ACL may not
// let this user delete it, but they own it and can change that.
func removeTemp(name string) {
	if os.Remove(name) == nil {
		return
	}
	if sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;OW)"); err == nil && setACL(name, sd) == nil {
		_ = os.Remove(name)
	}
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
