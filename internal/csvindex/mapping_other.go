//go:build !windows

package csvindex

import (
	"os"

	"github.com/edsrzf/mmap-go"
)

// mapping is a file mapped to read it.
type mapping = mmap.MMap

// mapFile maps all there is of f, which must not be empty. The mapping
// outlives f being closed.
func mapFile(f *os.File) (mapping, error) { return mmap.Map(f, mmap.RDONLY, 0) }
