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

// markCut records that f was found cut short: rows past the file's
// length now are refused from here on (see readable), and CutShort's
// channel is closed. hadBOM is read without f.mu: the callers hold it, or
// are the indexer, its only writer.
func (f *File) markCut() {
	limit := int64(0)
	if info, err := f.osFile.Stat(); err == nil {
		limit = info.Size()
		if f.hadBOM {
			limit -= int64(len(utf8BOM))
		}
	}
	// cutLimit is the limit plus 1, so that 0 is a file not cut.
	next := max(limit, 0) + 1
	for {
		cur := f.cutLimit.Load()
		if (cur != 0 && cur <= next) || f.cutLimit.CompareAndSwap(cur, next) {
			break
		}
	}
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

// CutShort is closed once a read finds the file cut short by another
// program. It is nil, and never closed, for a File with nothing to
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
