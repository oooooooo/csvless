package tui

import (
	"runtime"
	"sync"
)

// parallelChunks splits [0,n) into contiguous per-worker ranges and runs
// fn(w, start, end) for each on its own goroutine, returning once all have
// finished. It exists because the three whole-file scans (sort-key
// extraction, row filtering, column profiling) all need the identical
// fan-out: disjoint contiguous ranges so each worker can own slice
// elements or a per-worker result slot (indexed by w) without any
// synchronization, and ranges assigned in ascending order so
// concatenating per-worker results in w order preserves file order.
//
// One logical CPU is deliberately left idle rather than claiming all of
// GOMAXPROCS: these scans run as bubbletea Cmds, and bubbletea flushes the
// "sorting..."/"filtering..." footer (and every frame after it) from its
// own goroutine — if tight CPU-bound workers occupy every P, that
// goroutine can't get scheduled promptly and the UI appears to freeze
// instead of immediately showing that work is in progress.
//
// Safe against the file's background indexing goroutine by construction
// rather than by locking: all three callers are gated behind
// File.Indexed() (see toggleSort/toggleSum/handleFilterKey), so by the
// time a scan can start there is no concurrent writer left — just
// concurrent readers, which File.mu.RLock already allows any number of.
func parallelChunks(n int, fn func(w, start, end int)) {
	if n <= 0 {
		return
	}
	workers := parallelWorkers(n)
	chunk := (n + workers - 1) / workers

	var wg sync.WaitGroup
	for w := range workers {
		start := w * chunk
		end := min(start+chunk, n)
		if start >= end {
			continue
		}
		wg.Go(func() { fn(w, start, end) })
	}
	wg.Wait()
}

// parallelWorkers is the worker count parallelChunks(n, …) will actually
// use. Callers that pre-size per-worker result slots (indexed by fn's w)
// use it so the slot count and the fan-out can't drift apart.
func parallelWorkers(n int) int {
	return min(max(runtime.GOMAXPROCS(0)-1, 1), n)
}

// universeRow maps a position within the current filter universe to its
// data-row index: identity when no filter is active (universe == nil),
// the filter's indirection otherwise. Shared by the parallelChunks
// callers that read rows by position.
func universeRow(universe []uint32, i int) int {
	if universe != nil {
		return int(universe[i])
	}
	return i
}
