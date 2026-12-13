//go:build !unix

package csvindex

// openNonblock is 0 where there are no FIFOs to keep an open from waiting
// on (see open_unix.go).
const openNonblock = 0
