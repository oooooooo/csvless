package csvindex

import (
	"bytes"
	"sync"
	"sync/atomic"

	"github.com/oooooooo/csvless/internal/parallel"
)

const (
	// aheadPiece is how much a goroutine of scanAhead scans at a time. The
	// rows of two for each CPU are in memory at once.
	aheadPiece = 256 << 10
	// aheadAtLeast is how much data is worth more goroutines than one.
	aheadAtLeast = 4 << 20
)

// aheadRows is how many rows at most are kept of a piece, 512 KiB of them:
// inside quotes every line break looks like a row's end. Tests lower it.
var aheadRows = 64 << 10

// scanAll is scan, on all CPUs if data is large.
func scanAll(data []byte, delimiter []byte, visit func(Row) bool, noteLong func(r Row, end int), more func() bool) {
	workers := parallel.Workers(len(data))
	if len(data) < aheadAtLeast || workers < 2 {
		scan(data, delimiter, visit, noteLong, more)
		return
	}
	scanAhead(data, delimiter, aheadPiece, workers, visit, noteLong, more)
}

// scanAhead is scan with other goroutines scanning ahead of it, a piece of
// the data each. Whether a piece starts inside quotes shows only once
// everything before it was scanned, so they guess that it doesn't: that
// the first line break in it ends a record, as DuckDB's parallel reader
// does. This goroutine goes through the pieces in order and takes
// a piece's rows if its own scan comes to stand where that one started, in
// the same state: the rows from there on can only be the same. It scans
// the other pieces itself, and what is left of one with very many rows. So visit, noteLong and more are called as scan
// calls them, more once a piece.
//
// None of the goroutines is left when it returns or panics: the data may
// be unmapped then.
func scanAhead(data []byte, delimiter []byte, size, workers int, visit func(Row) bool, noteLong func(r Row, end int), more func() bool) {
	var stop atomic.Bool
	var wg sync.WaitGroup
	queue := make([]*aheadScan, 2*workers) // the pieces under way, piece i at i%len
	work := make(chan *aheadScan, len(queue))
	for range workers {
		wg.Go(func() {
			for p := range work {
				if !stop.Load() {
					p.scan(data, delimiter)
				}
				p.done <- struct{}{}
			}
		})
	}
	defer wg.Wait()
	defer close(work)
	defer stop.Store(true)

	pieces := (len(data) + size - 1) / size
	give := func(i int) {
		if i >= pieces {
			return
		}
		p := queue[i%len(queue)]
		p.from, p.to = i*size, min((i+1)*size, len(data))
		work <- p
	}
	for i := range queue {
		queue[i] = &aheadScan{done: make(chan struct{}, 1)}
		give(i)
	}

	stopped := false
	visitOn := func(r Row) bool {
		stopped = !visit(r)
		return !stopped
	}
	var st scanState
	for i := range pieces {
		if !more() {
			return
		}
		p := queue[i%len(queue)]
		<-p.done
		if p.ok {
			st = scanFrom(data[:p.start.pos], delimiter, st, visitOn, noteLong)
		}
		if !stopped && p.ok && st == p.start {
			for _, r := range p.rows {
				if r.long() && noteLong != nil {
					noteLong(r, p.ends[0])
					p.ends = p.ends[1:]
				}
				if !visitOn(r) {
					break
				}
			}
			st = p.end
		}
		if !stopped { // all of the piece, or what is left of it
			st = scanFrom(data[:p.to], delimiter, st, visitOn, noteLong)
		}
		if stopped {
			return
		}
		give(i + len(queue))
	}
	flushTail(data, st, visit, noteLong)
}

// aheadScan is the scan of data[from:to] by a goroutine of scanAhead.
type aheadScan struct {
	from, to   int
	done       chan struct{}
	ok         bool      // false if no record was seen to start, or data couldn't be read
	start, end scanState // where the scan started, and where it stands: at to, or before the row past aheadRows
	rows       []Row     // the records that end between
	ends       []int     // the exact ends of the long ones
}

func (p *aheadScan) scan(data []byte, delimiter []byte) {
	p.ok, p.rows, p.ends = false, p.rows[:0], p.ends[:0]
	// A file cut short: scanAhead's own goroutine reads the piece again,
	// and finds the cut there.
	defer endAheadGuard(guard(), &p.ok)
	first := 0
	if p.from > 0 {
		k := bytes.IndexByte(data[p.from-1:p.to], '\n')
		if k < 0 {
			return
		}
		first = p.from + k
	}
	p.start = scanState{pos: first, recordStart: first}
	p.end = scanFrom(data[:p.to], delimiter, p.start, func(r Row) bool {
		if len(p.rows) == aheadRows {
			return false // the state is then the one before r
		}
		p.rows = append(p.rows, r)
		return true
	}, func(_ Row, end int) { p.ends = append(p.ends, end) })
	p.ok = true
}
