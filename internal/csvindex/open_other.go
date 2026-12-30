//go:build !unix

package csvindex

// openNonblock is 0 where there are no FIFOs to keep an open from waiting
// on (see open_unix.go).
const openNonblock = 0

// keepsMappedOpen is false where a file that is open can't be replaced, as
// a save does, or deleted: Windows. The mapping stays without the handle,
// and the file can't be cut short under it, so its size needs no asking.
// Git closes the files it maps whole, too.
const keepsMappedOpen = false
