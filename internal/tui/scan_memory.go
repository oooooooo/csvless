package tui

import (
	"hash/maphash"
	"iter"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oooooooo/csvless/internal/sortview"
)

const (
	// sortRowCost is what a sort allocates per row besides the cells: a
	// string each, and what sortview.Compute allocates.
	sortRowCost = 16 + sortLastCost
	// sortLastCost is the part of it allocated once the cells are read.
	sortLastCost = sortview.RowCost
	// spareMemory is left to everything else running.
	spareMemory = 128 << 20
	// memoryPoll is how often a sort looks at how much is left.
	memoryPoll = 20 * time.Millisecond
)

// sortWithin runs sort, of n rows, in the memory free says there is. ok is
// false if there isn't enough: from the start, or once sort has read cells
// for a while, when it is told to give up. Going on until the system ends
// the program would lose the edits not saved. qsv refuses a sort likewise;
// what the cells take isn't known here before they are read, nor what
// other programs take meanwhile, so it is looked at again on the way. Once
// the cells are read, room was left for the rest (sortLastCost), and
// finishing frees the memory as soon as giving up would: sort goes on then.
func sortWithin(free func() (uint64, bool), n int, sort func(giveUp *atomic.Bool) []uint32) (order []uint32, ok bool) {
	short := func(cost, spare uint64) bool {
		left, known := free()
		return known && left < uint64(n)*cost+spare
	}
	if short(sortRowCost, 0) {
		return nil, false
	}
	var giveUp atomic.Bool
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		for {
			// Not at once: a small sort is done before the first look,
			// however little is left.
			select {
			case <-done:
				return
			case <-time.After(memoryPoll):
			}
			if short(sortLastCost, spareMemory) {
				giveUp.Store(true)
				return
			}
		}
	}()
	order = sort(&giveUp)
	close(done)
	<-watched
	if order != nil {
		return order, true
	}
	// The cells read are garbage now, and other programs need the room.
	debug.FreeOSMemory()
	return nil, false
}

const (
	// maxProfileRoom is how much memory S may use to tell the values of a
	// column apart, enough for some 8 million short ones. A limit on them
	// is what qsv's --mode-cardinality-cap is.
	maxProfileRoom = 1 << 30
	// valueCost is what one value takes in a map besides its bytes, with
	// the room the map grows into, as measured.
	valueCost = 128
)

// profileRoom is the room for a column's values: most, but no more than
// a quarter of what free says is left. Garbage not yet collected comes on top:
// up to twice the room in all, as measured.
func profileRoom(most int64, free func() (uint64, bool)) int64 {
	if left, known := free(); known && left/4 < uint64(most) {
		return int64(left / 4)
	}
	return most
}

// tooManyToCount stands for the number of values past the room for them.
const tooManyToCount = "too many to count"

// valueCounts counts how often each value of a column is there. The
// goroutines counting share it: with a map each, a value all of them met
// would take the room as often, and the limit would hang on the number of
// processors.
type valueCounts struct {
	left   atomic.Int64 // of the room, in bytes
	shards [256]struct {
		mu     sync.Mutex
		counts map[string]int
	}
	seed maphash.Seed
}

func newValueCounts(room int64) *valueCounts {
	c := &valueCounts{seed: maphash.MakeSeed()}
	c.left.Store(room)
	for i := range c.shards {
		c.shards[i].counts = make(map[string]int)
	}
	return c
}

// full reports whether a value didn't fit: the counts are of no use then.
func (c *valueCounts) full() bool { return c.left.Load() < 0 }

func (c *valueCounts) add(v string, n int) {
	s := &c.shards[maphash.String(c.seed, v)%uint64(len(c.shards))]
	s.mu.Lock()
	defer s.mu.Unlock()
	known := len(s.counts)
	s.counts[v] += n
	if len(s.counts) != known {
		c.left.Add(-valueSize(v))
	}
}

func valueSize(v string) int64 { return int64(valueCost + len(v)) }

// unique is how many values there are; uncounted, that they didn't fit.
func (c *valueCounts) unique() (n int, uncounted bool) {
	if c.full() {
		return 0, true
	}
	for i := range c.shards {
		n += len(c.shards[i].counts)
	}
	return n, false
}

// all is each value with its count, none if they didn't fit.
func (c *valueCounts) all() iter.Seq2[string, int] {
	return func(yield func(string, int) bool) {
		if c.full() {
			return
		}
		for i := range c.shards {
			for v, n := range c.shards[i].counts {
				if !yield(v, n) {
					return
				}
			}
		}
	}
}

// counterRoom is how much a valueCounter holds back.
const counterRoom = 2 << 20

// valueCounter is one goroutine's counts not yet in the shared ones: the
// few values most columns have are counted without waiting for others.
type valueCounter struct {
	to     *valueCounts
	counts map[string]int
	size   int64
}

func (c *valueCounts) counter() *valueCounter {
	return &valueCounter{to: c, counts: make(map[string]int)}
}

func (c *valueCounter) add(v string) {
	known := len(c.counts)
	c.counts[v]++
	if len(c.counts) == known {
		return
	}
	if c.size += valueSize(v); c.size > counterRoom {
		c.flush()
	}
}

func (c *valueCounter) flush() {
	for v, n := range c.counts {
		if c.to.full() {
			break
		}
		c.to.add(v, n)
	}
	clear(c.counts)
	c.size = 0
}
