package tui

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/edits"
)

// TestFindMatch_IsTheNextCell compares findMatch with looking at every cell
// in turn, from many cells, both ways, with edits, a filter and a sort.
func TestFindMatch_IsTheNextCell(t *testing.T) {
	const rows, cols = 3000, 3
	rnd := rand.New(rand.NewPCG(1, 2))
	cells := make([][]string, rows)
	var csv strings.Builder
	for r := range cells {
		cells[r] = make([]string, cols)
		for c := range cells[r] {
			cells[r][c] = "x"
			if rnd.IntN(4000) == 0 {
				cells[r][c] = "Needle"
			}
		}
		csv.WriteString(strings.Join(cells[r], ",") + "\n")
	}
	m := newTestModelNoHeader(t, csv.String())
	waitIndexed(t, m)
	edited := edits.New()
	for range 40 {
		r, c, v := rnd.IntN(rows), rnd.IntN(cols), "x"
		if rnd.IntN(10) == 0 {
			v = "Needle"
		}
		edited.Set(r, c, v)
		cells[r][c] = v
	}
	var some []uint32
	for r := range rows {
		if r%3 != 0 {
			some = append(some, uint32(r))
		}
	}
	shuffled := func(n int) []uint32 {
		p := make([]uint32, n)
		for i, v := range rnd.Perm(n) {
			p[i] = uint32(v)
		}
		return p
	}
	for name, order := range map[string]rowOrder{
		"file order": {},
		"filtered":   {filter: some},
		"sorted":     {sort: shuffled(rows)},
		"both":       {filter: some, sort: shuffled(len(some))},
		"one row":    {filter: some[:1]},
	} {
		n := order.len(rows)
		for _, query := range []string{"Needle", "N[e]+dle", "(?i)needle", "absent"} {
			re, plain := regexp.MustCompile(query), isPlainLiteral(query)
			for range 40 {
				fromRow, fromCol, forward := rnd.IntN(n), rnd.IntN(cols), rnd.IntN(2) == 0
				dir := 1
				if !forward {
					dir = -1
				}
				want := "-1 -1 false"
				for i, at := 1, fromRow*cols+fromCol; i <= n*cols; i++ {
					cell := wrapIndex(at+i*dir, n*cols)
					row, col := cell/cols, cell%cols
					if re.MatchString(cells[order.at(row)][col]) {
						wrapped := forward && cell <= at || !forward && cell >= at
						want = fmt.Sprint(row, col, wrapped)
						break
					}
				}
				row, col, wrapped := findMatch(nil, m.file, edited, n, order, 0, re, query, plain, forward, fromRow, fromCol)
				if got := fmt.Sprint(row, col, wrapped); got != want {
					t.Errorf("%s, %s from %d:%d forward %v: %s, want %s", name, query, fromRow, fromCol, forward, got, want)
				}
			}
		}
	}
}
