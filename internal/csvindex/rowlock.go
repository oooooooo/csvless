package csvindex

import (
	"sync"
	"sync/atomic"
)

const (
	// rowLocks is how many locks the rows share once a rowLock is split,
	// more than the CPUs of most computers.
	rowLocks = 128
	// rowsPerLock is how many rows in a row share one.
	rowsPerLock = 1024
)

// rowLock is a sync.RWMutex that, once split, readers of different rows
// don't wait for each other with. Taking a sync.RWMutex for reading writes
// to it: a scan with a goroutine on every CPU, taking it for each row, spent
// most of its time passing that one piece of memory around
// (golang.org/issue/17973). Split, rows have different locks, and a writer
// takes all of them, as in github.com/jonhoo/drwmutex. The indexer, which
// writes all the time, splits it when it is done.
type rowLock struct {
	first sync.RWMutex
	rows  atomic.Pointer[[rowLocks]paddedLock] // nil until split; set with first taken for writing
	taken *[rowLocks]paddedLock                // those the writer that has first has too
}

// paddedLock lies far enough from the next one in memory for the CPUs using
// them not to wait for each other.
type paddedLock struct {
	sync.RWMutex
	_ [128]byte
}

// Lock takes the lock for writing: nobody else has it then, for any row.
func (l *rowLock) Lock() {
	l.first.Lock()
	l.taken = l.rows.Load()
	if l.taken != nil {
		for i := range l.taken {
			l.taken[i].Lock()
		}
	}
}

// Unlock ends Lock.
func (l *rowLock) Unlock() {
	if l.taken != nil {
		for i := range l.taken {
			l.taken[i].Unlock()
		}
	}
	l.first.Unlock()
}

// Split gives the rows, n of them, different locks from now on, if there
// are enough for a scan to gain by it. It is called once, between Lock and
// Unlock, after the last write there: a reader doesn't wait for the Unlock.
func (l *rowLock) Split(n int) {
	if n >= rowLocks*rowsPerLock {
		l.rows.Store(new([rowLocks]paddedLock))
	}
}

// RLock takes the lock for reading what is no row's.
func (l *rowLock) RLock() { l.first.RLock() }

// RUnlock ends RLock.
func (l *rowLock) RUnlock() { l.first.RUnlock() }

// row is the lock to take for reading row i. All of the File may be read
// with it, as with RLock.
func (l *rowLock) row(i int) *sync.RWMutex {
	rows := l.rows.Load()
	if rows == nil {
		// Should it be split before this one is taken, a writer still
		// takes this one too.
		return &l.first
	}
	// The goroutines of a scan go through ranges of the same length side
	// by side: spread by multiplication, two that meet at a lock part
	// again.
	const spread = 0x9E3779B97F4A7C15
	return &rows[uint64(i/rowsPerLock)*spread>>32%rowLocks].RWMutex
}
