package tui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// copyACLAndFlags gives the file tmp, about to replace cur (the file at
// path), its ACL, or none if it has none, and Finder's hidden flag. macOS
// keeps neither in the xattrs. It comes after the xattrs, which the ACL can
// deny writing, and before the mode, which lets in users the ACL can deny.
// Unlike with Apple's copyfile(3), entries inherited from the directory
// don't stay: they could let in a user the original keeps out. err is an
// ACL that could not be copied: without it the file could be read by more
// users. warn is a flag that could not.
func copyACLAndFlags(tmp, path string, cur os.FileInfo) (warn, err error) {
	acl, err := readACL(path)
	if err == nil {
		if acl == nil {
			err = dropACL(tmp)
		} else {
			err = writeACL(tmp, acl)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("can't keep the file's ACL: %w", err)
	}
	if st, ok := cur.Sys().(*syscall.Stat_t); ok && st.Flags&unix.UF_HIDDEN != 0 {
		if err := unix.Chflags(tmp, unix.UF_HIDDEN); err != nil {
			warn = fmt.Errorf("hidden flag not kept: %w", err)
		}
	}
	return warn, nil
}

// dropACL removes the ACL of the file at path, if it has one, or may have:
// an ACL can deny its owner reading it, but not removing it.
func dropACL(path string) error {
	if acl, err := readACL(path); err == nil && acl == nil {
		return nil
	}
	return writeACL(path, noACL)
}

// createPrivate creates the file name, which must not exist, for its owner
// alone. Whatever its mode, a file created as usual can be read by those
// its directory's inheritable ACL entries allow, and by who opened it then
// even once they are gone.
func createPrivate(name string) (*os.File, error) {
	path, err := unix.BytePtrFromString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	const (
		noInherit = 1 << 17               // KAUTH_FILESEC_NO_INHERIT, in the ACL's flags
		noID      = uintptr(^uint32(100)) // KAUTH_UID_NONE and KAUTH_GID_NONE: the usual owner and group
		flags     = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL | unix.O_CLOEXEC
	)
	filesec := newFilesec(binary.NativeEndian.AppendUint32(slices.Clip(noACL), noInherit))
	for {
		// x/sys has no function for it, and marks every direct system call
		// on macOS deprecated.
		//nolint:staticcheck
		fd, _, errno := unix.Syscall6(unix.SYS_OPEN_EXTENDED, uintptr(unsafe.Pointer(path)), flags,
			noID, noID, 0o600, uintptr(unsafe.Pointer(&filesec[0])))
		switch errno {
		case 0:
			return os.NewFile(fd, name), nil
		case unix.EINTR:
		case unix.EINVAL, unix.ENOTSUP:
			// A file system without ACLs.
			return os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		default:
			return nil, &os.PathError{Op: "open", Path: name, Err: errno}
		}
	}
}

// An ACL goes in and out of the kernel in a struct kauth_filesec
// (sys/kauth.h): a magic number, the GUIDs of an owner and a group, which
// it doesn't look at, and the ACL: how many entries, flags, and the
// entries.
const (
	filesecMagic  = 0x012cc16d
	filesecCount  = 4 + 16 + 16
	filesecHeader = filesecCount + 4 + 4
	filesecEntry  = 16 + 4 + 4
	filesecMax    = filesecHeader + 128*filesecEntry
	filesecNoACL  = 0xffffffff // for the number of entries
)

// noACL is the ACL that removes a file's.
var noACL = binary.NativeEndian.AppendUint32(nil, filesecNoACL)

// newFilesec is a struct kauth_filesec with acl, which is what readACL
// returned or begins with noACL.
func newFilesec(acl []byte) []byte {
	filesec := make([]byte, max(filesecHeader, filesecCount+len(acl)))
	binary.NativeEndian.PutUint32(filesec, filesecMagic)
	copy(filesec[filesecCount:], acl)
	return filesec
}

// securityOnly asks getattrlist(2) and setattrlist(2) for the ACL alone.
var securityOnly = unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}

// readACL is the ACL of the file at path, from its number of entries on;
// nil if it has none, or its file system has no ACLs.
func readACL(path string) ([]byte, error) {
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	// The length of all this, where the ACL is from ref on, its length,
	// and the ACL.
	const ref = 4
	buf := make([]byte, ref+8+filesecMax)
	list := securityOnly
	for {
		// Direct, as in createPrivate.
		//nolint:staticcheck
		_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&list)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
		switch errno {
		case 0:
		case unix.EINTR:
			continue
		case unix.EINVAL, unix.ENOTSUP:
			return nil, nil
		default:
			return nil, errno
		}
		break
	}
	start := ref + int(int32(binary.NativeEndian.Uint32(buf[ref:])))
	length := int(binary.NativeEndian.Uint32(buf[ref+4:]))
	if length == 0 {
		return nil, nil
	}
	if start < ref || length < filesecHeader || length > len(buf)-start {
		return nil, errors.New("unexpected answer from getattrlist")
	}
	acl := buf[start+filesecCount : start+length]
	if bytes.HasPrefix(acl, noACL) {
		return nil, nil
	}
	return acl, nil
}

// writeACL gives the file at path the ACL that readACL returned, or noACL.
func writeACL(path string, acl []byte) error {
	filesec := newFilesec(acl)
	buf := binary.NativeEndian.AppendUint32(nil, 8) // where it is, from here on
	buf = binary.NativeEndian.AppendUint32(buf, uint32(len(filesec)))
	buf = append(buf, filesec...)
	list := securityOnly
	for {
		if err := unix.Setattrlist(path, &list, buf, 0); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
