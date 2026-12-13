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
func PrepareCell(s string, maxWidth int) string {
	return ComposeVoicedKana(Sanitize(safePrefix(s, maxWidth+1)))
}
