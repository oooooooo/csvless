//go:build !darwin && !windows

package tui

import "os"

// copyACLAndFlags isn't needed: a POSIX ACL is an xattr.
func copyACLAndFlags(string, string, os.FileInfo) (warn, err error) { return nil, nil }

// dropACL isn't needed: the mode limits what an inherited ACL allows.
func dropACL(string) error { return nil }

// createPrivate creates the file name, which must not exist, for its owner
// alone.
func createPrivate(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
}
