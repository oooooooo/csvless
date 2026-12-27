package xlsxindex

import (
	"cmp"
	"slices"
)

// rangeIndex finds the formulas that read any cell of a range: a binary
// tree over the ranges read, in order, each node holding the smallest
// range around those below it. A formula taken from it is gone, so
// following an edit through formulas that read each other's cells looks at
// each only once, however large the ranges.
type rangeIndex struct {
	ranges  []sheetRange
	readers [][]int32 // of ranges[i], by formula number
	bounds  []sheetRange
}

// newRangeIndex indexes formulas 0 to n-1 by what reads says each reads.
func newRangeIndex(n int, reads func(i int) []sheetRange) *rangeIndex {
	type entry struct {
		r      sheetRange
		reader int32
	}
	var entries []entry
	for i := range n {
		for _, r := range reads(i) {
			entries = append(entries, entry{r, int32(i)})
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.r.sheet, b.r.sheet), cmp.Compare(a.r.r1, b.r.r1), cmp.Compare(a.r.c1, b.r.c1),
			cmp.Compare(a.r.r2, b.r.r2), cmp.Compare(a.r.c2, b.r.c2), cmp.Compare(a.reader, b.reader))
	})
	x := &rangeIndex{}
	for _, e := range entries {
		if n := len(x.ranges); n == 0 || x.ranges[n-1] != e.r {
			x.ranges = append(x.ranges, e.r)
			x.readers = append(x.readers, nil)
		}
		x.readers[len(x.readers)-1] = append(x.readers[len(x.readers)-1], e.reader)
	}
	if len(x.ranges) > 0 {
		x.bounds = make([]sheetRange, 4*len(x.ranges))
		x.build(1, 0, len(x.ranges))
	}
	return x
}

// clone is x as it is now; taking from one leaves the other alone.
func (x *rangeIndex) clone() *rangeIndex {
	return &rangeIndex{x.ranges, x.readers, slices.Clone(x.bounds)}
}

// nothing stands for the bounds of ranges all taken: no range overlaps it.
var nothing = sheetRange{-1, cellRange{1, 1, 0, 0}}

// manySheets is the sheet of bounds around ranges on several.
const manySheets = -2

func (x *rangeIndex) build(node, from, to int) {
	if to-from == 1 {
		x.bounds[node] = x.ranges[from]
		return
	}
	mid := (from + to) / 2
	x.build(2*node, from, mid)
	x.build(2*node+1, mid, to)
	x.bounds[node] = around(x.bounds[2*node], x.bounds[2*node+1])
}

func around(a, b sheetRange) sheetRange {
	if a == nothing {
		return b
	}
	if b == nothing {
		return a
	}
	r := sheetRange{a.sheet, cellRange{min(a.c1, b.c1), min(a.r1, b.r1), max(a.c2, b.c2), max(a.r2, b.r2)}}
	if a.sheet != b.sheet {
		r.sheet = manySheets
	}
	return r
}

// take calls found with every formula that reads a cell of r and has not
// been found through the same range before. One that reads several ranges
// may be found once for each.
func (x *rangeIndex) take(r sheetRange, found func(reader int)) {
	if len(x.ranges) > 0 {
		x.takeFrom(1, 0, len(x.ranges), r, found)
	}
}

func (x *rangeIndex) takeFrom(node, from, to int, r sheetRange, found func(int)) {
	b := x.bounds[node]
	if b.sheet != r.sheet && b.sheet != manySheets || !b.overlaps(r.cellRange) {
		return
	}
	if to-from == 1 {
		x.bounds[node] = nothing
		for _, i := range x.readers[from] {
			found(int(i))
		}
		return
	}
	mid := (from + to) / 2
	x.takeFrom(2*node, from, mid, r, found)
	x.takeFrom(2*node+1, mid, to, r, found)
	x.bounds[node] = around(x.bounds[2*node], x.bounds[2*node+1])
}
