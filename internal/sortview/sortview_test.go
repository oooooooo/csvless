package sortview

import (
	"slices"
	"strconv"
	"testing"
)

func TestCompute_None_IsIdentity(t *testing.T) {
	got := Compute(4, []string{"d", "b", "a", "c"}, None, false, never)
	want := []uint32{0, 1, 2, 3}
	assertOrder(t, got, want)
}

func TestCompute_Ascending_String(t *testing.T) {
	got := Compute(4, []string{"d", "b", "a", "c"}, Asc, false, never)
	want := []uint32{2, 1, 3, 0} // a,b,c,d -> original indices 2,1,3,0
	assertOrder(t, got, want)
}

func TestCompute_Descending_String(t *testing.T) {
	got := Compute(4, []string{"d", "b", "a", "c"}, Desc, false, never)
	want := []uint32{0, 3, 1, 2} // d,c,b,a
	assertOrder(t, got, want)
}

func TestCompute_Ascending_Numeric(t *testing.T) {
	// Lexicographically "10" < "2", but numerically 2 < 10.
	got := Compute(3, []string{"10", "2", "1"}, Asc, true, never)
	want := []uint32{2, 1, 0} // 1, 2, 10
	assertOrder(t, got, want)
}

func TestCompute_Descending_Numeric(t *testing.T) {
	got := Compute(3, []string{"10", "2", "1"}, Desc, true, never)
	want := []uint32{0, 1, 2} // 10, 2, 1
	assertOrder(t, got, want)
}

func TestCompute_StableOnTies(t *testing.T) {
	// Two rows share key "a"; their relative order (0 before 2) must be
	// preserved so repeated sorting doesn't shuffle equal rows around.
	got := Compute(3, []string{"a", "b", "a"}, Asc, false, never)
	want := []uint32{0, 2, 1}
	assertOrder(t, got, want)
}

func TestCompute_ZeroRows(t *testing.T) {
	got := Compute(0, nil, Asc, false, never)
	if len(got) != 0 {
		t.Errorf("got %+v, want empty", got)
	}
}

func TestLooksNumeric_AllNumeric(t *testing.T) {
	if !LooksNumeric([]string{"1", "2.5", "-3", "1e10"}) {
		t.Error("want numeric")
	}
}

func TestLooksNumeric_MixedIsNotNumeric(t *testing.T) {
	if LooksNumeric([]string{"1", "abc", "3"}) {
		t.Error("want not numeric (contains a non-numeric value)")
	}
}

func TestLooksNumeric_EmptyValuesIgnored(t *testing.T) {
	// Blank cells shouldn't disqualify an otherwise-numeric column.
	if !LooksNumeric([]string{"1", "", "3"}) {
		t.Error("want numeric (blanks ignored)")
	}
}

func TestLooksNumeric_AllEmptyIsNotNumeric(t *testing.T) {
	if LooksNumeric([]string{"", "", ""}) {
		t.Error("want not numeric when there's nothing to judge by")
	}
}

// TestLooksNumeric_TrailingSpacePadding pins a real bug: a fixed-width
// source (e.g. testdata/KEN_ALL.CSV's old postal code column) pads a field
// with trailing spaces, and strconv.ParseFloat rejects any whitespace
// rather than ignoring it, so an untrimmed sample misclassified this kind
// of column as non-numeric entirely.
func TestLooksNumeric_TrailingSpacePadding(t *testing.T) {
	if !LooksNumeric([]string{"060  ", "064  "}) {
		t.Error("want numeric (trailing padding should be ignored)")
	}
}

func TestCompute_Numeric_TrailingSpacePadding(t *testing.T) {
	got := Compute(3, []string{"060  ", "002  ", "100  "}, Asc, true, never)
	want := []uint32{1, 0, 2} // 2, 60, 100
	assertOrder(t, got, want)
}

// TestLooksNumeric_ThousandsSeparatorComma mirrors the trailing-space
// padding case for the other real-world formatting quirk
// strconv.ParseFloat rejects outright: a thousands-grouped number like
// "1,000" (see internal/tui's sum-comma.csv bug report and
// parseNumericField's doc).
func TestLooksNumeric_ThousandsSeparatorComma(t *testing.T) {
	if !LooksNumeric([]string{"1,000", "666"}) {
		t.Error("want numeric (thousands-separator commas should be ignored)")
	}
}

func TestCompute_Numeric_ThousandsSeparatorComma(t *testing.T) {
	got := Compute(3, []string{"1,000", "50", "666"}, Asc, true, never)
	want := []uint32{1, 2, 0} // 50, 666, 1000
	assertOrder(t, got, want)
}

func assertOrder(t *testing.T, got, want []uint32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

func TestCompute_Numeric_MixedParseFailures(t *testing.T) {
	// A "numeric" column can still contain unparsable strays (LooksNumeric
	// only samples). The ordering contract: parsable values sort
	// numerically and come before unparsable ones; unparsable pairs fall
	// back to plain string comparison. Pinned here so the pre-parsed-keys
	// optimization can't silently change it.
	keys := []string{"banana", "10", "2", "apple", "2"}
	got := Compute(5, keys, Asc, true, never)
	want := []uint32{2, 4, 1, 3, 0} // 2, 2, 10, apple, banana
	assertOrder(t, got, want)
}

func TestCompute_Numeric_MixedParseFailures_Descending(t *testing.T) {
	// Desc flips the comparator's operands, which lands unparsable strings
	// *before* the numbers (the exact mirror of Asc). Ties among equal
	// numbers stay in original order either way (stability is direction-
	// independent).
	keys := []string{"banana", "10", "2", "apple", "2"}
	got := Compute(5, keys, Desc, true, never)
	want := []uint32{0, 3, 1, 2, 4} // banana, apple, 10, 2, 2
	assertOrder(t, got, want)
}

func TestCompute_Numeric_StableOnEqualValues(t *testing.T) {
	// "1,000" and "1000" normalize to the same number; stability must keep
	// their original relative order, same as the string-key tie test.
	keys := []string{"1000", "5", "1,000"}
	got := Compute(3, keys, Asc, true, never)
	want := []uint32{1, 0, 2} // 5, then the two equal 1000s in file order
	assertOrder(t, got, want)
}

// never is a sort nobody stops.
func never() bool { return false }

// TestCompute_Stopped: told to stop at any point, it ends without the
// comparisons left, and its result is still n rows.
func TestCompute_Stopped(t *testing.T) {
	const n = 100_000
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i * 7919 % n)
	}
	for _, numeric := range []bool{false, true} {
		for _, at := range []int{0, n / 2, n + 1, 3 * n} {
			asked := 0
			order := Compute(n, keys, Asc, numeric, func() bool { asked++; return asked > at })
			if asked <= at {
				t.Errorf("numeric %v: never told to stop at %d, asked %d times", numeric, at, asked)
			}
			if limit := at + 5*n; asked > limit {
				t.Errorf("numeric %v, stopped at %d: asked %d times, want at most %d", numeric, at, asked, limit)
			}
			seen := make([]bool, n)
			for _, i := range order {
				seen[i] = true
			}
			if len(order) != n || slices.Contains(seen, false) {
				t.Errorf("numeric %v, stopped at %d: not every row is in the order", numeric, at)
			}
		}
	}
}
