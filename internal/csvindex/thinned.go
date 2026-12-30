package csvindex

import (
	"errors"
	"sort"
	"sync/atomic"
)

// firstGroupBits makes the groups of an index just thinned 4 rows each.
const firstGroupBits = 2

// markBlockSize is how many marks groupMarks allocates room for at a time:
// 64 KiB of them.
const markBlockSize = 1 << 12

// ErrMoved is a read of a row whose place a thinned index doesn't keep,
// when the rows around it are no longer where they were: another program
// has written over the file. What is there now may be another row, and an
// edit of the one must not go to the other.
var ErrMoved = errors.New("changed by another program since it was opened")

// groupMarks are the marks of a thinned rowIndex, one for each group of
// 1<<bits rows. When there are half as many as the rows kept before, which
// is as much memory, each two become one: there is a most of them, as of
// the line numbers less keeps, and they are as far apart in proportion to
// the file as the positions csvlens keeps.
type groupMarks struct {
	bits   uint8    // 0 until thinned
	blocks [][]mark // of the whole groups, each of markBlockSize
	open   mark     // of the rows after those, if any
	tail   int64    // where the last row ends
}

// mark is where a group of rows starts, and a sum over their places that
// tells whether a scan from there has found the same rows.
type mark struct {
	start int64
	sum   uint64
}

// placeHash is r's part of its group's sum: splitmix64's mixing of it. The
// parts are added up, so the sum of two groups is that of both together.
func placeHash(r Row) uint64 {
	z := uint64(r) + 0x9e3779b97f4a7c15
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

func placesSum(rows []Row) (sum uint64) {
	for _, r := range rows {
		sum += placeHash(r)
	}
	return sum
}

func (x *rowIndex) thinned() bool { return x.marks.bits != 0 }

// addThinned is add for a row past maxRows.
func (x *rowIndex) addThinned(r Row) {
	if !x.thinned() {
		x.thin()
	}
	x.mark(r)
	x.marks.tail = x.end(r)
}

// thin replaces every row's place with marks. Copies of x keep theirs.
func (x *rowIndex) thin() {
	all := *x
	x.blocks, x.n = nil, 0
	x.marks = groupMarks{bits: firstGroupBits}
	for i := range all.n {
		x.mark(all.at(i))
	}
}

// mark adds r to its group.
func (x *rowIndex) mark(r Row) {
	m := &x.marks
	size := 1 << m.bits
	if x.n%size == 0 {
		if marks := x.n >> m.bits; marks == x.maxRows/2 {
			m.halve(marks)
			size *= 2
		}
		m.open = mark{start: r.Offset()}
	}
	m.open.sum += placeHash(r)
	x.n++
	if x.n%size == 0 {
		m.push(x.n>>m.bits-1, m.open)
	}
}

// push keeps k as mark number g, one past the last.
func (m *groupMarks) push(g int, k mark) {
	if g%markBlockSize == 0 {
		m.blocks = append(m.blocks, make([]mark, markBlockSize))
	}
	m.blocks[g/markBlockSize][g%markBlockSize] = k
}

func (m *groupMarks) at(g int) mark { return m.blocks[g/markBlockSize][g%markBlockSize] }

// halve makes one mark of each two of the marks, in new blocks: copies of the index
// read the old ones.
func (m *groupMarks) halve(marks int) {
	half := groupMarks{bits: m.bits + 1}
	for g := range marks / 2 {
		a, b := m.at(2*g), m.at(2*g+1)
		half.push(g, mark{a.start, a.sum + b.sum})
	}
	*m = half
}

// rowGroup is the rows of one group, from row number first. It is not
// changed once it is in a groupCache.
type rowGroup struct {
	first int
	rows  []Row
}

// groupCache keeps the groups read last, as ov keeps the chunks of lines
// it has loaded, so that reading on scans each group once. It has many
// more slots than there are goroutines sweeping a file, each in a group of
// its own, so two seldom take turns in one slot.
type groupCache [1 << 10]atomic.Pointer[rowGroup]

func (c *groupCache) slot(g int) *atomic.Pointer[rowGroup] {
	return &c[uint64(g)*0x9e3779b97f4a7c15>>(64-10)]
}

// thinnedPlace is place for a thinned index.
func (f *File) thinnedPlace(i int) (start, end int64, err error) {
	rows, err := f.group(i >> f.rows.marks.bits)
	if err != nil {
		return 0, 0, err
	}
	r := rows[i&(1<<f.rows.marks.bits-1)]
	return r.Offset(), f.rows.end(r), nil
}

// group is the rows of group g indexed. All of them are refused if the file
// was cut short within the group: those before the cut can't be checked.
func (f *File) group(g int) ([]Row, error) {
	x, m := &f.rows, &f.rows.marks
	first, whole, count := g<<m.bits, x.n>>m.bits, 1<<m.bits
	k, limit := m.open, m.tail
	if g < whole {
		k = m.at(g)
		switch {
		case g+1 < whole:
			limit = m.at(g + 1).start
		case x.n%count != 0:
			limit = m.open.start
		}
	} else {
		count = x.n % count
	}

	slot := f.groups.slot(g)
	// One read while fewer rows were indexed may lack some.
	if c := slot.Load(); c != nil && c.first == first && len(c.rows) >= count {
		return c.rows, nil
	}
	if f.readable(limit) {
		rows, last, ok := f.scanGroup(k.start, limit, count)
		if ok && len(rows) < count { // limit is where the last row ends
			rows = append(rows, newRow(last, limit-last))
		}
		if ok && len(rows) == count && placesSum(rows) == k.sum {
			slot.Store(&rowGroup{first, rows})
			return rows, nil
		}
		f.findCutBefore(limit)
	}
	if !f.readable(limit) {
		return nil, ErrCutShort
	}
	f.markMoved()
	return nil, ErrMoved
}

// scanGroup finds up to count rows from start on, each with its line
// ending before limit, and where the row after them starts. It scans as
// the indexer did, but goes over the long rows without reading them. ok is
// false if the file was found cut short.
func (f *File) scanGroup(start, limit int64, count int) (rows []Row, next int64, ok bool) {
	defer endGuard(f, guard(), &ok, false)
	rows = make([]Row, 0, count)
	delimiter := delimiterBytes(f.delimiter)
	long := f.rows.ends[f.rows.longFrom(start):]
	for next = start; len(rows) < count && next < limit; {
		stop := limit
		if len(long) > 0 {
			stop = min(stop, long[0].start)
		}
		st := scanPieces(f.content[:stop], delimiter, scanState{pos: int(next), recordStart: int(next)}, func(r Row) bool {
			rows = append(rows, r)
			return len(rows) < count
		}, nil, func() bool { return len(rows) < count })
		next = int64(st.recordStart)
		if len(rows) == count || next != stop || stop == limit {
			break
		}
		end := long[0].end
		if end >= limit { // the last row
			break
		}
		rows = append(rows, newRow(next, end-next))
		long = long[1:]
		if f.content[end] == '\r' {
			end++
		}
		next = end + 1
	}
	return rows, next, true
}

// findCutBefore marks f cut short if the file no longer reaches limit.
func (f *File) findCutBefore(limit int64) {
	// Shift_JIS is read from its decoding, whose offsets aren't the file's.
	if f.data == nil || f.encoding == EncodingShiftJIS {
		return
	}
	if size, err := f.contentSize(); err == nil && size < limit {
		f.markCut()
	}
}

// markMoved records that rows of f were found moved, and closes CutShort's
// channel.
func (f *File) markMoved() {
	f.moved.Store(true)
	f.closeCut()
}

// LostRows is why rows of f can't be read, once CutShort's channel is
// closed: ErrCutShort or ErrMoved.
func (f *File) LostRows() error {
	if f.cutLimit.Load() == 0 && f.moved.Load() {
		return ErrMoved
	}
	return ErrCutShort
}

// rowHolding is the row the byte at offset is in, or in the line ending of.
// In a group that can't be read it is the group's first row.
func (f *File) rowHolding(offset int64) int {
	x := &f.rows
	if !x.thinned() {
		return max(0, sort.Search(x.n, func(i int) bool { return x.at(i).Offset() > offset })-1)
	}
	m := &x.marks
	g := sort.Search(x.n>>m.bits, func(g int) bool { return m.at(g).start > offset }) - 1
	if x.n&(1<<m.bits-1) != 0 && m.open.start <= offset {
		g = x.n >> m.bits
	}
	g = max(0, g)
	rows, _ := f.group(g)
	return g<<m.bits + max(0, sort.Search(len(rows), func(i int) bool { return rows[i].Offset() > offset })-1)
}
