//go:build !windows

package tui

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// readOnly reports whether cur, the file at path, may not be written:
// no write bit at all (which root could write anyway), or no write access
// for this user (another user's file, or an ACL).
func readOnly(path string, cur os.FileInfo) bool {
	return cur.Mode().Perm()&0o222 == 0 || errors.Is(unix.Access(path, unix.W_OK), unix.EACCES)
}

// pathSeparators are the characters that end a path's directory part.
const pathSeparators = "/"

// hardLinked reports whether cur has another name besides path.
func hardLinked(_ string, cur os.FileInfo) bool {
	st, ok := cur.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}

// copyMetadata gives tmp, about to replace cur (the file at path), cur's
// extended attributes, owner, group and mode, in vim's order: the POSIX
// ACL is an xattr whose group entry sets the group bits, so the mode
// comes last, after chown too, which clears the setuid and setgid bits.
// Only root can give a file away, so a failed chown is no error (GNU sed
// and perl -i ignore it too); when even the group can't be kept, the
// group's bits are dropped rather than granted to the user's own group,
// as vim does. macOS has an ACL that is no xattr, copied before the mode
// lets anyone in; a save that can't keep it fails. warn is the xattrs and
// flags that could not be copied: the save goes ahead without them.
func copyMetadata(tmp *os.File, path string, cur os.FileInfo) (warn, err error) {
	if warn, err = copyXattrs(tmp, path); err != nil {
		return nil, err
	}
	mode := cur.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	if st, ok := cur.Sys().(*syscall.Stat_t); ok {
		uid, gid := int(st.Uid), int(st.Gid)
		if tmp.Chown(uid, gid) != nil && tmp.Chown(-1, gid) != nil {
			mode &^= 0o070
		}
	}
	more, err := copyACLAndFlags(tmp.Name(), path, cur)
	if err != nil {
		return nil, err
	}
	if err := tmp.Chmod(mode); err != nil {
		return nil, err
	}
	if warn != nil && more != nil {
		return fmt.Errorf("%w; %w", warn, more), nil
	}
	return errors.Join(warn, more), nil
}

// syncDirectory makes a rename in dir durable. Some file systems can't
// sync a directory (EINVAL); the save has landed anyway.
func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		err = nil
	}
	return errors.Join(err, d.Close())
}

// makeReplaceable is a no-op: a rename may replace a read-only file.
func makeReplaceable(string, os.FileInfo) (restore func(), err error) { return func() {}, nil }

// createTemp creates the file name, which must not exist.
func createTemp(name string, perm os.FileMode, _ string) (*os.File, error) {
	if perm == 0o600 {
		return createPrivate(name)
	}
	return os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
}

// removeTemp removes the temp file of a save that failed. On macOS the
// original's ACL, once copied, can deny that.
func removeTemp(name string) {
	if os.Remove(name) != nil && dropACL(name) == nil {
		_ = os.Remove(name)
	}
}

// busy is false: here a rename replaces a file whoever has it open.
func busy(error) bool { return false }

// replacesMapped is true: a mapped file is no different.
func replacesMapped(string) bool { return true }

// copyACL isn't needed: it is for a save that waited for a busy file.
func copyACL(string, string) error { return nil }

// follow is info: a rename doesn't change it.
func follow(_ string, info os.FileInfo) func() os.FileInfo {
	return func() os.FileInfo { return info }
}
