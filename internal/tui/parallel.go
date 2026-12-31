package tui

// universeRow maps a position within the current filter universe to its
// data-row index: identity when no filter is active (universe == nil),
// the filter's indirection otherwise. Shared by the parallel.Chunks
// callers that read rows by position.
func universeRow(universe []uint32, i int) int {
	if universe != nil {
		return int(universe[i])
	}
	return i
}
