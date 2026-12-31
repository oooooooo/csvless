package parallel

import (
	"fmt"
	"strings"
	"testing"
)

// TestPanic_ReachesTheCaller: Bubble Tea puts the terminal right after a
// panic only in a goroutine of its own. In another one it killed csvless
// with the screen left as it was.
func TestPanic_ReachesTheCaller(t *testing.T) {
	const n = 100_000
	for name, f := range map[string]func(){
		"Chunks": func() { Chunks(n, func(_, end int) { boom(end == n) }) },
		"Map":    func() { Map(n, func(_, end int) int { boom(end == n); return 0 }) },
		"First": func() {
			First(n, func() bool { return false }, func(i int) (int, bool) { boom(i == n/2); return 0, false })
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := fmt.Sprint(recover()); !strings.Contains(got, "a broken row") || !strings.Contains(got, "parallel.boom") {
					t.Errorf("recovered %q; want the panic and where it was", got)
				}
			}()
			f()
		})
	}
}

func boom(now bool) {
	if now {
		panic("a broken row")
	}
}
