package memory

import (
	"runtime"
	"testing"
)

func TestAvailable_OnThisSystem(t *testing.T) {
	free, known := Available()
	if want := runtime.GOOS == "linux" || runtime.GOOS == "windows"; known != want {
		t.Fatalf("known = %v, want %v", known, want)
	}
	// This test itself would not run with less, and no machine has more.
	if known && (free < 10<<20 || free > 1<<50) {
		t.Errorf("%d bytes are available", free)
	}
}
