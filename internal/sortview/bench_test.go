package sortview

import (
	"fmt"
	"strconv"
	"testing"
)

// benchKeys builds a deterministic pseudo-random key set. The numeric
// variant mixes plain integers with the two real-world formats
// normalizeNumeric exists for — comma-grouped ("1,234,567") and
// space-padded ("060  ") values — so the benchmark pays the same
// normalization cost real files do (see testdata/KEN_ALL.CSV and
// sum-comma.csv in the package docs).
func benchKeys(n int, numeric bool) []string {
	keys := make([]string, n)
	seed := uint64(1)
	for i := range keys {
		// xorshift64: cheap, deterministic, no math/rand dependency.
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		v := seed % 10_000_000
		if !numeric {
			keys[i] = "name-" + strconv.FormatUint(v, 10)
			continue
		}
		switch i % 3 {
		case 0:
			keys[i] = strconv.FormatUint(v, 10)
		case 1:
			keys[i] = humanize(v)
		default:
			keys[i] = strconv.FormatUint(v, 10) + "  "
		}
	}
	return keys
}

// humanize formats v with thousands-separator commas ("1234567" →
// "1,234,567"), the spreadsheet-export format quoted CSV fields use.
func humanize(v uint64) string {
	s := strconv.FormatUint(v, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func BenchmarkCompute(b *testing.B) {
	for _, numeric := range []bool{false, true} {
		label := "string"
		if numeric {
			label = "numeric"
		}
		for _, n := range []int{10_000, 100_000} {
			keys := benchKeys(n, numeric)
			b.Run(fmt.Sprintf("%s/%d", label, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					Compute(n, keys, Asc, numeric, never)
				}
			})
		}
	}
}
