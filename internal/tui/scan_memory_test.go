package tui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// uniqueRows is a column of n values, each there once.
func uniqueRows(prefix string, n int) string {
	var b strings.Builder
	b.WriteString("h\n")
	for i := range n {
		fmt.Fprintf(&b, "%s%d\n", prefix, i)
	}
	return b.String()
}

// TestSort_WithoutTheMemory: refused before the rows are read where their
// places alone don't fit. The program was killed for it, with the edits
// not saved.
func TestSort_WithoutTheMemory(t *testing.T) {
	m := newTestModel(t, uniqueRows("x", 1000))
	waitIndexed(t, m)
	m.width, m.height = 100, 8
	m.overlay.Set(0, 0, "zz")
	m.freeMemory = func() (uint64, bool) { return 1000*sortRowCost - 1, true }
	before := strings.Join(screenLines(m)[:5], "\n")
	pressAndWait(m, key("s"))
	if got := strings.Join(screenLines(m)[:5], "\n"); m.sortCol != -1 || m.sorting || got != before {
		t.Errorf("sorted by %d, sorting %v:\n%s", m.sortCol, m.sorting, got)
	}
	if got := bottomLine(m); !strings.Contains(got, "not enough memory to sort") {
		t.Errorf("the footer is %q", got)
	}
	// With just the memory it takes, it sorts.
	m.freeMemory = func() (uint64, bool) { return 1000 * sortRowCost, true }
	pressAndWait(m, key("s"))
	if m.sortCol != 0 {
		t.Errorf("not sorted afterwards: %q", m.statusMsg)
	}
}

// TestSortWithin_RunsOutOnTheWay: the cells turn out not to fit.
func TestSortWithin_RunsOutOnTheWay(t *testing.T) {
	var asked atomic.Int64
	free := func() (uint64, bool) {
		if asked.Add(1) < 3 {
			return 1 << 40, true
		}
		return spareMemory, true
	}
	order, ok := sortWithin(free, 10, func(giveUp *atomic.Bool) []uint32 {
		for deadline := time.Now().Add(10 * time.Second); !giveUp.Load(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("never told to give up")
				break
			}
		}
		return nil
	})
	if ok || order != nil {
		t.Errorf("sorted: %v, %v", order, ok)
	}
}

func TestExtractSortKeys_GivesUp(t *testing.T) {
	m := newTestModel(t, uniqueRows("x", 100))
	waitIndexed(t, m)
	edited, _ := m.scanEdits()
	giveUp := new(atomic.Bool)
	giveUp.Store(true)
	if keys := extractSortKeys(nil, giveUp, m.file, edited, cellNumbers{}, nil, 100, 0, 1); strings.Join(keys, "") != "" {
		t.Errorf("read on: %q", keys)
	}
}

// TestSort_MemoryUnknown: not being told is no reason to refuse.
func TestSort_MemoryUnknown(t *testing.T) {
	m := newTestModel(t, uniqueRows("x", 100))
	waitIndexed(t, m)
	m.freeMemory = func() (uint64, bool) { return 0, false }
	pressAndWait(m, key("s"))
	if m.sortCol != 0 {
		t.Errorf("not sorted: %q", m.statusMsg)
	}
}

// TestSort_CancelledAndWithoutTheMemory: a sort both stopped and out of
// memory says only what the user did.
func TestSort_CancelledAndWithoutTheMemory(t *testing.T) {
	m := newTestModel(t, uniqueRows("x", 100))
	waitIndexed(t, m)
	m.width, m.height = 100, 8
	m.freeMemory = func() (uint64, bool) { return 0, true }
	_, cmd := m.Update(key("s"))
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(cmd())
	if m.statusMsg != "cancelled" {
		t.Errorf("status %q", m.statusMsg)
	}
}

// TestProfile_TooManyValues: past what the values may take, they are no
// longer told apart; the rest of the profile is as before.
func TestProfile_TooManyValues(t *testing.T) {
	const rows = 1000
	for _, tc := range []struct {
		name, prefix string
		room         int64
		counted      bool
	}{
		{"numbers, all fit", "", rows * (valueCost + 3), true},
		{"numbers, too many", "", rows * valueCost / 2, false},
		{"text, all fit", "x", rows * (valueCost + 4), true},
		{"text, too many", "x", rows * valueCost / 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, uniqueRows(tc.prefix, rows))
			waitIndexed(t, m)
			m.width, m.height = 100, 200
			m.profileRoom = tc.room
			pressAndWait(m, key("S"))
			r := m.sumResult
			if r.nonNull != rows || r.uncounted == tc.counted || (r.unique == rows) != tc.counted {
				t.Fatalf("n %d, unique %d, uncounted %v", r.nonNull, r.unique, r.uncounted)
			}
			if tc.prefix == "" && (r.sum != rows*(rows-1)/2 || r.min != 0 || r.max != rows-1) {
				t.Errorf("sum %v, min %v, max %v", r.sum, r.min, r.max)
			}
			footer := bottomLine(m)
			if tc.prefix != "" {
				want := "unique:too many to count  n:1000"
				if tc.counted {
					want = "unique:1000/1000"
				}
				if !strings.Contains(footer, want) {
					t.Errorf("footer %q, want %q", footer, want)
				}
			}
			m.handleKey(key("H"))
			want := "  unique too many to count"
			if tc.counted {
				want = "  unique 1000"
			}
			if got := stripANSI(m.View().Content); !strings.Contains(got, want) {
				t.Errorf("the help lacks %q", want)
			}
		})
	}
}

// TestProfile_FewValuesInManyRows: what counts is how many differ, however
// many rows and workers there are.
func TestProfile_FewValuesInManyRows(t *testing.T) {
	m := newTestModel(t, "h\n"+strings.Repeat("a\nb\na\n", 20_000))
	waitIndexed(t, m)
	m.profileRoom = 1000 * valueCost
	pressAndWait(m, key("S"))
	if r := m.sumResult; r.uncounted || r.unique != 2 || r.topValue != "a" || r.topCount != 40_000 {
		t.Errorf("unique %d (uncounted %v), top %q ×%d", r.unique, r.uncounted, r.topValue, r.topCount)
	}
}

// TestProfile_LongValues: a few long ones take as much as many short ones.
func TestProfile_LongValues(t *testing.T) {
	long := strings.Repeat("y", 100_000)
	m := newTestModel(t, uniqueRows(long, 20))
	waitIndexed(t, m)
	m.profileRoom = 1_000_000
	pressAndWait(m, key("S"))
	if !m.sumResult.uncounted || m.sumResult.nonNull != 20 {
		t.Errorf("uncounted %v, n %d", m.sumResult.uncounted, m.sumResult.nonNull)
	}
}

// TestProfile_ValuesSharedByWorkers: a value many of the goroutines meet
// takes room once, so that the limit is the same on every machine.
func TestProfile_ValuesSharedByWorkers(t *testing.T) {
	const values = 1000
	var b strings.Builder
	b.WriteString("h\n")
	for i := range 200 * values {
		fmt.Fprintf(&b, "x%d\n", i%values)
	}
	m := newTestModel(t, b.String())
	waitIndexed(t, m)
	m.profileRoom = values * (valueCost + 4)
	pressAndWait(m, key("S"))
	if r := m.sumResult; r.uncounted || r.unique != values || r.topValue != "x0" || r.topCount != 200 {
		t.Errorf("unique %d (uncounted %v), top %q ×%d", r.unique, r.uncounted, r.topValue, r.topCount)
	}
}

// TestProfile_LittleMemory: the values take no more than a quarter of what is
// left, and as much as they may where that isn't known.
func TestProfile_LittleMemory(t *testing.T) {
	const rows = 1000
	for _, tc := range []struct {
		free      uint64
		known     bool
		uncounted bool
	}{
		{4 * rows * (valueCost + 4), true, false},
		{3 * rows * valueCost, true, true},
		{0, false, false},
	} {
		m := newTestModel(t, uniqueRows("x", rows))
		waitIndexed(t, m)
		m.freeMemory = func() (uint64, bool) { return tc.free, tc.known }
		pressAndWait(m, key("S"))
		if r := m.sumResult; r.uncounted != tc.uncounted || r.nonNull != rows {
			t.Errorf("%d free (known %v): uncounted %v, n %d", tc.free, tc.known, r.uncounted, r.nonNull)
		}
	}
}
