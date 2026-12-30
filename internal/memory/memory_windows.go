// Package memory tells how much more memory csvless can take before the
// system refuses it.
package memory

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// x/sys/windows has no wrapper for this.
var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// memoryStatusEx is MEMORYSTATUSEX.
type memoryStatusEx struct {
	length, memoryLoad                  uint32
	totalPhys, availPhys                uint64
	totalPageFile, availPageFile        uint64
	totalVirtual, availVirtual, availEx uint64
}

// Available is how many bytes csvless can still take: Windows refuses
// memory past what it can keep in RAM and the page file together. known is
// false if it doesn't say.
func Available() (free uint64, known bool) {
	var s memoryStatusEx
	s.length = uint32(unsafe.Sizeof(s))
	if ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))); ok == 0 {
		return 0, false
	}
	return min(s.availPageFile, s.availVirtual), true
}
