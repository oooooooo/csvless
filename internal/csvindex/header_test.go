package csvindex

import "testing"

func TestDetectHeader_TypeMismatchSignalsHeader(t *testing.T) {
	rows := [][]string{
		{"name", "age"},
		{"alice", "30"},
		{"bob", "40"},
		{"carol", "25"},
	}
	if !DetectHeader(rows) {
		t.Error("DetectHeader = false, want true (age column: text header, numeric data)")
	}
}

func TestDetectHeader_KeywordSignalsHeaderEvenWithoutTypeMismatch(t *testing.T) {
	// Every column is text in both the header and the data, so the type
	// mismatch signal never fires — only the keyword match ("id") should
	// carry this to a header verdict, since it alone (+30) isn't enough
	// on its own to cross the 50 threshold... unless paired with length
	// divergence, which this case also has (short header, long values).
	rows := [][]string{
		{"id", "note"},
		{"a1", "a very long descriptive note about this particular row"},
		{"a2", "another quite long descriptive note about this row too"},
	}
	if !DetectHeader(rows) {
		t.Error("DetectHeader = false, want true (keyword + length divergence)")
	}
}

func TestDetectHeader_RealDataAllTheWayDownIsNotAHeader(t *testing.T) {
	// Mirrors the real KEN_ALL.CSV shape this was built for: row 0 is a
	// postal-code data row like every row below it, no column is
	// text-in-header/numeric-in-data, no header keyword appears, and field
	// lengths don't diverge because every row has the same structure.
	rows := [][]string{
		{"01101", "0600000", "ﾎｯｶｲﾄﾞｳ", "北海道", "0"},
		{"01101", "0640941", "ﾎｯｶｲﾄﾞｳ", "北海道", "0"},
		{"01101", "0600041", "ﾎｯｶｲﾄﾞｳ", "北海道", "1"},
		{"01101", "0600042", "ﾎｯｶｲﾄﾞｳ", "北海道", "1"},
	}
	if DetectHeader(rows) {
		t.Error("DetectHeader = true, want false: every row has the same shape, none of it a header")
	}
}

func TestDetectHeader_PureNumericFirstRowIsNeverAHeader(t *testing.T) {
	rows := [][]string{
		{"142", "583", "910"},
		{"1", "2", "3"},
		{"4", "5", "6"},
	}
	if DetectHeader(rows) {
		t.Error("DetectHeader = true, want false: a header made only of numbers is implausible")
	}
}

func TestDetectHeader_EmptyFirstRowIsNeverAHeader(t *testing.T) {
	rows := [][]string{
		{"", "", ""},
		{"1", "2", "3"},
		{"4", "5", "6"},
	}
	if DetectHeader(rows) {
		t.Error("DetectHeader = true, want false: a blank row can't be naming columns")
	}
}

func TestDetectHeader_SingleRowFileIsNotAHeader(t *testing.T) {
	if DetectHeader([][]string{{"a", "b", "c"}}) {
		t.Error("DetectHeader = true, want false: nothing to compare row 0 against")
	}
}

func TestDetectHeader_NoRowsIsNotAHeader(t *testing.T) {
	if DetectHeader(nil) {
		t.Error("DetectHeader(nil) = true, want false")
	}
}

func TestDetectHeader_RaggedSampleRowsDontPanic(t *testing.T) {
	rows := [][]string{
		{"name", "age", "city"},
		{"alice"},
		{"bob", "40"},
		{"carol", "25", "nyc"},
	}
	// Just must not panic; the type-mismatch column check skips sample
	// rows too short to have that column.
	_ = DetectHeader(rows)
}

// TestDetectHeader_EmptyCellsAreNoValue covers empty cells (or cells of
// only spaces) in a column of numbers: they say nothing about the column's
// type, so the 3/4 of numbers a text first row is compared against is
// 3/4 of the cells that have a value.
func TestDetectHeader_EmptyCellsAreNoValue(t *testing.T) {
	col := func(first string, values ...string) [][]string {
		rows := [][]string{{first}}
		for _, v := range values {
			rows = append(rows, []string{v})
		}
		return rows
	}
	cases := []struct {
		name string
		rows [][]string
		want bool
	}{
		{"one number, one empty", col("label", "", "2"), true},
		{"empty cells are most of the column", col("label", "", "", "", "", "1", "2"), true},
		{"spaces only", col("label", "   ", "2", "3"), true},
		{"exactly 3/4 of the values are numbers", col("label", "", "", "1", "2", "3", "x"), true},
		{"under 3/4 of the values are numbers", col("label", "", "", "1", "2", "x"), false},
		// No value at all: no type signal. The first row is longer than
		// the empty ones (+20), not enough for a header.
		{"every cell empty", col("label", "", ""), false},
		{"two columns", [][]string{{"a", "b"}, {"1", "x"}, {"", "y"}, {"2", "z"}}, true},
		// A row too short for the column says nothing about it either.
		{"a ragged row", [][]string{{"a", "b"}, {"x", "1"}, {"y"}, {"z", ""}, {"w", "2"}}, true},
		// The empty top-left cell of a pivot table is a header's.
		{"empty first cell of a pivot table", [][]string{{"", "Q1", "Q2"}, {"101", "low", "high"}, {"", "high", "low"}, {"102", "mid", "mid"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectHeader(tc.rows); got != tc.want {
				t.Errorf("DetectHeader(%q) = %v, want %v", tc.rows, got, tc.want)
			}
		})
	}
}
