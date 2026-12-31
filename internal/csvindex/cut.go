package csvindex

import (
	"errors"
	"runtime"
	"runtime/debug"
)

// ErrCutShort is a read of a row that is no longer in the file: another
// program cut the file short after Open mapped it.
var ErrCutShort = errors.New("cut short by another program since it was opened")

// A read of the mapping past the end of a file cut short since it was
// mapped faults (SIGBUS), and the Go runtime kills the process for it
// unless the goroutine asked for a panic instead (debug.SetPanicOnFault,
// which cmd/go uses the same way for its mmap'd module index). Every
// read of the mapping runs between guard and endGuard: a fault then
// fails that read, marks the file cut short (see markCut), and later
// reads of rows past the new end fail without touching the mapping.
//
// Usage, in a method with a result failed reports the cut through:
//
//	defer endGuard(f, guard(), &result, failed)
func guard() bool { return debug.SetPanicOnFault(true) }

// fault is what a panic from SetPanicOnFault carries: a runtime error
// with the faulting address. Anything else, a callback's own panic among
// them, is panicked again.
type fault interface {
	runtime.Error
	Addr() uintptr
}

// endGuard ends guard. On a fault it marks f cut short and sets *result
// to failed.
func endGuard[T any](f *File, old bool, result *T, failed T) {
	debug.SetPanicOnFault(old)
	if r := recover(); r != nil {
		if _, ok := r.(fault); !ok {
			panic(r)
		}
		f.markCut()
		*result = failed
	}
}

// endAheadGuard ends guard for a read that is made again if it fails: a
// fault only sets *ok to false.
func endAheadGuard(old bool, ok *bool) {
	debug.SetPanicOnFault(old)
	if r := recover(); r != nil {
		if _, isFault := r.(fault); !isFault {
			panic(r)
		}
		*ok = false
	}
}

// markCut records that f was found cut short: rows past the file's
// length now are refused from here on (see readable), and CutShort's
// channel is closed. hadBOM is read without f.mu: the callers hold it, or
// are the indexer, its only writer.
func (f *File) markCut() {
	limit, _ := f.contentSize() // 0 if it can't be told
	// cutLimit is the limit plus 1, so that 0 is a file not cut.
	next := limit + 1
	for {
		cur := f.cutLimit.Load()
		if (cur != 0 && cur <= next) || f.cutLimit.CompareAndSwap(cur, next) {
			break
		}
	}
	f.closeCut()
}

func (f *File) closeCut() {
	f.cutOnce.Do(func() {
		if f.cut != nil {
			close(f.cut)
		}
	})
}

// readable reports whether content up to end is still in the file. A row
// past the cut is refused rather than read: reading it faults again, and
// what the file holds there now, if anything, is not the row.
func (f *File) readable(end int64) bool {
	l := f.cutLimit.Load()
	return l == 0 || end < l
}

// minPageSize divides the size of a page on every system.
const minPageSize = 4096

// findCut marks f cut short if the file now ends before the line ending of
// the row that ends at end, or before the last byte of a last row that has
// none. The rest of a cut file's last page reads as zeros rather than
// faulting, and a line ending is never zero, so only a zero there is worth
// asking for the file's length: that costs far more than reading a row.
// Callers hold f.mu, and call it under guard.
func (f *File) findCut(end int64) {
	// Shift_JIS is read from its decoding, whose offsets aren't the file's.
	if f.data == nil || f.encoding == EncodingShiftJIS {
		return
	}
	at := min(end, int64(len(f.content))-1)
	// The first byte of a page may be gone with all of the row before it
	// still there. Reading it would fault, and fail the row's read.
	startsPage := (at+int64(len(f.data)-len(f.content)))%minPageSize == 0
	if !startsPage && f.content[at] != 0 {
		return
	}
	if size, err := f.contentSize(); err == nil && size <= at {
		f.markCut()
	}
}

// contentSize is how much of content the file holds now.
func (f *File) contentSize() (int64, error) {
	if f.osFile == nil { // it can't have been cut (see keepsMappedOpen)
		return int64(len(f.content)), nil
	}
	info, err := f.osFile.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	if f.hadBOM {
		size -= int64(len(utf8BOM))
	}
	return max(size, 0), nil
}

// CutShort is closed once a read finds the file cut short by another
// program, or rows it can't find any more (see LostRows). It is nil, and never closed, for a File with nothing to
// reopen: one from OpenBytes or OpenGrowing.
func (f *File) CutShort() <-chan struct{} { return f.cut }

// Reopen opens the file again, as it is now, with the Options it was
// opened with. It is for a File from Open.
func (f *File) Reopen() (*File, error) {
	if f.path == "" {
		return nil, errors.New("nothing to reopen")
	}
	return Open(f.path, f.opts)
}
