//go:build !linux && !darwin && !windows

package tui

import "os"

// copyXattrs is a no-op where golang.org/x/sys has no xattr calls.
func copyXattrs(*os.File, string) (warn, err error) { return nil, nil }
