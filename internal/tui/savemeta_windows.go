package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// x/sys/windows has no wrappers for these.
var (
	getKernelObjectSecurity = windows.NewLazySystemDLL("advapi32.dll").NewProc("GetKernelObjectSecurity")
	findFirstStream         = windows.NewLazySystemDLL("kernel32.dll").NewProc("FindFirstStreamW")
	findNextStream          = windows.NewLazySystemDLL("kernel32.dll").NewProc("FindNextStreamW")
)

// volumeHas reports whether the volume h is on has feature, one of the
// FILE_ flags of GetVolumeInformation.
func volumeHas(h windows.Handle, feature uint32) bool {
	var flags uint32
	err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, nil, 0)
	return err == nil && flags&feature != 0
}

func aclError(err error) error { return fmt.Errorf("can't keep the file's permissions: %w", err) }

// copyACL gives tmp the ACL (the DACL, who may do what) of the file at
// path, as vim does. It is copied as it is: SetSecurityInfo would work out
// the inherited entries again from the folder, and a file moved from a
// private folder would take the new folder's. createTemp gave tmp the
// same entries, marked as its own; where this user may not change them (a
// network share that lets them only change files), that will do.
func copyACL(tmp *os.File, path string) error {
	sd, err := aclAt(path)
	if err != nil {
		return aclError(err)
	}
	if sd == nil {
		return nil
	}
	if err := setACL(tmp.Name(), sd); err != nil {
		if has, e := aclAt(tmp.Name()); e != nil || has == nil || !sameEntries(has, sd) {
			return aclError(err)
		}
	}
	return nil
}

// sameEntries reports whether a and b let the same people do the same,
// whether or not an entry is marked as inherited.
func sameEntries(a, b *windows.SECURITY_DESCRIPTOR) bool {
	ea, oka := entries(a)
	eb, okb := entries(b)
	return oka && okb && slices.EqualFunc(ea, eb, bytes.Equal)
}

// entries is the DACL's entries, less their inherited marks. ok is false
// for no DACL, which lets in everyone.
func entries(sd *windows.SECURITY_DESCRIPTOR) (all [][]byte, ok bool) {
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil, false
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			return nil, false
		}
		e := bytes.Clone(unsafe.Slice((*byte)(unsafe.Pointer(ace)), ace.Header.AceSize))
		e[1] &^= windows.INHERITED_ACE // AceFlags
		all = append(all, e)
	}
	return all, true
}

// openFor opens the file at path for access, letting others do anything.
func openFor(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, 0, 0)
}

// aclAt is the ACL of the file at path, or nil on a volume without them.
func aclAt(path string) (*windows.SECURITY_DESCRIPTOR, error) {
	h, err := openFor(path, windows.READ_CONTROL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if !volumeHas(h, windows.FILE_PERSISTENT_ACLS) {
		return nil, nil
	}
	size := uint32(1024)
	for {
		buf := make([]uint64, size/8+1) // aligned for a descriptor
		ok, _, err := getKernelObjectSecurity.Call(uintptr(h), windows.DACL_SECURITY_INFORMATION,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*8), uintptr(unsafe.Pointer(&size)))
		if ok != 0 {
			return (*windows.SECURITY_DESCRIPTOR)(unsafe.Pointer(&buf[0])), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, err
		}
	}
}

func setACL(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	// Windows drops the mark that the inherited entries follow the folder
	// (auto-inherited) unless it is asked for.
	if control&windows.SE_DACL_AUTO_INHERITED != 0 {
		if err := sd.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
			return err
		}
	}
	h, err := openFor(path, windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd)
}

// keptAttributes are the attributes a save keeps. The rest say how the
// file is stored (compressed, sparse), which the folder decides for a new
// one.
const keptAttributes = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN |
	windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED

// copyAttributes gives tmp cur's attributes and creation time.
func copyAttributes(tmp *os.File, cur os.FileInfo) error {
	d, ok := cur.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return nil
	}
	info := struct { // FILE_BASIC_INFO; a zero time is left as it is
		creation, access, write, change int64
		attributes, _                   uint32
	}{
		creation: int64(d.CreationTime.HighDateTime)<<32 | int64(d.CreationTime.LowDateTime),
		// Any write to a file sets archive: changed since the last backup.
		attributes: d.FileAttributes&keptAttributes | windows.FILE_ATTRIBUTE_ARCHIVE,
	}
	return windows.SetFileInformationByHandle(windows.Handle(tmp.Fd()), windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
}

// copyStreams gives tmp the alternate streams of the file at path, as vim
// does: the mark of a file from the internet (Zone.Identifier) is one.
func copyStreams(tmp *os.File, path string) error {
	if !volumeHas(windows.Handle(tmp.Fd()), windows.FILE_NAMED_STREAMS) {
		return nil
	}
	names, err := streams(path)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		if err := copyStream(tmp.Name()+name, path+name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func copyStream(to, from string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

// streams is the alternate streams of the file at path, as ":name".
func streams(path string) ([]string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var data struct { // WIN32_FIND_STREAM_DATA
		size int64
		name [windows.MAX_PATH + 36]uint16
	}
	h, _, err := findFirstStream.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&data)), 0)
	if windows.Handle(h) == windows.InvalidHandle {
		if errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = windows.FindClose(windows.Handle(h)) }()
	var names []string
	for {
		// ":name:$DATA"; the file's contents are the stream "::$DATA".
		if name := strings.TrimSuffix(windows.UTF16ToString(data.name[:]), ":$DATA"); name != ":" {
			names = append(names, name)
		}
		if ok, _, err := findNextStream.Call(h, uintptr(unsafe.Pointer(&data))); ok == 0 {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) {
				return names, nil
			}
			return names, err
		}
	}
}
