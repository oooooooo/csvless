package layout

// Sanitize makes s safe to show as exactly one physical terminal line:
// a run of line breaks and tabs becomes a single space, and every other
// control character is shown as a visible symbol rather than reaching the
// terminal as a command (see Inert).
//
// This matters because RFC 4180 allows a quoted CSV field to contain a
// literal embedded newline (a multi-line cell), which encoding/csv passes
// through verbatim. Rendering such a field as-is would inject unplanned
// line breaks into the grid, silently breaking the fixed-height viewport
// and scroll-position math that assumes one row = one terminal line. A run
// of consecutive break characters (e.g. "\r\n") collapses to a single
// space rather than one per character.
func Sanitize(s string) string { return inert(s, inertGrid) }

// PrepareCell bounds and sanitizes a raw CSV field for display in a column
// no wider than maxWidth cells: it cuts to a safe byte prefix first, then
// strips line breaks/tabs and composes halfwidth voiced-kana pairs (see
// ComposeVoicedKana) from just that prefix.
//
// The order matters for performance, not just correctness: a real CSV cell
// can be hundreds of KB long (this project's own sample data has one), so
// sanitizing (or measuring the width of) the full field before it's known
// only a handful of characters will ever be shown would make rendering a
// single screen scale with total cell content instead of with the terminal
// width.
//
// More of s is read until it fills maxWidth cells, up to BytesPerCell for
// each: some bytes have no cell of their own (combining marks, line breaks
// in a row). Text cut before it filled them ends in the ellipsis, since
// nothing after this can tell that it was cut.
func PrepareCell(s string, maxWidth int) string {
	limit := BytesPerCell * (maxWidth + 1)
	for size := 4 * (maxWidth + 1); ; size *= 2 {
		prefix := cutBytes(s, min(size, limit))
		cell := ComposeVoicedKana(Sanitize(prefix))
		// Up to 2 cells may be of a cluster cut apart, which can measure
		// wider than the whole one.
		if len(prefix) == len(s) || WidthCapped(cell, maxWidth+3) == maxWidth+3 {
			return cell
		}
		if size >= limit {
			return cutMarked(cell)
		}
	}
}

// cutMarked is cell, the start of a longer one, with the ellipsis in place
// of its last cluster, which may have been cut apart.
func cutMarked(cell string) string {
	end, last := 0, 0
	for g := graphemeWidth.StringGraphemes(cell); g.Next(); {
		end = last
		last += len(g.Value())
	}
	return cell[:end] + ellipsis
}
