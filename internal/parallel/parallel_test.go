package parallel

import (
	"runtime"
	"sync"
	"testing"
)

// TestMap_CPUsAdded: every part is there once and in order, also when
// GOMAXPROCS changes at any moment, as Go does when the program is given
// more CPUs or fewer. A scan with a slot for each worker, counted before
// they were started, crashed then.
func TestMap_CPUsAdded(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for n := 0; ; n++ {
			select {
			case <-done:
				return
			default:
				runtime.GOMAXPROCS(2 + n%2*6)
			}
		}
	})
	defer wg.Wait()
	defer close(done)
	for range 3000 {
		for _, n := range []int{0, 1, 5, 100} {
			next := 0
			for _, part := range Map(n, func(start, end int) [2]int { return [2]int{start, end} }) {
				if part[0] != next || part[1] <= part[0] {
					t.Fatalf("of %d, the part after %d is %v", n, next, part)
				}
				next = part[1]
			}
			if next != n {
				t.Fatalf("of %d, the parts end at %d", n, next)
			}
		}
	}
}
