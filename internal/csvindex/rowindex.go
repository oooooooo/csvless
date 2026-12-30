package csvindex

import (
	"cmp"
	"slices"
	"sort"
)

// rowBlockSize is how many rows a rowIndex allocates room for at a time:
// 64 KiB of them.
const rowBlockSize = 1 << 13

// rowIndex is a File's rows, in blocks of a fixed size, as the pager ov
// keeps its lines in chunks. It takes the memory the rows found so far
// need, without guessing how many are to come, and adding one never copies
// those before it, as growing a slice does.
//
// A copy of a rowIndex keeps its rows while more are added to the
// original: adding writes only past the rows the copy has. So the indexer
// adds to its own rowIndex without a lock, and publishes a copy under one.
//
// Past maxRows rows it is thinned: it keeps a mark for every few rows
// instead (see groupMarks), and the rows between are found by scanning on
// from one (see File.group), as csvlens, less and ov find theirs.
type rowIndex struct {
	blocks [][]Row // each of rowBlockSize, but the last one once trimmed; nil once thinned
	n      int
	// maxRows is Options.MaxRows, never 0.
	maxRows int
	marks   groupMarks
	// ends are the long rows (see Row.long), in order, with the exact end
	// a Row can't hold.
	ends []longEnd
}

// longEnd is where the long row starting at start ends.
type longEnd struct{ start, end int64 }

// defaultMaxRows is 512 MiB of rows.
const defaultMaxRows = 1 << 26

func newRowIndex(opts Options) rowIndex {
	return rowIndex{maxRows: cmp.Or(opts.MaxRows, defaultMaxRows)}
}

func (x *rowIndex) add(r Row) {
	if x.n >= x.maxRows {
		x.addThinned(r)
		return
	}
	i := x.n % rowBlockSize
	if i == 0 {
		x.blocks = append(x.blocks, make([]Row, rowBlockSize))
	}
	x.blocks[len(x.blocks)-1][i] = r
	x.n++
}

// noteEnd records end as long row r's end. The scan calls it just before
// it gives r to add.
func (x *rowIndex) noteEnd(r Row, end int) {
	x.ends = append(x.ends, longEnd{r.Offset(), int64(end)})
}

// end is where r, a row of x, ends.
func (x *rowIndex) end(r Row) int64 {
	if !r.long() {
		return r.Offset() + r.Length()
	}
	return x.ends[x.longFrom(r.Offset())].end
}

// longFrom is the number in x.ends of the first long row starting at or
// after offset.
func (x *rowIndex) longFrom(offset int64) int {
	return sort.Search(len(x.ends), func(j int) bool { return x.ends[j].start >= offset })
}

// trim gives back the room left in the last block, once every row is
// added: a small file or sheet keeps only what its rows take. Copies of x
// are left as they are.
func (x *rowIndex) trim() {
	x.ends = slices.Clone(x.ends)
	if x.thinned() {
		return
	}
	if used := x.n % rowBlockSize; used != 0 {
		last := len(x.blocks) - 1
		x.blocks = append(slices.Clone(x.blocks[:last]), slices.Clone(x.blocks[last][:used]))
	}
}

func (x *rowIndex) len() int { return x.n }

// at is row i, which must be in [0, len()), of an index not thinned.
func (x *rowIndex) at(i int) Row {
	return x.blocks[uint(i)/rowBlockSize][uint(i)%rowBlockSize]
}
