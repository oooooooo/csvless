package testenv

import (
	"errors"
	"runtime"
	"syscall"
	"testing"
)

// errUserMappedFile is ERROR_USER_MAPPED_FILE: Windows refuses to shorten a
// file, or to write it anew in place, while a program has it mapped.
const errUserMappedFile = syscall.Errno(1224)

// SkipIfMapped skips the rest of the test when err is Windows refusing to
// shorten a file that csvless shows: what the test covers can't happen
// there. Call it with the error of the write, before failing for it.
func SkipIfMapped(t *testing.T, err error) {
	t.Helper()
	if runtime.GOOS == "windows" && errors.Is(err, errUserMappedFile) {
		t.Skip("Windows doesn't shorten a mapped file:", err)
	}
}
