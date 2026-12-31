package csvindex

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// mapping is a file mapped to read it.
type mapping []byte

// mapFile maps all there is of f, which must not be empty. The mapping
// outlives f being closed.
//
// mmap-go isn't used here: its Unmap flushes, a mapping only read from as
// well, and so waits until what was just written to the file, such as piped
// input's copy, is written out. x/exp/mmap doesn't, which this follows, but
// it doesn't give the bytes.
func mapFile(f *os.File) (mapping, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 || size != int64(int(size)) {
		return nil, errors.New("its size can't be mapped")
	}
	section, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY,
		uint32(size>>32), uint32(size), nil)
	if err != nil {
		return nil, os.NewSyscallError("CreateFileMapping", err)
	}
	// The view keeps the section open.
	defer func() { _ = windows.CloseHandle(section) }()
	addr, err := windows.MapViewOfFile(section, windows.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		return nil, os.NewSyscallError("MapViewOfFile", err)
	}
	// Not unsafe.Pointer(addr), which vet takes for a mistake: addr is no
	// Go memory.
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&addr)), int(size)), nil
}

// Unmap ends m, which must not be read from any more, and makes it nil.
func (m *mapping) Unmap() error {
	addr := uintptr(unsafe.Pointer(unsafe.SliceData(*m)))
	*m = nil
	return os.NewSyscallError("UnmapViewOfFile", windows.UnmapViewOfFile(addr))
}
