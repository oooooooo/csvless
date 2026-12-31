// Package parallel spreads work over the rows of a file on the CPUs.
package parallel

import (
	"runtime"
	"sync"
)

// Chunks splits [0,n) into contiguous ranges, one per worker, and runs
// fn(start, end) for each on its own goroutine, returning once all have
// finished. The ranges are disjoint, so each worker can own elements of a
// slice without any synchronization.
//
// One logical CPU is deliberately left idle rather than claiming all of
// GOMAXPROCS: these scans run as bubbletea Cmds, and bubbletea flushes the
// "sorting..."/"filtering..." footer (and every frame after it) from its
// own goroutine — if tight CPU-bound workers occupy every P, that
// goroutine can't get scheduled promptly and the UI appears to freeze
// instead of immediately showing that work is in progress.
//
// Safe against the file's background indexing goroutine by construction
// rather than by locking: the scans are gated behind
// File.Indexed() (see toggleSort/toggleSum/handleFilterKey), so by the
// time a scan can start there is no concurrent writer left — just
// concurrent readers, which File.mu.RLock already allows any number of.
func Chunks(n int, fn func(start, end int)) {
	Map(n, func(start, end int) struct{} {
		fn(start, end)
		return struct{}{}
	})
}

// Map is Chunks for an fn with a result: it returns them in the order of
// the ranges, so that putting them one after the other keeps the order of
// the file. The workers are counted once: Go changes GOMAXPROCS while the
// program runs when it is given more CPUs or fewer.
func Map[T any](n int, fn func(start, end int) T) []T {
	if n <= 0 {
		return nil
	}
	workers := Workers(n)
	chunk := (n + workers - 1) / workers
	results := make([]T, (n+chunk-1)/chunk)

	var wg sync.WaitGroup
	for w := range results {
		start := w * chunk
		wg.Go(func() { results[w] = fn(start, min(start+chunk, n)) })
	}
	wg.Wait()
	return results
}

// Workers is how many goroutines work on n rows at once.
func Workers(n int) int {
	return min(max(runtime.GOMAXPROCS(0)-1, 1), n)
}
