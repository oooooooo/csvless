package csvindex

import (
	"strings"
	"sync"
	"testing"
)

// TestRowLock_KeepsReadersAndWritersApart: whether split or not, and as it
// is split, a writer has the lock alone, and a reader of any row sees what
// was written before. The race detector finds a write that isn't guarded.
func TestRowLock_KeepsReadersAndWritersApart(t *testing.T) {
	for range 20 {
		var l rowLock
		var a, b int // always the same, but for a writer
		var wg sync.WaitGroup
		for r := range 8 {
			wg.Go(func() {
				for i := range 2000 {
					mu := l.row((r*2000 + i) * rowsPerLock)
					mu.RLock()
					if a != b {
						t.Errorf("a reader met a writer: %d, %d", a, b)
					}
					mu.RUnlock()
				}
			})
		}
		for w := range 2 {
			wg.Go(func() {
				for i := range 200 {
					l.Lock()
					a++
					b++
					if w == 0 && i == 100 {
						l.Split(rowLocks * rowsPerLock)
					}
					l.Unlock()
				}
			})
		}
		wg.Wait()
		if a != 400 || b != 400 {
			t.Fatalf("%d, %d writes, want 400", a, b)
		}
	}
}

// TestRowLock_SplitOnceIndexed: rows far apart have different locks once a
// file is indexed, from Open as from OpenGrowing. One too small for a scan
// to gain by it keeps the one, and takes no memory for others.
func TestRowLock_SplitOnceIndexed(t *testing.T) {
	const enough = rowLocks * rowsPerLock
	for n, want := range map[int]int{0: 1, 1: 1, enough - 1: 1, enough: rowLocks} {
		path := writeTemp(t, strings.Repeat("a\n", n))
		ended := make(chan struct{})
		close(ended)
		for name, open := range map[string]func() (*File, error){
			"Open":        func() (*File, error) { return Open(path, Options{}) },
			"OpenGrowing": func() (*File, error) { return OpenGrowing(path, ended, Options{}) },
		} {
			f, err := open()
			if err != nil {
				t.Fatal(err)
			}
			waitIndexed(t, f)
			locks := map[*sync.RWMutex]bool{}
			for i := range 100 * rowLocks {
				locks[f.mu.row(i*rowsPerLock)] = true
			}
			if len(locks) != want {
				t.Errorf("%s: %d rows have %d locks, want %d", name, n, len(locks), want)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
