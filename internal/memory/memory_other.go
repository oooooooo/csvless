//go:build !linux && !windows

// Package memory tells how much more memory csvless can take before the
// system kills it for it.
package memory

// Available is unknown: macOS adds swap as it is needed, so the memory it
// has free now tells little, and a guess would refuse sorts that work.
func Available() (free uint64, known bool) { return 0, false }
