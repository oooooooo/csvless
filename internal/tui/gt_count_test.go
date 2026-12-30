package tui

import (
	"slices"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// partlyHidden is a sheetSource with sheets hidden from gt/gT, all loaded
// but the ones named in loading.
type partlyHidden struct {
	files           []*csvindex.File
	hidden, loading map[int]bool
}

func (s partlyHidden) Visible(i int) bool { return !s.hidden[i] }

func (s partlyHidden) Sheet(i int) (*csvindex.File, bool, error) {
	return s.files[i], !s.loading[i], nil
}

// sheetsModel is a model of n sheets, on sheet at.
func sheetsModel(t *testing.T, n, at int, hidden, loading []int) *Model {
	t.Helper()
	m := newTestModel(t, "h\na\nb\nc\n")
	src := partlyHidden{hidden: map[int]bool{}, loading: map[int]bool{}}
	for i := range n {
		file := m.file
		if i != at {
			file = openTestFile(t, "h\na\nb\nc\n")
		}
		src.files = append(src.files, file)
		m.sheetNames = append(m.sheetNames, string(rune('a'+i)))
		src.hidden[i] = slices.Contains(hidden, i)
		src.loading[i] = slices.Contains(loading, i)
	}
	m.sheets, m.sheetIndex = src, at
	return m
}

// pressCounted presses count and then gT, failing the test if that takes
// longer than anyone would wait: a huge count was walked step by step, with
// q unanswered until it was done.
func pressCounted(t *testing.T, m *Model, count string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, k := range count + "gT" {
			m.handleKey(key(string(k)))
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%sgT was still running after 5s", count)
	}
}

func TestSwitchSheet_CountedGTLands(t *testing.T) {
	for _, tc := range []struct {
		name            string
		n, at           int
		hidden, loading []int
		count           string
		want            int
	}{
		{"one back", 4, 3, nil, nil, "1", 2},
		{"around", 4, 1, nil, nil, "3", 2},
		{"all the way around", 4, 1, nil, nil, "4", 1},
		{"twice around and one", 4, 1, nil, nil, "9", 0},
		{"a huge count", 2, 0, nil, nil, "9999999999999", 1},
		{"more than an int holds is no count", 3, 0, nil, nil, "99999999999999999999", 2},
		{"over a hidden sheet", 4, 3, []int{2}, nil, "1", 1},
		{"around over a hidden sheet", 4, 3, []int{2}, nil, "4", 1},
		// The hidden sheet itself isn't one of those counted once left.
		{"from a hidden sheet", 4, 1, []int{1}, nil, "1", 0},
		{"around from a hidden sheet", 4, 1, []int{1}, nil, "3", 2},
		{"a huge count from a hidden sheet", 4, 1, []int{1}, nil, "3000000000001", 0},
		{"every other sheet hidden", 3, 0, []int{1, 2}, nil, "5", 0},
		{"every sheet hidden", 3, 0, []int{0, 1, 2}, nil, "4", 2},
		{"past one still loading", 4, 3, nil, []int{2}, "2", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := sheetsModel(t, tc.n, tc.at, tc.hidden, tc.loading)
			pressCounted(t, m, tc.count)
			if m.sheetIndex != tc.want || m.pendingSheet != -1 {
				t.Errorf("%sgT from sheet %d went to %d (pending %d), want %d", tc.count, tc.at, m.sheetIndex, m.pendingSheet, tc.want)
			}
		})
	}
}

// TestSwitchSheet_CountedGTToALoadingSheet: the sheet it goes to is waited
// for, as an uncounted gT waits.
func TestSwitchSheet_CountedGTToALoadingSheet(t *testing.T) {
	m := sheetsModel(t, 4, 3, nil, []int{1, 2})
	pressCounted(t, m, "2")
	if m.sheetIndex != 3 || m.pendingSheet != 1 {
		t.Errorf("on sheet %d waiting for %d, want 3 waiting for 1", m.sheetIndex, m.pendingSheet)
	}
	// Going right around instead is staying here: nothing is waited for.
	pressCounted(t, m, "4")
	if m.sheetIndex != 3 || m.pendingSheet != -1 {
		t.Errorf("on sheet %d waiting for %d, want 3 waiting for none", m.sheetIndex, m.pendingSheet)
	}
}

// TestSwitchSheet_CountedGTAllTheWayAroundKeepsTheView: back on the sheet
// it started from, nothing has changed.
func TestSwitchSheet_CountedGTAllTheWayAroundKeepsTheView(t *testing.T) {
	m := sheetsModel(t, 2, 0, nil, nil)
	m.handleKey(key("j"))
	pressCounted(t, m, "2")
	if m.sheetIndex != 0 || m.row != 1 {
		t.Errorf("sheet %d row %d, want sheet 0 row 1", m.sheetIndex, m.row)
	}
}

func TestSwitchSheet_HugeCountWithNoOtherSheet(t *testing.T) {
	plain := newTestModel(t, "h\na\n")
	pressCounted(t, plain, "9999999999999")
	if plain.statusMsg != "not a multi-sheet file" {
		t.Errorf("one CSV: statusMsg = %q", plain.statusMsg)
	}
	one := sheetsModel(t, 1, 0, nil, nil)
	pressCounted(t, one, "9999999999999")
	if one.statusMsg != "only one sheet" {
		t.Errorf("one sheet: statusMsg = %q", one.statusMsg)
	}
}
