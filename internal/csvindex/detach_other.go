//go:build !windows

package csvindex

import "os"

// createCopy creates the temp file for a copy of the file, 0600.
func createCopy() (*os.File, error) { return os.CreateTemp("", "csvless-copy-*.csv") }
