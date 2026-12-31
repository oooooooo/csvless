package parallel

import (
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// TestFirst_IsTheLowest: whichever goroutine finds one first, First gives
// the lowest.
func TestFirst_IsTheLowest(t *testing.T) {
	for _, n := range []int{0, 1, alone, alone + 1, alone + firstBlock, 10_000} {
		for _, hits := range [][]int{{}, {0}, {alone - 1}, {alone}, {alone + firstBlock}, {9_999}, {300, 301, 9_000}, {5_000, 9_999}} {
			hits = slices.DeleteFunc(slices.Clone(hits), func(h int) bool { return h >= n })
			i, v, ok := First(n, func() bool { return false }, func(i int) (int, bool) {
				if len(hits) > 0 && i == hits[0] {
					time.Sleep(time.Millisecond) // the later ones are found before it
				}
				return i * 10, slices.Contains(hits, i)
			})
			if len(hits) == 0 {
				if ok {
					t.Errorf("n %d, no hits: found %d", n, i)
				}
			} else if !ok || i != hits[0] || v != i*10 {
				t.Errorf("n %d, hits %v: First = %d, %d, %v", n, hits, i, v, ok)
			}
		}
	}
}

// TestFirst_LooksNoFurther: past a match, only what was begun is looked at.
func TestFirst_LooksNoFurther(t *testing.T) {
	const n = 10_000_000
	var calls atomic.Int64
	First(n, func() bool { return false }, func(i int) (struct{}, bool) {
		calls.Add(1)
		return struct{}{}, i == 1000
	})
	if got := calls.Load(); got > n/10 {
		t.Errorf("looked at %d of %d after a match at 1000", got, n)
	}
}

// TestFirst_NearbyMatchIsFoundAlone: a match close by costs what it did
// with one goroutine.
func TestFirst_NearbyMatchIsFoundAlone(t *testing.T) {
	calls := 0 // the race detector tells if other goroutines run
	First(1_000_000, func() bool { return false }, func(i int) (struct{}, bool) {
		calls++
		return struct{}{}, i == alone-1
	})
	if calls != alone {
		t.Errorf("looked at %d; want %d", calls, alone)
	}
}

func TestFirst_Stops(t *testing.T) {
	var calls atomic.Int64
	if _, _, ok := First(1_000_000, func() bool { return calls.Load() >= 1000 }, func(int) (struct{}, bool) {
		calls.Add(1)
		return struct{}{}, false
	}); ok {
		t.Error("found one")
	}
	if got, most := calls.Load(), int64(1000+runtime.GOMAXPROCS(0)); got > most {
		t.Errorf("looked at %d after it was stopped at 1000; want %d at most", got, most)
	}
}
