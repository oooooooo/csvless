package tui

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pathSeparators are the characters that end a path's directory part.
const pathSeparators = "\\/:"

// hardLinked reports whether the file at path has another name. Windows's
// FileInfo carries no link count, so it is read from the file, opened for
// its attributes only, which works while another program keeps the file to
// itself. A count that can't be read (no access, a share that refuses the
// handle) counts as linked: the user is then asked, where "not linked"
// would split the names without a word.
func hardLinked(path string, _ os.FileInfo) bool {
	h, err := openFor(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return true
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var d windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &d) != nil {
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
	if err := copyACL(tmp.Name(), path); err != nil {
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

// replacesMapped is volumeReplacesMapped, for tests to replace.
var replacesMapped = volumeReplacesMapped

// posixRename is FILE_SUPPORTS_POSIX_UNLINK_RENAME, not in x/sys/windows.
const posixRename = 0x400

// volumeReplacesMapped reports whether a file at path can be replaced while
// it is mapped: with the POSIX rename of NTFS on Windows 10 and later, but
// not on exFAT or a share, whose server may say it has one and still refuse.
func volumeReplacesMapped(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	root := make([]uint16, windows.MAX_LONG_PATH)
	if windows.GetVolumePathName(p, &root[0], uint32(len(root))) != nil ||
		windows.GetDriveType(&root[0]) == windows.DRIVE_REMOTE {
		return false
	}
	h, err := openFor(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return volumeHas(h, posixRename)
}

// busy reports whether a rename failed with err as it does while another
// program has the file open. A file this user may not replace fails with
// the same error, and is only found out by trying again.
func busy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// follow returns what gives the FileInfo of the file at path, info now,
// after a rename. On exFAT a file is identified by its place in the folder,
// which a name of another length can change. It is read from a handle kept
// over the rename: the file at the new path may be another program's by
// then. The handle, for attributes only, is in no one's way.
func follow(path string, info os.FileInfo) func() os.FileInfo {
	h, err := openFor(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return func() os.FileInfo { return info }
	}
	f := os.NewFile(uintptr(h), path)
	return func() os.FileInfo {
		defer func() { _ = f.Close() }()
		if now, err := f.Stat(); err == nil {
			return now
		}
		return info
	}
}
