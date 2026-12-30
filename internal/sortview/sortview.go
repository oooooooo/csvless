// Package sortview computes a display-order permutation over CSV data rows
// without ever touching the rows themselves — sorting is "which order to
// look at row indices in," not a rearrangement of the underlying data. This
// keeps sorting cheap: only a []uint32 the size of the row count is built or
// discarded, never a copy of the actual (possibly huge) cell content.
package sortview

import (
	"slices"
	"strconv"
	"strings"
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

// Compute returns a permutation of [0,n): order[i] is the original row
// index to display at position i. keys[j] is row j's value in the column
// being sorted on. If dir is None, it returns the identity permutation
// (the file's original order). Ties keep their original relative order
// (stable), so sorting the same column twice in the same direction is a
// no-op and toggling directions doesn't scramble equal rows.
//
// Once stopped reports true, the order is of no use and comes soon: with
// every two rows equal, little of the sort is left.
func Compute(n int, keys []string, dir Order, numeric bool, stopped func() bool) []uint32 {
	order := make([]uint32, n)
	for i := range order {
		order[i] = uint32(i)
	}
	if dir == None {
		return order
	}

	cmp := stringCompare(keys)
	if numeric {
		cmp = numericCompare(keys, n, stopped)
	}

	slices.SortStableFunc(order, func(a, b uint32) int {
		if stopped() {
			return 0
		}
		if dir == Asc {
			return cmp(a, b)
		}
		return cmp(b, a)
	})
	return order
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

func stringCompare(keys []string) func(a, b uint32) int {
	return func(a, b uint32) int {
		return strings.Compare(keys[a], keys[b])
	}
}

// numericCompare normalizes and parses every key exactly once, up front,
// rather than inside the comparator. A comparator-side parse runs
// ~2·n·log n times per sort, and normalizeNumeric's ReplaceAll allocates
// on each call — on a 100k-row column that measured ~350ms and 1.4M
// allocations per sort, reduced to one parse per row here. The ordering
// contract is unchanged (pinned by TestCompute_Numeric_MixedParseFailures
// and friends): parsable values sort numerically before unparsable ones,
// and unparsable pairs fall back to comparing the raw strings.
func numericCompare(keys []string, n int, stopped func() bool) func(a, b uint32) int {
	vals := make([]float64, n)
	parsed := make([]bool, n)
	for i := range n {
		if stopped() {
			break
		}
		v, err := strconv.ParseFloat(normalizeNumeric(keys[i]), 64)
		vals[i] = v
		parsed[i] = err == nil
	}
	return func(a, b uint32) int {
		switch {
		case parsed[a] && parsed[b]:
			switch {
			case vals[a] < vals[b]:
				return -1
			case vals[a] > vals[b]:
				return 1
			}
			return 0
		case parsed[a]:
			return -1
		case parsed[b]:
			return 1
		default:
			return strings.Compare(keys[a], keys[b])
		}
	}
}
