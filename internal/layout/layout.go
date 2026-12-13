// Package layout decides how many display columns to give each CSV column
// so a row fits in the terminal width, independent of rendering. It
// implements the "don't clip a column by just 1-2 characters" rule from
// AGENTS.md: a column that would only be shaved by 1 or 2 characters is
// left at full width instead, and that couple of characters is taken from
// columns that are already being truncated more substantially.
package layout

// MinWidth is the narrowest a column is ever allocated, however severe the
// overflow. Below this nothing meaningful can be shown even with an
// ellipsis.
const MinWidth = 1

// smallCut is the cut size (in display cells) considered too small to be
// worth clipping a column for; see the package doc.
const smallCut = 2

// Allocate returns, for each ideal column width, how much width it should
// actually get so the row fits within available display cells (already net
// of separators — the caller subtracts those). If the total ideal width
// already fits, or overflows by no more than smallCut cells altogether, no
// column is truncated and the (slight) overflow is accepted rather than
// clipping a column by an unreadable sliver.
func Allocate(ideal []int, available int) []int {
	if len(ideal) == 0 {
		return []int{}
	}

	total := 0
	for _, w := range ideal {
		total += w
	}

	allocated := make([]int, len(ideal))
	copy(allocated, ideal)

	excess := total - available
	if excess <= smallCut {
		return allocated
	}

	shrinkWidest(allocated, excess, nil)
	avoidSmallCuts(allocated, ideal)

	return allocated
}

// shrinkWidest removes `excess` display cells total from allocated, one
// cell at a time from whichever eligible column is currently widest (ties
// broken by lowest index). This converges toward equalized column widths
// rather than a proportional-but-uneven cut. Columns for which eligible
// returns false are never touched (used when redistributing a small-cut
// deficit onto the remaining truncated columns); a nil eligible means every
// column is fair game. It stops early, leaving less than `excess` removed,
// if no eligible column can give up any more width.
func shrinkWidest(allocated []int, excess int, eligible func(i int) bool) {
	for excess > 0 {
		best := -1
		for i := range allocated {
			if allocated[i] <= MinWidth {
				continue
			}
			if eligible != nil && !eligible(i) {
				continue
			}
			if best == -1 || allocated[i] > allocated[best] {
				best = i
			}
		}
		if best == -1 {
			return // nothing left that can be shrunk further
		}
		allocated[best]--
		excess--
	}
}

// avoidSmallCuts restores any column cut by only 1 or 2 cells to full
// width, pushing that deficit onto columns already cut by more than
// smallCut. If no such column exists to absorb the deficit, the small cut
// is left in place (a few cells of overflow beats an unsatisfiable
// constraint).
func avoidSmallCuts(allocated, ideal []int) {
	for i := range allocated {
		cut := ideal[i] - allocated[i]
		if cut <= 0 || cut > smallCut {
			continue
		}

		deficit := cut
		allocated[i] = ideal[i]

		eligible := func(j int) bool {
			return j != i && ideal[j]-allocated[j] > smallCut
		}
		shrinkWidest(allocated, deficit, eligible)
	}
}
