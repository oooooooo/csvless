package tui

import "golang.org/x/sys/unix"

// aclXattr is the xattr holding a file's POSIX ACL.
const aclXattr = "system.posix_acl_access"

// errNoXattr is what reading an attribute the file doesn't have fails
// with.
const errNoXattr = unix.ENODATA
