package tui

import "golang.org/x/sys/unix"

// aclXattr is empty: macOS keeps a file's ACL outside its xattrs.
const aclXattr = ""

// errNoXattr is what reading an attribute the file doesn't have fails
// with.
const errNoXattr = unix.ENOATTR
