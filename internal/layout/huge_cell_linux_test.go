package layout

import (
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// These tests run on Linux only, as the ones of Go's bytes package that
// use unreadable memory do: the code tested is the same on every system.

// TestHugeCell_OnlyTheStartIsRead: a real CSV in the wild (this project's
// own sample data) can have a single quoted field hundreds of KB long, and
// going through all of it makes drawing a single screen take seconds. What
// is shown must come from the start of the cell alone.
func TestHugeCell_OnlyTheStartIsRead(t *testing.T) {
	for name, text := range map[string]string{
		"Japanese":         "日本語のテスト、",
		"with line breaks": "日本語のテスト、\n",
		"ASCII":            "hello world ",
		"joined emoji":     "👩🏽‍💻",
	} {
		cell := unreadablePastStart(t, strings.Repeat(text, 100000))
		for _, tc := range []struct {
			name string
			// width is how wide what f makes of cell is.
			width     func() int
			low, high int
		}{
			{"Truncate", func() int { return Width(Truncate(cell, 20)) }, 19, 20},
			{"WidthCapped", func() int { return WidthCapped(cell, 20) }, 20, 20},
			// It keeps more than is shown, bounded by the column's width.
			{"PrepareCell", func() int { return Width(PrepareCell(cell, 40)) }, 40, 400},
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("read past the start of the cell: %v", r)
					}
				}()
				if got := tc.width(); got < tc.low || got > tc.high {
					t.Errorf("width %d, want %d to %d", got, tc.low, tc.high)
				}
			})
		}
	}
}

// unreadablePastStart is s in memory of its own, of which only the first
// two pages can be read: joined emoji take up to 4 KB (see BytesPerCell).
// Reading any other faults.
func unreadablePastStart(t *testing.T, s string) string {
	t.Helper()
	b, err := syscall.Mmap(-1, 0, len(s), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Munmap(b) })
	copy(b, s)
	if err := syscall.Mprotect(b[2*syscall.Getpagesize():], syscall.PROT_NONE); err != nil {
		t.Fatal(err)
	}
	return unsafe.String(&b[0], len(b))
}
