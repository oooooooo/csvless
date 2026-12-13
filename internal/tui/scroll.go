package tui

// clamp bounds v to [lo, hi].
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// scrollToShow returns the viewport top row needed so that row is visible
// within a window of `visible` rows starting at top, scrolling as little as
// possible (matching less/vi behavior: moving the cursor just past the edge
// of the screen nudges the view by the minimum amount, not a full page).
func scrollToShow(top, row, visible int) int {
	if visible <= 0 {
		return top
	}
	if row < top {
		return row
	}
	if row >= top+visible {
		return row - visible + 1
	}
	return top
}

// lastVisibleColumn returns the last column index (inclusive, relative to
// widths) that fits alongside column `left` within `available` display
// cells, counting a separator between each pair of adjacent columns. It
// always includes `left` itself, even if that column's own ideal width
// exceeds available: a single very wide column still has to be shown as
// something, and layout.Allocate already degrades it gracefully by
// shrinking it toward MinWidth. Columns are variable-width (unlike rows,
// which are always exactly one line), so this can't reuse scrollToShow's
// fixed-size-window math.
func lastVisibleColumn(widths []int, left, available int) int {
	if left >= len(widths) {
		return left
	}
	total := widths[left]
	right := left
	for right+1 < len(widths) {
		next := total + len(separator) + widths[right+1]
		if next > available {
			break
		}
		total = next
		right++
	}
	return right
}

// scrollLeftToShow returns the viewport left column needed so that col is
// visible given each column's ideal width, scrolling as little as possible
// (mirroring scrollToShow, but column-width-aware since columns aren't
// fixed-size).
func scrollLeftToShow(widths []int, left, col, available int) int {
	if col < left {
		return col
	}
	for lastVisibleColumn(widths, left, available) < col && left < col {
		left++
	}
	return left
}
