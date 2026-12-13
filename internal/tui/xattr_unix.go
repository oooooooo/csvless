//go:build linux || darwin

package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// copyXattrs gives tmp the extended attributes of the file at path, and
// drops the POSIX ACL tmp inherited (see dropInheritedACL). On Linux the
// attributes include the POSIX ACL (system.posix_acl_access) and the
// SELinux label. Errors meaning the attribute can't be set here (no xattr support, trusted.* or a relabel
// needing privilege) are skipped, as vim's mch_copy_xattr does; any other
// is returned in warn for the footer. An attribute removed from the
// original meanwhile is skipped too: there is nothing left to keep. err
// is an inherited ACL that tmp still has.
func copyXattrs(tmp *os.File, path string) (warn, err error) {
	if err := dropInheritedACL(tmp); err != nil {
		return nil, err
	}
	names, err := listXattrs(path)
	if err != nil {
		return ignorableXattr(err), nil
	}
	var errs []error
	for _, name := range names {
		val, err := getXattr(path, name)
		if errors.Is(err, errNoXattr) {
			continue
		}
		if err == nil {
			err = unix.Fsetxattr(int(tmp.Fd()), name, val, 0)
		}
		if err = ignorableXattr(err); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("extended attributes not kept: %w", errors.Join(errs...)), nil
	}
	return nil, nil
}

// dropInheritedACL removes the POSIX ACL tmp inherited from its
// directory's default ACL, so tmp ends with the original's ACL (copied
// after this) or none, as with vim and GNU sed. Kept, its entries took
// effect with the original's mode and could let in a user the original
// kept out. Not ignorableXattr: a refused removal leaves that ACL.
func dropInheritedACL(tmp *os.File) error {
	if aclXattr == "" {
		return nil
	}
	err := unix.Fremovexattr(int(tmp.Fd()), aclXattr)
	if err == nil || errors.Is(err, errNoXattr) || errors.Is(err, unix.ENOTSUP) {
		return nil
	}
	return fmt.Errorf("can't drop the directory's default ACL: %w", err)
}

func ignorableXattr(err error) error {
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		return nil
	}
	return err
}

// listXattrs and getXattr retry when the list or value grows between
// asking its size and reading it (ERANGE).
func listXattrs(path string) ([]string, error) {
	for {
		n, err := unix.Listxattr(path, nil)
		if err != nil || n == 0 {
			return nil, err
		}
		buf := make([]byte, n)
		n, err = unix.Listxattr(path, buf)
		if errors.Is(err, unix.ERANGE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var names []string
		for _, name := range bytes.Split(buf[:n], []byte{0}) {
			if len(name) > 0 {
				names = append(names, string(name))
			}
		}
		return names, nil
	}
}

// getxattr is unix.Getxattr; a test replaces it to have another program
// remove the attribute at an exact point of a save.
var getxattr = unix.Getxattr

func getXattr(path, name string) ([]byte, error) {
	for {
		n, err := getxattr(path, name, nil)
		if err != nil {
			return nil, err
		}
		buf := make([]byte, n)
		n, err = getxattr(path, name, buf)
		if errors.Is(err, unix.ERANGE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
}
