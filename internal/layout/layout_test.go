package layout

import (
	"math/rand/v2"
	"testing"
)

func TestAllocate_FitsAlready_NoTruncation(t *testing.T) {
	got := Allocate([]int{3, 4, 5}, 20)
	want := []int{3, 4, 5}
	assertEqual(t, got, want)
}

func TestAllocate_ExactFit_NoTruncation(t *testing.T) {
	got := Allocate([]int{3, 4, 5}, 12)
	want := []int{3, 4, 5}
	assertEqual(t, got, want)
}

func TestAllocate_EqualColumns_EvenCut(t *testing.T) {
	// 30 wide, need to fit in 21: cut 9 total, 3 columns -> 3 each.
	got := Allocate([]int{10, 10, 10}, 21)
	want := []int{7, 7, 7}
	assertEqual(t, got, want)
}

func TestAllocate_GreedyEqualizesUnevenColumns(t *testing.T) {
	// The widest column should absorb cuts first, converging columns
	// toward each other rather than cutting proportionally (which would
	// still leave the wide column disproportionately wide).
	got := Allocate([]int{20, 5, 5}, 20)
	// excess = 10; only col0 is above 5 until it reaches 10 (5 cuts),
	// then col0/1/2 would tie... but col1,2 are already ideal (5), so all
	// further cuts must come from col0 alone once it can't go below others
	// without violating "don't cut columns that already fit". Expect
	// col0 truncated down to fit, others untouched.
	sum := got[0] + got[1] + got[2]
	if sum != 20 {
		t.Fatalf("sum = %d, want 20 (got %+v)", sum, got)
	}
	if got[1] != 5 || got[2] != 5 {
		t.Errorf("narrow columns should be left alone: got %+v", got)
	}
	if got[0] != 10 {
		t.Errorf("wide column should absorb the cut: got[0] = %d, want 10", got[0])
	}
}

// TestAllocate_ASmallCutNothingElseCanTake: a column 1 or 2 cells too wide
// was left so, and the end of its value fell off the screen with no "…"
// to say so (#7). Only another column that is cut anyway can spare it.
func TestAllocate_ASmallCutNothingElseCanTake(t *testing.T) {
	assertEqual(t, Allocate([]int{40}, 39), []int{39})
	assertEqual(t, Allocate([]int{40}, 38), []int{38})
	assertEqual(t, Allocate([]int{10, 10, 3}, 21), []int{9, 9, 3})
}

// TestAllocate_NeverMoreThanAvailable tries every width for all kinds of
// rows: the columns fit in it, unless each is down to MinWidth.
func TestAllocate_NeverMoreThanAvailable(t *testing.T) {
	rnd := rand.New(rand.NewPCG(7, 7))
	for range 3000 {
		ideal := make([]int, 1+rnd.IntN(6))
		total := 0
		for i := range ideal {
			ideal[i] = 1 + rnd.IntN(12)
			total += ideal[i]
		}
		for available := range total + 2 {
			got := Allocate(ideal, available)
			sum := 0
			for i, w := range got {
				sum += w
				if w < MinWidth || w > ideal[i] {
					t.Fatalf("Allocate(%v, %d) = %v", ideal, available, got)
				}
			}
			if want := min(total, max(available, len(ideal)*MinWidth)); sum != want {
				t.Fatalf("Allocate(%v, %d) = %v, %d cells, want %d", ideal, available, got, sum, want)
			}
		}
	}
}

func TestAllocate_SmallPerColumnCutRedistributed(t *testing.T) {
	// ideal sum=40, available=30 -> excess=10, spread across 4 equal
	// columns evenly would be 2.5 each; with integer greedy allocation no
	// column should end up truncated by just 1 or 2 while others are cut
	// more unevenly. Here we just assert no column's cut lands in {1,2}
	// unless every column's cut is in that range (which would be
	// unavoidable).
	ideal := []int{10, 10, 10, 10}
	got := Allocate(ideal, 30)
	total := 0
	for i, w := range got {
		total += w
		cut := ideal[i] - w
		if cut == 1 || cut == 2 {
			t.Errorf("column %d has an avoidable small cut of %d (widths=%+v)", i, cut, got)
		}
	}
	if total != 30 {
		t.Errorf("total = %d, want 30", total)
	}
}

func TestAllocate_NeverBelowMinWidth(t *testing.T) {
	got := Allocate([]int{100, 100}, 4)
	for i, w := range got {
		if w < MinWidth {
			t.Errorf("col %d width %d below MinWidth %d", i, w, MinWidth)
		}
	}
}

func TestAllocate_EmptyColumns(t *testing.T) {
	got := Allocate(nil, 80)
	if len(got) != 0 {
		t.Errorf("got %+v, want empty", got)
	}
}

func assertEqual(t *testing.T, got, want []int) {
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
