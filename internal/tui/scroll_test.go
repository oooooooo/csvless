package tui

import "testing"

func TestClamp(t *testing.T) {
	cases := []struct {
		v, lo, hi, want int
	}{
		{5, 0, 10, 5},
		{-1, 0, 10, 0},
		{11, 0, 10, 10},
		{0, 0, 0, 0},
	}
	for _, c := range cases {
		if got := clamp(c.v, c.lo, c.hi); got != c.want {
			t.Errorf("clamp(%d,%d,%d) = %d, want %d", c.v, c.lo, c.hi, got, c.want)
		}
	}
}

func TestScrollToShow_AlreadyVisible_NoChange(t *testing.T) {
	// viewport [3,8), row=5 already inside -> no scroll.
	got := scrollToShow(3, 5, 5)
	if got != 3 {
		t.Errorf("got %d, want 3 (no scroll needed)", got)
	}
}

func TestScrollToShow_RowAboveViewport_ScrollsUpToRow(t *testing.T) {
	got := scrollToShow(10, 4, 5)
	if got != 4 {
		t.Errorf("got %d, want 4", got)
	}
}

func TestScrollToShow_RowBelowViewport_ScrollsDownMinimally(t *testing.T) {
	// viewport [0,5), row=7 -> scroll so row is the last visible line: top=3.
	got := scrollToShow(0, 7, 5)
	if got != 3 {
		t.Errorf("got %d, want 3", got)
	}
}

func TestScrollToShow_NeverNegative(t *testing.T) {
	got := scrollToShow(0, 0, 5)
	if got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}
