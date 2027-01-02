// Package sortview computes a display-order permutation over CSV data rows
// without ever touching the rows themselves — sorting is "which order to
// look at row indices in," not a rearrangement of the underlying data. This
// keeps sorting cheap: only a []uint32 the size of the row count is built or
// discarded, never a copy of the actual (possibly huge) cell content.
package sortview

import (
	"cmp"
	"encoding/binary"
	"math"
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/oooooooo/csvless/internal/parallel"
)

// Order is the direction (or absence) of a sort.
type Order int

const (
	None Order = iota
	Asc
	Desc
)

// numericSampleSize caps how many sample values LooksNumeric inspects
// before deciding, so column-type detection stays O(1) regardless of how
// many rows a file has.
const numericSampleSize = 100

// RowCost is what Compute allocates per row, in bytes: an entry and a place
// in the order.
const RowCost = 12 + 4

// Compute returns a permutation of [0,n): order[i] is the original row
// index to display at position i. keys[j] is row j's value in the column
// being sorted on. If dir is None, it returns the identity permutation
// (the file's original order). Ties keep their original relative order
// (stable), so sorting the same column twice in the same direction is a
// no-op and toggling directions doesn't scramble equal rows.
//
// stopped is asked from several goroutines. Once it reports true, the
// order is of no use and comes soon: with every two rows equal, little of
// the sort is left.
func Compute(n int, keys []string, dir Order, numeric bool, stopped func() bool) []uint32 {
	order := make([]uint32, n)
	if dir == None {
		for i := range order {
			order[i] = uint32(i)
		}
		return order
	}

	keyOf, partial := numberKey, func(key uint64) bool { return key == noNumber || inexact(key) }
	if !numeric {
		keyOf, partial = textKeys(keys[:n], stopped)
	}
	entries := make([]entry, n)
	parallel.Chunks(n, func(start, end int) {
		for i := start; i < end; i++ {
			var key uint64
			if !stopped() {
				key = keyOf(keys[i])
			}
			entries[i] = entry{uint32(key >> 32), uint32(key), uint32(i)}
		}
	})

	less, more := -1, 1
	if dir == Desc {
		less, more = more, less
	}
	compare := func(a, b entry) int {
		if stopped() {
			return 0
		}
		if x, y := a.key(), b.key(); x < y {
			return less
		} else if x > y {
			return more
		}
		if partial(a.key()) {
			c := 0
			if numeric && inexact(a.key()) {
				c = exactly(keys[a.row], keys[b.row])
			} else {
				c = strings.Compare(keys[a.row], keys[b.row])
			}
			if c < 0 {
				return less
			} else if c > 0 {
				return more
			}
		}
		return cmp.Compare(a.row, b.row)
	}
	if !inOrder(entries, compare) {
		sortEntries(entries, stopped, compare)
	}
	parallel.Chunks(n, func(start, end int) {
		for i := start; i < end; i++ {
			order[i] = entries[i].row
		}
	})
	return order
}

// entry is a row with the key it is sorted by, which tells most rows apart
// without a look at their cells elsewhere in memory. Arrow and DuckDB sort
// text the same way. The key is in halves to fit in 12 bytes.
type entry struct{ high, low, row uint32 }

func (e entry) key() uint64 { return uint64(e.high)<<32 | uint64(e.low) }

// textKeys returns what makes the key of a cell of keys: 7 bytes of it,
// past those that all cells but the empty ones start with, such as
// "https://", and one that tells how many there are, or that there are
// more. Keys are in the order of the cells. Two cells with the same key are
// the same, unless partial says the key holds only a part of them.
func textKeys(keys []string, stopped func() bool) (keyOf func(string) uint64, partial func(uint64) bool) {
	common := commonPrefix(keys, stopped)
	return func(s string) uint64 {
		if s == "" {
			return 0
		}
		s = s[common:]
		var b [8]byte
		copy(b[:7], s)
		b[7] = byte(1 + min(len(s), 8))
		return binary.BigEndian.Uint64(b[:])
	}, func(key uint64) bool { return key&0xff == 1+8 }
}

// commonPrefix is how many bytes all keys but the empty ones start with
// alike, or 0 once stopped.
func commonPrefix(keys []string, stopped func() bool) int {
	i := slices.IndexFunc(keys, func(s string) bool { return s != "" })
	if i < 0 {
		return 0
	}
	first := keys[i]
	return slices.Min(parallel.Map(len(keys), func(start, end int) int {
		length := len(first)
		for _, s := range keys[start:end] {
			if stopped() {
				return 0
			}
			if s == "" || strings.HasPrefix(s, first[:length]) {
				continue
			}
			length = min(length, len(s))
			for i := range length {
				if s[i] != first[i] {
					length = i
					break
				}
			}
			if length == 0 {
				break
			}
		}
		return length
	}))
}

// noNumber is the key of a cell that is no number, after those of all
// numbers. nanKey is the one of a NaN, which is neither less nor more than
// any number, and put after them.
const (
	noNumber = math.MaxUint64
	nanKey   = noNumber - 1
)

// numberKey is the key of a cell in a column of numbers: keys are in the
// order of the numbers.
func numberKey(s string) uint64 {
	v, err := strconv.ParseFloat(normalizeNumeric(s), 64)
	switch {
	case err != nil:
		return noNumber
	case v != v:
		return nanKey
	case v == 0:
		v = 0 // -0 is no less than 0
	}
	// The bits of a float, but for the sign, are in the order of its size.
	bits := math.Float64bits(v)
	if v < 0 {
		return ^bits
	}
	return bits | 1<<63
}

// inexact reports whether key is of a number so large that other whole
// numbers have the same float: from 2^53 on, as IDs of 17 digits are.
func inexact(key uint64) bool {
	const large = 0x4340000000000000 // the bits of 2^53
	if key&(1<<63) == 0 {
		key = ^key
	}
	key &^= 1 << 63
	return key >= large && key < 0x7ff0000000000000 // infinite
}

// exactly compares two numbers with the same float by all their digits.
func exactly(a, b string) int {
	if a == b {
		return 0
	}
	x, ok := new(big.Rat).SetString(normalizeNumeric(a))
	y, yes := new(big.Rat).SetString(normalizeNumeric(b))
	if !ok || !yes {
		return 0
	}
	return x.Cmp(y)
}

// CompareNumbers compares two texts that are numbers, as Compute does.
func CompareNumbers(a, b string) int {
	x, y := numberKey(a), numberKey(b)
	if x == y && inexact(x) {
		return exactly(a, b)
	}
	return cmp.Compare(x, y)
}

// inOrder reports whether entries are sorted already, as in a column with
// one value or a file sorted by it. In others it looks at a few of them.
func inOrder(entries []entry, compare func(a, b entry) int) bool {
	var not atomic.Bool
	parallel.Chunks(len(entries), func(start, end int) {
		for i := max(start, 1); i < end && !not.Load(); i++ {
			if compare(entries[i-1], entries[i]) > 0 {
				not.Store(true)
			}
		}
	})
	return !not.Load()
}

// sortedAlone is how many entries one goroutine sorts by itself.
const sortedAlone = 1 << 15

// sortEntries sorts entries by compare, which finds no two of them equal, on
// as many CPUs as parallel.Workers says. It is a quicksort that hands half
// of what is left to another goroutine while there is a CPU for one, as the
// unstable parallel sort of Rust's rayon is, which qsv and Polars use. It
// needs no memory for a copy of the entries, as a merge sort would.
func sortEntries(entries []entry, stopped func() bool, compare func(a, b entry) int) {
	free := make(chan struct{}, max(parallel.Workers(len(entries))-1, 0))
	var wg sync.WaitGroup
	var sort func(part []entry, splits int)
	sort = func(part []entry, splits int) {
		for ; len(part) > sortedAlone && splits > 0 && !stopped(); splits-- {
			at := split(part, compare)
			ahead, rest := part[:at], splits-1
			part = part[at:]
			select {
			case free <- struct{}{}:
				wg.Go(func() {
					sort(ahead, rest)
					<-free
				})
			default:
				sort(ahead, rest)
			}
		}
		if !stopped() {
			slices.SortFunc(part, compare)
		}
	}
	// Far more splits than halving takes: should they turn out lopsided
	// all the same, slices.SortFunc, which can't be led astray, does the
	// rest.
	sort(entries, 4*bits.Len(uint(len(entries))))
	wg.Wait()
}

// split reorders part so that no entry from at on is before one ahead of
// at. Neither side is empty.
func split(part []entry, compare func(a, b entry) int) (at int) {
	var sample [65]entry
	for i := range sample {
		sample[i] = part[i*(len(part)-1)/(len(sample)-1)]
	}
	slices.SortFunc(sample[:], compare)
	pivot := sample[len(sample)/2]
	i, j := 0, len(part)-1
	for {
		for compare(part[i], pivot) < 0 {
			i++
		}
		for compare(part[j], pivot) > 0 {
			j--
		}
		if i >= j {
			return max(i, 1)
		}
		part[i], part[j] = part[j], part[i]
		i++
		j--
	}
}

// normalizeNumeric strips two real-world formatting quirks
// strconv.ParseFloat itself rejects outright rather than ignoring:
// surrounding whitespace (a fixed-width padded field, e.g.
// testdata/KEN_ALL.CSV's old 5-digit postal code column stores "060" as
// `"060  "`) and thousands-separator commas (e.g. "1,000", the common
// spreadsheet/accounting export format for a quoted CSV field — see
// sum-comma.csv, and internal/tui's computeSum/matchFilterOperator, which
// hit the identical issue). Stripping commas unconditionally rather than
// validating thousands-grouping is deliberate: a field containing a
// literal comma had to be quoted in the source CSV to begin with, so by
// the time one reaches here it's already either a grouped number or
// non-numeric text that fails to parse regardless.
func normalizeNumeric(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), ",", "")
}

// LooksNumeric reports whether sample looks like a numeric column: every
// non-empty value in it parses as a float, and at least one value does
// (an all-blank sample tells us nothing, so it's not considered numeric).
// Each value is normalized before both the blank check and the parse —
// see normalizeNumeric's doc for why.
func LooksNumeric(sample []string) bool {
	seen := 0
	for _, s := range sample {
		s = normalizeNumeric(s)
		if s == "" {
			continue
		}
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return false
		}
		seen++
		if seen >= numericSampleSize {
			break
		}
	}
	return seen > 0
}
