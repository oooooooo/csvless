//go:build unix

package csvindex

import "syscall"

// openNonblock keeps opening a FIFO from waiting for a writer, so
// OpenRegular can look at what it opened and refuse it. Reads from a
// regular file ignore the flag.
const openNonblock = syscall.O_NONBLOCK

// keepsMappedOpen is whether a File keeps its file open once it is mapped:
// here to ask for its size, as another program can cut it short.
const keepsMappedOpen = true
