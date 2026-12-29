package csvindex

import (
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
type rowIndex struct {
	blocks [][]Row // each of rowBlockSize, but the last one once trimmed
	n      int
	// ends are the long rows (see Row.long), in order, with the exact end
	// a Row can't hold.
	ends []longEnd
}

// longEnd is where the long row starting at start ends.
type longEnd struct{ start, end int64 }

func (x *rowIndex) add(r Row) {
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

// end is where row i ends.
func (x *rowIndex) end(i int) int64 {
	r := x.at(i)
	if !r.long() {
		return r.Offset() + r.Length()
	}
	return x.ends[sort.Search(len(x.ends), func(j int) bool { return x.ends[j].start >= r.Offset() })].end
}

// trim gives back the room left in the last block, once every row is
// added: a small file or sheet keeps only what its rows take. Copies of x
// are left as they are.
func (x *rowIndex) trim() {
	x.ends = slices.Clone(x.ends)
	if used := x.n % rowBlockSize; used != 0 {
		last := len(x.blocks) - 1
		x.blocks = append(slices.Clone(x.blocks[:last]), slices.Clone(x.blocks[last][:used]))
	}
}

func (x *rowIndex) len() int { return x.n }

// at is row i, which must be in [0, len()).
func (x *rowIndex) at(i int) Row {
	return x.blocks[uint(i)/rowBlockSize][uint(i)%rowBlockSize]
}
