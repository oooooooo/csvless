// Package tui renders a csvindex.File as a scrollable, less/vi-like grid
// using bubbletea, applying internal/layout to keep wide rows on one line
// and internal/keymap to resolve key presses to actions.
package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/fileset"
	"github.com/oooooooo/csvless/internal/keymap"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/memory"
	"github.com/oooooooo/csvless/internal/parallel"
	"github.com/oooooooo/csvless/internal/sortview"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// indexPollInterval controls how often the model checks csvindex.File's
// progress while a large file is still being indexed in the background.
// Polling (rather than a push callback) sidesteps the chicken-and-egg
// problem of a callback needing the *tea.Program before the program, whose
// construction needs the model, which needs the file, can exist.
const indexPollInterval = 100 * time.Millisecond

// maxColWidth caps how wide a single column is ever allowed to get, so one
// pathologically long cell (real CSVs in the wild can have single fields
// hundreds of KB long) can't blow up the whole row layout. Full content is
// still reachable via the ExpandCell action.
const maxColWidth = 40

// cellStart is how many bytes of a cell the grid reads: more than
// layout.PrepareCell looks at for maxColWidth cells, by a rune, so it draws
// what it would draw of the whole cell, and knows when there is more.
const cellStart = layout.BytesPerCell*(maxColWidth+1) + utf8.UTFMax

const (
	separator = " "
	// headerLine is the one screen line View() always renders at the top —
	// the real header under normal operation, or synthetic "col 1", "col
	// 2", ... labels under --no-header (see headerFields) — as distinct
	// from Model.headerRows, which is a file *row-index* offset (0 or 1)
	// that has nothing to do with how much screen space the pinned top
	// line takes: that line is drawn unconditionally either way.
	headerLine = 1
	// footerRows is the one screen line View() always ends with: identity
	// and state on the left (file, delimiter, status, search/filter/sum)
	// with the cursor position pinned to the right edge. One line rather
	// than two: everything that used to justify a second line was moved out
	// instead — the sort indicator into the sorted column's own header cell
	// (see sortMarker), the unsaved-edits notice into a " [+]" after the
	// file name, the filter's match count into the position pin's denominator —
	// and whatever still competes for the room is arbitrated by fitFooter's
	// priority drops. A single unconditional line also keeps the height
	// static by construction, which two lines only achieved by keeping a
	// usually-blank state line permanently on screen (async sort/sum
	// results arrive on handlers that don't re-clamp viewportTop, so the
	// height must never depend on them). A save question, opened and
	// closed only by keys, adds a line of its own (see footerLines).
	footerRows = 1
	// borderRows is the lines -border adds: above the header, below it,
	// and below the rows.
	borderRows = 3
)

// borderGlyphs is the set of glyphs -border draws with. Every glyph must
// be 1 cell: gridWidth, the column fitting in scroll.go and borderRule's
// one-glyph-per-cell rules all count it that way.
type borderGlyphs struct {
	topLeft, topMid, topRight          string
	midLeft, midMid, midRight          string
	bottomLeft, bottomMid, bottomRight string
	horizontal, vertical               string
}

var (
	boxBorder = borderGlyphs{
		"┌", "┬", "┐",
		"├", "┼", "┤",
		"└", "┴", "┘",
		"─", "│",
	}
	asciiBorder = borderGlyphs{
		"+", "+", "+",
		"+", "+", "+",
		"+", "+", "+",
		"-", "|",
	}
)

// borderSet is the glyph set for this process. Box drawing is East Asian
// Ambiguous, so under RUNEWIDTH_EASTASIAN=1 each glyph is 2 cells and a
// box border would no longer fit the grid; ASCII is drawn instead, as
// neovim does for its window separators under ambiwidth=double. Repeating
// "─" at half the count (as fzf does) would still leave "│" and "┼" 2 cells
// wide, costing a column of data per separator in a dense grid.
var borderSet = func() borderGlyphs {
	if layout.AmbiguousWide() {
		return asciiBorder
	}
	return boxBorder
}()

// borderStyle dims -border's box-drawing lines (Faint, like hintStyle) so
// they read as chrome around the data rather than data themselves.
var borderStyle = lipgloss.NewStyle().Faint(true)

// borderVBar is the styled "│" renderRow writes between and around
// columns when -border is on, precomputed once (like columnColorANSI)
// rather than calling lipgloss.Style.Render per column of every visible
// row on every render — the same per-call overhead columnColorANSI exists
// to avoid for data cells.
var borderVBar = borderStyle.Render(borderSet.vertical)

// borderRule renders one full-width box-drawing line for -border — the
// top border, the header/data divider, or the bottom border — from left,
// through each column's width in borderSet.horizontal joined by mid, to
// right.
func borderRule(widths []int, left, mid, right string) string {
	var b strings.Builder
	b.WriteString(left)
	for i, w := range widths {
		if i > 0 {
			b.WriteString(mid)
		}
		b.WriteString(strings.Repeat(borderSet.horizontal, w))
	}
	b.WriteString(right)
	return borderStyle.Render(b.String())
}

type mode int

const (
	modeNormal mode = iota
	modeExpandedCell
	modeHelp
	modeSavePrompt
	modeSearch
	modeFilter
	modeConfirmQuit
	modeConfirmOverwrite
	modeConfirmConflict
	modeConfirmReopen
)

// statusKind classifies a statusMsg for footer coloring (see setStatus):
// statusNeutral is the zero value so a struct literal or a stray direct
// assignment to statusMsg (the two "clear" sites, which set it to "")
// defaults to today's unstyled appearance rather than an unintended color.
type statusKind int

const (
	statusNeutral statusKind = iota
	statusSuccess
	statusError
)

// setStatus sets the footer's status message together with its kind, so
// the two can never drift apart — a direct m.statusMsg = "..." assignment
// elsewhere would leave a stale kind from whatever message was shown
// before it, silently coloring an unrelated later message. Every call site
// that sets a real (non-empty) status message goes through this instead.
func (m *Model) setStatus(kind statusKind, format string, args ...any) {
	// Messages quote file names, cell values and errors that embed them:
	// shown, never obeyed by the terminal (see layout.Inert).
	m.statusMsg = layout.Inert(fmt.Sprintf(format, args...))
	m.statusKind = kind
	m.statusWordings = nil
}

// endBusyNotice clears notice, a "still …; Esc stops it" refusal of a
// second scan, once the scan it waited on is done, so the footer does
// not go on saying it is busy.
func (m *Model) endBusyNotice(notice string) {
	if m.statusMsg == notice {
		m.statusMsg, m.statusKind = "", statusNeutral
	}
}

// sheetSource is the part of *xlsxindex.Workbook sheet navigation uses.
// Sheet must not block: ready=false means the sheet is still loading, and
// ready=true with a non-nil err means it failed to load for good.
type sheetSource interface {
	Visible(i int) bool
	Sheet(i int) (file *csvindex.File, ready bool, err error)
}

// fileSource is a sheetSource whose sheets are separate CSV files (see
// NewFiles), each with its own save path and header detection.
type fileSource interface {
	sheetSource
	Path(i int) string
	NoHeader(i int) bool
	// Asked reports whether Sheet was ever asked for file i.
	Asked(i int) bool
	// Reopen opens file i again, as it is now, in place of the one open.
	Reopen(i int) (*csvindex.File, error)
	// Detach detaches the files that are of (see csvindex.File.Detach).
	Detach(of os.FileInfo) error
}

// Model is the bubbletea model driving the csvless viewer.
type Model struct {
	file     *csvindex.File
	keys     keymap.Map
	overlay  *edits.Overlay
	savePath string // where "w" saves by default; "" if there's no sensible default (e.g. piped stdin), in which case "w" prompts for a path

	// headerRows is 1 normally (file row 0 is a real header, pinned on
	// screen) or 0 under --no-header (file row 0 is ordinary data, and
	// headerFields synthesizes "col 1", "col 2", ... labels instead). It
	// was a package const until --no-header needed it to vary per
	// session; every place that already added it as a data-row offset
	// keeps doing exactly that, just against this field instead.
	headerRows int

	// columnsDrawn is the largest field count of any data row rendered so
	// far, or the cursor's column if it was drawn further right, and (with
	// row 0's own field count) is what columnCount reports.
	// Row 0 alone can't decide how many columns the grid has: on a ragged
	// file it may be narrower than the records below it — a call detail
	// record (CDR) export leads with a banner line holding no delimiter at all, and
	// sizing the grid to that hid all 200-odd real columns with no way to
	// scroll to them.
	//
	// Sampling only rendered rows keeps this within AGENTS.md's rule
	// against scanning a whole file to lay out the screen, at the cost of
	// columns appearing as wider rows scroll into view. It only ever grows,
	// so scrolling from a long record onto a short one can't retract
	// columns (and clamp the cursor) out from under the user.
	columnsDrawn int

	// shown is overlay as the grid shows it; see shownEdits.
	shown shownEdits
	// dirty is true whenever overlay holds an edit not yet reflected in a
	// successful save. Every save rewrites the whole file from the current
	// overlay, so this is a single flag rather than per-cell state: it
	// goes true on any overlay.Set, and false again on the next
	// saveResultMsg with no error. "q" checks it to guard against quitting
	// with edits still only in memory — the case that matters most is
	// piped stdin, which never autosaves (see editorFinishedMsg's
	// handling) and so would otherwise lose them silently.
	dirty bool

	// quitAfterSave is true from the moment "w" is chosen at the
	// modeConfirmQuit prompt until the resulting saveResultMsg arrives:
	// unlike "y", "w" must never quit before the save has actually
	// succeeded, so the quit is deferred to saveResultMsg's handling
	// instead of firing immediately.
	quitAfterSave bool

	// overwritePath is the existing file the "w" prompt was given while
	// modeConfirmOverwrite asks whether to replace it. savedPaths are the
	// files this session has saved to (or was allowed to replace), which
	// the prompt doesn't ask about again.
	overwritePath string
	// questionShown is the path an open save question names, with the
	// file a symlink there led to when the question opened (see
	// questionPath): what its yes may replace, read once rather than at
	// each redraw.
	questionShown string
	// questionFile is the name of the file questionShown ends with, which
	// a narrow question keeps before anything else of it.
	questionFile string
	savedPaths   map[string]bool

	// conflicts are the paths whose save was refused because the file
	// changed on disk (see ErrChangedOnDisk), is read-only (see
	// ErrReadOnly) or has other hard links (see ErrHardLinked). Autosave
	// skips them, and "w" asks whether to overwrite the file or save a
	// copy instead.
	conflicts map[string]bool
	// writeReadOnly are the read-only files the user said to overwrite:
	// later saves there go ahead without asking again.
	writeReadOnly map[string]bool
	// writeLinked are likewise the hard-linked files the user said to
	// overwrite, breaking the link.
	writeLinked map[string]bool
	// refused is, per conflicted path, what the refusal shown found
	// there: all an overwrite ("o", or "y" at the save prompt) may
	// replace.
	refused map[string]*foundVersion
	// failed is why the last save to a buffer's own file failed, per path,
	// when it was the file's or its folder's doing (see fileFailure): "w"
	// then asks whether to try again or save a copy elsewhere.
	failed map[string]string
	// openWith are, per path saved to, the flags the file is to be opened
	// with from now on (see EndNotes).
	openWith map[string]string
	// questionFailed is that reason while "w" asks so, "" while it asks
	// about a conflict.
	questionFailed string
	// questionPermit is the permit an open overwrite question (or the
	// save prompt) will give its save, fixed when it was opened: a
	// refusal arriving meanwhile doesn't change what the screen showed.
	questionPermit *foundVersion

	// saveRunning is the save running now, if any; saveQueue holds the
	// ones asked for since, which start one at a time as each result is
	// handled (see requestSave). quitWhenSaved is set when q arrives while
	// any are running or waiting: quitting then
	// would end the program before they finish, possibly leaving an
	// older state in the file than the one on screen (U right after an
	// edit can look clean before the save writing the undo lands).
	saveRunning   *saveRequest
	saveQueue     []saveRequest
	quitWhenSaved bool

	// mustSave marks buffers whose last save request was refused or
	// whose saved copy another save has since replaced: they are unsaved
	// even when their overlay equals the last snapshot saved (U back to
	// it, say), until a save of theirs lands.
	mustSave map[int]bool

	// Formula previews (see requestPreview). previewer calculates edited
	// xlsx formulas in the background, started on the first edit and
	// stopped by Close or previewStop. previewGen numbers each request and
	// previewKey is the editsKey it was made for; previewValues holds the
	// latest request's results once they are in, and previewValuesKey the
	// editsKey they belong to. previewWaiting holds what waits for them.
	// rowCacheKey is the state rowCache's rows were prepared under.
	previewer        *xlsxindex.Previewer
	previewStop      chan struct{}
	previewGen       uint64
	previewKey       string
	previewValues    map[xlsxindex.PreviewCell]xlsxindex.PreviewValue
	previewValuesKey string
	// computed is what the cells in previewValues show, by sheet.
	computed       map[int]*edits.Overlay
	previewWaiting []waitingAction
	rowCacheKey    string

	// The clipboard (see clipboard.go): y runs its helper in the
	// background.
	clip clipState

	// editing is true while $EDITOR runs on a cell (startExternalEdit
	// until editorFinishedMsg). The mode stays modeNormal then, so a
	// deferred quit checks this too (see quitBlocked): quitting before
	// the editor's result arrives would drop the edit.
	editing bool
	// editPath is the temp file $EDITOR runs on, while editing, and
	// editSeed the value it was given. Close sees to the file if a signal
	// ends the program with the editor's result dropped.
	editPath, editSeed string
	// keptEdits are the temp files left for the user (see KeptEdits).
	keptEdits []string

	// onEditor is called as $EDITOR starts, and what it returns once that
	// ended; see OnEditor.
	onEditor func() (ended func())

	// autosaveDue marks sheets with an edit autosave couldn't save yet:
	// made while the file was still indexing (a save then would miss rows
	// not read yet), or an $EDITOR result that arrived for a sheet no
	// longer on screen. See autosaveIfDue for when they are saved.
	autosaveDue map[int]bool

	filename     string
	colorColumns bool
	border       bool
	width        int
	height       int

	row, col     int // cursor position: display position among data rows (row 0 = first row after header)
	viewportTop  int
	viewportLeft int // first column index rendered; scrolled to keep col in view (see View)

	pending string
	// pendingGen increments every time pending changes (buffered, cleared,
	// or resolved). A keySeqTimeoutMsg armed while pending held some
	// earlier value carries the gen it was armed with, so if more keys
	// arrive (or the sequence otherwise resolves) before the timer fires,
	// the stale message recognizes it's been superseded and no-ops instead
	// of misdispatching against whatever pending holds by then. See
	// armPendingTimeout's doc.
	pendingGen int
	// count buffers a leading digit sequence typed before a repeatable
	// motion (vi's "<n>G" convention: jump to row n). It's a separate
	// accumulator from pending rather than folded into keymap's
	// string-sequence buffering: digits 1-9 aren't bound to any action, so
	// keymap.Map.Lookup would just report them unbound and drop them —
	// count intercepts them earlier, before pending/Lookup ever see them.
	count string
	mode  mode

	expandedScroll int // first visible line within modeExpandedCell's wrapped content
	expanded       expandedCell
	helpScroll     int // first visible line of the help

	indexingDone bool

	// polling is true while a tickMsg is scheduled. The tickMsg loop
	// stops itself once the current file is indexed and no sheet switch
	// is pending, so a later switch onto a sheet still loading (or still
	// indexing) has to start it again — see handleKey.
	polling bool

	// viewGen counts changes of which rows are on screen: a sheet switch,
	// or a filter applied or cleared. Sort, filter, search and profile
	// jobs record it when they start and their results are dropped if it
	// has changed by the time they arrive: each job read the old rows, so
	// its row numbers mean nothing in the new ones.
	viewGen int
	// sheetGen counts sheet switches only. A filter job scans the whole
	// sheet rather than the rows on screen, so it checks this instead of
	// viewGen: the filter entered last must still apply after an earlier
	// one finishes.
	sheetGen int

	// cutWatched are the files noticeCut waits on to be found cut short,
	// and cutAnswered those whose reopen question was answered without
	// reopening them (see handleConfirmReopenKey).
	cutWatched  map[*csvindex.File]bool
	cutAnswered map[*csvindex.File]bool
	// cuts wakes waitCutShort when a watched file is found cut short.
	cuts chan struct{}

	// indexErrReported keeps a background-indexing failure (File.IndexErr,
	// e.g. the temp file backing piped stdin becoming unreadable mid-growth)
	// from re-announcing itself on every poll tick: the error is permanent
	// once set, but statusMsg is transient by design, so without this flag
	// the same message would reappear after every keypress that cleared it.
	indexErrReported bool

	sortCol int // -1 = unsorted
	sortDir sortview.Order
	order   rowOrder // composed filter+sort display-position -> data-row-index mapping; see its doc

	// sorting/searching/filtering/summing below stay four separate booleans
	// rather than one shared "busy" flag or a unified state machine on
	// purpose: each guards exactly one dispatch site against exactly one
	// result-message type (sortResultMsg clears sorting and nothing else,
	// and so on), and the four operations are allowed to overlap — a slow
	// filter scan shouldn't block starting a search. A merged flag would
	// have to answer "busy with what?" anyway, and folding them into the
	// mode enum would conflate "what the UI is showing" with "what's in
	// flight in the background," which are independent axes (a search runs
	// while mode stays modeNormal).
	//
	// sorting is true from the moment a sort's async key-extraction pass is
	// dispatched until its sortResultMsg comes back. toggleSort refuses to
	// start another sort while true: extraction reads every row (one Row
	// call per row, each fully CSV-decoding it) which on a multi-million
	// row file can take several seconds with nothing else on screen
	// changing in the meantime, and sortCol/sortDir aren't updated until
	// the result arrives. Without this guard, an impatient repeat press of
	// 's' during that window reads the same stale sortCol/sortDir as the
	// first press and dispatches a second identical ascending sort instead
	// of advancing to descending/off, so the cycle looks stuck no matter
	// how many times it's pressed — indistinguishable from sort simply not
	// working.
	sorting bool
	// jobs are the runs those four guard, to stop them by (see stopJob).
	jobs [jobKinds]*job
	// maxOrderRows is the constant of that name, but in tests, which can't
	// have a file of that many rows. int64, as int may have 32 bits.
	maxOrderRows int64
	// freeMemory is memory.Available, and profileRoom maxProfileRoom, but
	// in tests.
	freeMemory  func() (free uint64, known bool)
	profileRoom int64

	searchQuery string         // "" = no active search; set as soon as the user confirms a query, kept across n/N presses
	searchRe    *regexp.Regexp // compiled from searchQuery (with a (?i) prefix folded in if caseInsensitive); nil iff searchQuery == ""
	// searchForward is the direction searchQuery was originally confirmed
	// in — forward for "/", backward for "?" — mirroring less/vi: 'n'
	// repeats a search in this same direction, 'N' reverses it. Undefined
	// (stale) while searchQuery == "".
	searchForward bool
	// searchEntryForward is which prompt ("/" forward or "?" backward) is
	// currently open, or was open when indexing wasn't finished yet (see
	// searchPending) — startSearchEntry sets it, and handleSearchKey's
	// "enter" case reads it once the query is confirmed to decide both
	// where to start scanning from and what to store into searchForward.
	// Kept separate from searchForward itself so an entry that's cancelled
	// (Esc) or never confirmed can't retroactively change the direction
	// n/N already repeat.
	searchEntryForward bool
	// caseInsensitive is a static, whole-session setting from -i, not an
	// in-app toggle (mirrors csvlens's own -i flag): simpler than adding
	// another mode/keybinding for something that's a property of how the
	// user wants to search for the whole time they're looking at this
	// file, not something they're likely to flip mid-session.
	caseInsensitive bool
	// searching mirrors sorting's guard (see its doc): true from dispatch of
	// an async search scan until its searchResultMsg comes back, refusing a
	// second search dispatch in between.
	searching bool
	// searchPending is set when '/' or '?' is pressed before indexing has
	// finished, so the search prompt opens on its own, in whichever
	// direction was requested (see searchEntryForward), the moment
	// indexing completes (checked in the tickMsg handler) instead of
	// leaving the user to notice indexing finished and press '/'/'?' again
	// themselves. Cleared without opening the prompt if the mode has moved
	// on to something else (edit, save, quit-confirm...) by the time
	// indexing finishes, so it can never hijack focus away from whatever
	// the user is doing by then.
	searchPending bool

	filterQuery string // "" = no active filter; set as soon as the user confirms a (non-empty) query
	// filterExtended is whether the *active* filter (filterQuery) is being
	// matched in extended mode (comparison operators / regex, see
	// splitFilterOperator) rather than plain substring. Only meaningful
	// alongside filterQuery; set together with it in the filterResultMsg
	// handler.
	filterExtended bool
	// filterPromptExtended is the "&" prompt's own live toggle state (Tab
	// in handleFilterKey), separate from filterExtended so that toggling
	// mid-edit and then Esc-ing out doesn't retroactively change the mode
	// of an already-active filter — mirrors how m.input holds the
	// in-progress query text separately from the committed filterQuery
	// until Enter.
	filterPromptExtended bool
	// filtering mirrors sorting/searching's guard (see sorting's doc): true
	// from dispatch of an async filter scan until its filterResultMsg comes
	// back, refusing a second filter dispatch in between.
	filtering bool

	sumCol int // -1 = no sum shown; otherwise the column sumResult was computed for
	// sumEdits is the editsKey of the edits sumResult counts.
	sumEdits string
	// summing mirrors sorting/searching/filtering's guard (see sorting's
	// doc): true from dispatch of an async sum scan until its
	// sumResultMsg comes back, refusing a second sum dispatch in between.
	summing   bool
	sumResult sumStats

	input       textinput.Model // shared by modeSavePrompt, modeSearch, and modeFilter
	promptShift int             // runes of input's text left out at the left of the screen (see promptWindow)
	statusMsg   string
	statusKind  statusKind // meaningful only alongside statusMsg; see setStatus
	// statusWordings, if any, are statusMsg said in fewer and fewer words:
	// the first that fits has the whole footer (see setWordings).
	statusWordings []string

	// skippedRows counts the rows View just dropped because they couldn't
	// be read: they were cut off the file (see cutNotice).
	skippedRows int

	// malformedRows counts the rows View just drew that aren't valid CSV
	// (see csvindex.ErrMalformed), the header row among them, so
	// renderFooter can own up to them. Scoped to the rendered window
	// rather than the file, hence the footer's "on screen" wording: View
	// only ever looks at the visible rows, and scanning the whole file to
	// total these up is exactly the kind of thing AGENTS.md rules out.
	// Worth surfacing because a misdetected delimiter puts quotes out of
	// place in every row at once, and the grid alone doesn't say why its
	// cells look wrong (a CDR export did exactly this).
	malformedRows int

	// rowCache holds already-decoded-and-prepared rows, keyed by data row
	// index. Decoding a row, even only the start of each cell
	// (csvindex.File.RowStart), goes through all of its raw content — and
	// a real CSV in the wild (this project's own sample data) can have a
	// single row hundreds of KB long. Without this cache, every render (i.e. every
	// keystroke) would re-decode every visible row from scratch even
	// though a single cursor move typically changes only one row at the
	// edge of the viewport, which measured at ~60ms per render on the
	// sample data — squarely why movement felt slow. Entries are
	// invalidated individually when a row is edited (see startEdit's
	// caller) and the whole cache is dropped if it grows past
	// maxRowCacheEntries, as a simple bound against unbounded memory use
	// while scrolling through a huge file.
	rowCache map[int]shownRow

	// noHeader guesses the header of the file once reopened; see OnReopen.
	noHeader func(*csvindex.File) bool

	// row0 is file row 0 as headerFields last read it, from row0.file.
	// The header is asked for on every draw and by the keys that move
	// between columns, and reading it walks over all of its bytes.
	row0 struct {
		file   *csvindex.File
		fields []string
		err    error
	}

	// widthCacheRows/widthCacheWidths memoize columnWidths' data-row
	// contribution (the header's own contribution is cheap enough to
	// always recompute fresh — see View) across renders that show the
	// exact same visible rows. Real-file profiling (gbizinfo, ~100 wide
	// columns) found column-width estimation dominating render time even
	// on a "warm" render where nothing about the visible rows had
	// actually changed: every keystroke re-measured every visible cell's
	// rune width from scratch, whether or not the cursor move even
	// scrolled the viewport. widthCacheRows holds the exact []string
	// slices columnWidths was last computed from; rowsIdentical checks
	// each one by address rather than by content, since preparedRow's own
	// rowCache already guarantees it returns the very same slice
	// unchanged whenever nothing invalidated it (a different scroll
	// position, an edit, or eviction all yield a distinct new slice
	// instead) — so identity alone is a correct, and much cheaper,
	// stand-in for "did anything actually change".
	widthCacheRows   [][]string
	widthCacheWidths []int

	// colWidthSeen is, per column, the widest (maxColWidth-capped) content
	// width any render has measured so far — columnWidths' output is the
	// running max of this and the current sample, so a column can grow when
	// wider content scrolls into view but never shrink back. columnsDrawn's
	// monotonicity argument, applied to widths: without this, every change
	// of which rows are visible re-derived the whole layout from just those
	// rows, so cycling "s" on a ragged file (the CDR export, whose
	// ascending sort parks single-field banner rows at the top) reflowed
	// every column three different ways for the three sort states, forever.
	// With it, a layout change means newly revealed content claimed room,
	// happens at most once per column, and toggling between already-seen
	// views is pixel-stable.
	colWidthSeen []int

	// workbook is non-nil when file came from an .xlsx sheet (see
	// NewWorkbook), nil for a plain CSV. Everywhere else in Model keeps
	// working unmodified either way: a sheet is just another
	// *csvindex.File once xlsxindex has loaded it (see
	// internal/xlsxindex's doc for why representing sheets this way,
	// rather than a second row-source abstraction, was the point).
	workbook *xlsxindex.Workbook
	// sheets is what gt/gT, the tab strip and H's sheet list navigate:
	// the same object as workbook for an xlsx session, nil for a single
	// CSV. Kept apart from workbook so navigation never depends on
	// xlsx-only behavior (formulas, whole-workbook save), and so tests can
	// hand in a source whose sheets are still loading.
	sheets sheetSource
	// files is the same object as sheets when the sheets are separate
	// CSV files (see NewFiles), nil otherwise.
	files      fileSource
	sheetNames []string
	sheetIndex int
	// pendingSheet is the target sheet index of a gt/gT press (or an
	// initial -sheet selection) that landed on a sheet still loading in
	// the background, or -1 if none is pending. Checked on every tickMsg
	// (the same poll already driving the indexing-progress footer — see
	// indexPollInterval) so the switch completes on its own the moment
	// the sheet finishes loading, rather than making the user notice and
	// press gt/gT again themselves.
	pendingSheet int
	// failedSheet is the sheet the last gt or gT couldn't open, or -1, and
	// failedDelta its direction: the next one goes on from there.
	failedSheet, failedDelta int

	// sheetOverlays/sheetDirty hold every sheet's overlay/dirty state
	// except the current one's, which always lives in overlay/dirty
	// directly (mirroring how row/col/viewportTop etc. always describe
	// only the current sheet). applySheet banks the outgoing sheet's
	// state here and restores (or creates fresh) state for the incoming
	// one on every switch, so an edit made on one sheet survives
	// navigating away from it and back. Always allocated (even for a
	// plain CSV, which never touches them beyond an unused entry for
	// sheet 0) so nothing here needs a nil-map special case.
	sheetOverlays map[int]*edits.Overlay
	sheetDirty    map[int]bool

	// saves orders the background saves of each file (see saveOrder).
	saves *saveOrder
	// saved is, per sheet, the overlay the last save that landed wrote:
	// what the file holds. Edits that differ from it are the unsaved ones
	// (see totalUnsavedEdits, undoCell). No entry means nothing saved yet.
	saved map[int]*edits.Overlay
}

// ErrChangedOnDisk is a save refused because the file changed on disk
// since this session opened or last saved it.
var ErrChangedOnDisk = errors.New("changed on disk since it was opened")

// saveOrder checks each save against what its path holds before
// replacing it. A session reads its file as it was opened, so replacing a
// newer one would undo whatever changed it. Saves run one at a time (see
// Model.saveRunning), so these checks never race each other; the mutex is
// for the UI goroutine reading version while a save runs.
type saveOrder struct {
	mu sync.Mutex
	// version is the file a save of this session last put at each path
	// (keyed by saveKey). gen counts those landings.
	version map[string]landedVersion
	gen     int

	// running counts the saves under way, for close; closed refuses
	// new ones once close ran. runMu guards both.
	runMu   sync.Mutex
	running sync.WaitGroup
	closed  bool
	// landed is, per buffer, the edits its own file holds since the last
	// save there, for KeepUnsaved: the result of a save that ended as the
	// session did is never handled. runMu guards it.
	landed map[int]*edits.Overlay
}

// forget drops landed before the next save starts: what an older one left
// there may be gone, and the result of each but the last was handled.
func (o *saveOrder) forget() {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	o.landed = nil
}

// holds records saved as what the buffers' own files hold now.
func (o *saveOrder) holds(saved map[int]*edits.Overlay) {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.landed == nil {
		o.landed = map[int]*edits.Overlay{}
	}
	maps.Copy(o.landed, saved)
}

// errSessionEnding refuses a save that starts once the session is
// closing: Bubble Tea ended without waiting for its Cmd.
var errSessionEnding = errors.New("csvless is ending")

// begin reports whether a save may start, and counts it if so: the
// caller must call end when it is done. It may not once close ran.
func (o *saveOrder) begin() bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.closed {
		return false
	}
	o.running.Add(1)
	return true
}

func (o *saveOrder) end() { o.running.Done() }

// close refuses saves from now on and waits for the ones under way, as
// crush waits for its in-flight work once its context ends: a save cut
// off would leave its temp file, and an xlsx save the workbook it opened
// (excelize's own temp files), and the files a save reads are closed
// once Close returns.
func (o *saveOrder) close() {
	o.runMu.Lock()
	o.closed = true
	o.runMu.Unlock()
	o.running.Wait()
}

// landedVersion is a file a save of this session put at a path: the file,
// which buffer it was written from (owner), and the landing's gen.
type landedVersion struct {
	info  os.FileInfo
	owner int
	gen   int
}

// foundVersion is what is, or was, at a path, a file or none: what a
// refused save found there (a conflict shown to the user), or what the
// save prompt found. A save given it as its permit may replace exactly
// that (see replace). gen is saveOrder.gen when it was taken.
type foundVersion struct {
	info os.FileInfo // nil: no file there
	gen  int
	// readOnly is a file a save was refused for having no write
	// permission (ErrReadOnly).
	readOnly bool
	// linked is a file a save was refused for having other hard links
	// (ErrHardLinked).
	linked bool
	// target is the file a save would replace (see linkTarget): a yes to
	// v covers that file only, not one a symlink leads to by the time the
	// save runs, even if it is as missing as the one asked about.
	target string
	// changed is a refusal because the path no longer holds what the
	// session expected (ErrChangedOnDisk). It is said alongside readOnly
	// and linked, which would otherwise be all the question says.
	changed bool
}

// sameAs reports whether v and w are the same version of a path (or
// both no file).
func (v *foundVersion) sameAs(w *foundVersion) bool {
	if v.info == nil || w.info == nil {
		return v.info == nil && w.info == nil
	}
	return sameVersion(v.info, w.info)
}

// needsYes reports whether a save to v is refused until the user says
// to overwrite it (see allowOverwrite).
func (v *foundVersion) needsYes() bool {
	return v.readOnly || v.linked
}

// allowance is what the user has said a save to a path may overwrite
// (see Model.writeReadOnly, Model.writeLinked).
type allowance struct{ readOnly, linked bool }

// newFoundVersion is a foundVersion for cur, the file at path (nil: none).
// A reason allowed is left out: it no longer stops a save, and naming it
// in a refusal or a question would say otherwise.
func newFoundVersion(gen int, path string, cur os.FileInfo, allowed allowance) *foundVersion {
	v := &foundVersion{gen: gen}
	if cur != nil {
		// Pin cur's identity now (see replace): on Windows it would
		// otherwise be read from the path later, from whatever file has
		// replaced this one by then.
		os.SameFile(cur, cur)
		v.info = cur
		if cur.Mode().IsRegular() {
			v.readOnly = !allowed.readOnly && readOnly(path, cur)
			v.linked = !allowed.linked && hardLinked(path, cur)
		}
	}
	return v
}

// matches reports whether cur (statErr from stat'ing the path) is still
// the version found.
func (v *foundVersion) matches(cur os.FileInfo, statErr error) bool {
	if v.info == nil {
		return errors.Is(statErr, fs.ErrNotExist)
	}
	return statErr == nil && sameVersion(v.info, cur)
}

func newSaveOrder() *saveOrder {
	return &saveOrder{version: make(map[string]landedVersion)}
}

// sameVersion reports whether a and b are the same file, unchanged: a
// write in place keeps the file but changes its size or modification
// time, and a save from another program puts a different file there.
// A write that keeps both the size and the modification time slips by.
func sameVersion(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// saveKey is the path saves to it are checked and tracked under: one
// file reached by two spellings ("out.csv", "./out.csv", a symlink to
// it) is one key. A symlink is resolved to the path a save writes (see
// linkTarget), and the directory part through its symlinks before
// anything is cleaned away: "link/../out.csv" is in link's target's
// parent, not next to link, and cleaning first would say otherwise.
func saveKey(path string) string {
	if target, err := linkTarget(path); err == nil {
		path = target
	}
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if abs, err := filepath.Abs(real); err == nil {
			return filepath.Join(abs, base)
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// found is what is at path now (see foundVersion), less what allowed
// covers.
func (o *saveOrder) found(path string, allowed allowance) *foundVersion {
	o.mu.Lock()
	defer o.mu.Unlock()
	// Read-only and hard-linked are noted so the question says so, and
	// its yes covers them (see allowOverwrite).
	info, err := os.Stat(path)
	if err != nil {
		info = nil
	}
	v := newFoundVersion(o.gen, path, info, allowed)
	if target, err := linkTarget(path); err == nil {
		v.target = target
	}
	return v
}

// holdsOwnSave reports whether path still holds the file a save of this
// session last put there, from whichever buffer.
func (o *saveOrder) holdsOwnSave(path string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	last, saved := o.version[saveKey(path)]
	cur, err := os.Stat(path)
	return saved && err == nil && sameVersion(last.info, cur)
}

// landedSince reports whether path holds a save of this session that
// landed after gen: one whose result may not have been handled yet.
func (o *saveOrder) landedSince(path string, gen int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	last, saved := o.version[saveKey(path)]
	cur, err := os.Stat(path)
	return saved && last.gen > gen && err == nil && sameVersion(last.info, cur)
}

// saveJob is what replace needs to know about a save besides its files.
type saveJob struct {
	// key is the path resolved when the save was asked for (see
	// saveRequest.key): records about the path are looked up under it
	// even if a directory symlink on the path has been pointed elsewhere
	// since, in which case the path no longer holds what they describe.
	key string
	// owner names the buffer the save writes from: the sheet's index, or
	// -1 for a whole workbook. A file put at a path from one buffer isn't
	// one another buffer may take as its own last save: in a session with
	// several files, a copy of one saved over another would otherwise be
	// replaced by that other file's next autosave, from its own stale
	// contents.
	owner int
	// opened is the file as the owner opened it, when the save's path is
	// that file: what the path must hold until this session first saves
	// there, and a baseline of the owner's own after that too.
	opened os.FileInfo
	// permit, from an explicit overwrite or the save prompt, is the one
	// version the path may hold instead.
	permit *foundVersion
	// writeReadOnly lets the save replace a read-only file (see
	// Model.writeReadOnly).
	writeReadOnly bool
	// writeLinked lets the save replace a hard-linked file (see
	// Model.writeLinked).
	writeLinked bool
	// requested is the path the save was asked for, before its symlinks
	// were resolved: it must still lead to the file replaced.
	requested string
	// detach has this session's own Files let go of the file given (see
	// csvindex.File.Detach). nil when they map none.
	detach func(of os.FileInfo) error
}

// changedOnDisk refuses a save to path, which holds cur (nil: nothing)
// instead of what job expected.
func (o *saveOrder) changedOnDisk(path string, cur os.FileInfo, job saveJob) (*foundVersion, error) {
	found := newFoundVersion(o.gen, path, cur, job.allowed(false))
	found.target = path
	found.changed = true
	return found, &fs.PathError{Op: "save", Path: path, Err: ErrChangedOnDisk}
}

// allowed is what job may overwrite: what the session allows, and, when
// the path holds what its permit names, what the user said yes to then.
func (job saveJob) allowed(permitted bool) allowance {
	a := allowance{readOnly: job.writeReadOnly, linked: job.writeLinked}
	if permitted {
		a.readOnly = a.readOnly || job.permit.readOnly
		a.linked = a.linked || job.permit.linked
	}
	return a
}

// replace renames tmp, the finished temp file of a save, over path if
// path holds what job expects (see saveJob); otherwise the save is
// refused with ErrChangedOnDisk and found is what was there instead. A
// read-only file is refused too, with ErrReadOnly, and a hard-linked one
// with ErrHardLinked, unless the user said to overwrite it (see saveJob).
// path is where the save writes, its symlinks already resolved (see
// linkTarget). tmp is given the file's owner, mode and extended attributes
// first, and synced: without the sync, a crash after the rename can leave
// an empty file where the old one was. warn is what could not be kept
// though the save landed, and landed is the saveKey of the file
// replaced, taken right after the rename (see saveResultMsg.written). tmp is closed when replace
// returns; the caller removes it on an error.
func (o *saveOrder) replace(tmp *os.File, path string, job saveJob) (found *foundVersion, warn error, landed string, err error) {
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
	}()
	o.mu.Lock()
	defer o.mu.Unlock()
	key := job.key
	cur, statErr := os.Stat(path)
	last, saved := o.version[key]
	ownLast := saved && last.owner == job.owner && statErr == nil && sameVersion(last.info, cur)
	openedHere := job.opened != nil && statErr == nil && sameVersion(job.opened, cur)
	ok := true
	permitted := false
	switch {
	case job.permit != nil:
		// What the permit names, or a save of this buffer's that has
		// replaced it since (an overwrite asked for twice).
		permitted = job.permit.matches(cur, statErr) && (job.permit.target == "" || saveKey(job.permit.target) == saveKey(path))
		ok = permitted || (ownLast && last.gen > job.permit.gen)
	case saved:
		// Or the file this buffer opened: a file first opened after
		// another buffer's copy was saved over it holds that copy.
		ok = ownLast || openedHere
	case job.opened != nil:
		ok = openedHere
	}
	if !ok {
		// A yes to overwriting the change is one to overwriting a
		// read-only or hard-linked file there too (see recordYes).
		if statErr != nil {
			cur = nil
		}
		found, err := o.changedOnDisk(path, cur, job)
		return found, nil, "", err
	}
	if statErr != nil {
		cur = nil
	}
	allowed := job.allowed(permitted)
	// Renaming over a FIFO, a device or a directory would put a regular
	// file in its place (or fail oddly); refuse instead. Stat follows a
	// symlink, so one pointing at a FIFO is refused too. Checking and then
	// renaming leaves a window in which path can be swapped for a FIFO;
	// only someone who can write to the directory can do that, and they
	// could remove or replace the FIFO themselves anyway.
	if statErr == nil && !cur.Mode().IsRegular() {
		return nil, nil, "", &fs.PathError{Op: "save", Path: path, Err: csvindex.NotRegular(cur.Mode())}
	}
	if statErr == nil {
		found := newFoundVersion(o.gen, path, cur, allowed)
		found.target = path
		switch {
		case found.readOnly:
			return found, nil, "", &fs.PathError{Op: "save", Path: path, Err: ErrReadOnly}
		case found.linked:
			return found, nil, "", &fs.PathError{Op: "save", Path: path, Err: ErrHardLinked}
		}
		if warn, err = copyMetadata(tmp, path, cur); err != nil {
			return nil, nil, "", err
		}
	}
	if err := syncFile(tmp); err != nil {
		return nil, nil, "", err
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return nil, nil, "", err
	}
	var written os.FileInfo
	var waited, wait time.Duration
	for {
		if found, err := o.recheck(path, cur, job, allowed); err != nil {
			return found, nil, "", err
		}
		if waited > 0 {
			// Someone may have been shut out of the file meanwhile.
			if err := copyACL(tmp.Name(), path); err != nil {
				return nil, nil, "", err
			}
		}
		var err error
		written, err = rename(tmp.Name(), path, cur)
		if err == nil {
			break
		}
		if !busy(err) || cur == nil || waited >= busyWait {
			return nil, nil, "", err
		}
		// The file is open somewhere. If it is in this session, that ends
		// now; another program's hold ends by itself, or not, so keep
		// trying for a while, as cmd/go does (robustio). Not with the lock
		// held, which the screen needs.
		o.mu.Unlock()
		err = nil
		if job.detach != nil && !replacesMapped(path) {
			err = job.detach(cur)
		}
		if err == nil {
			wait += time.Millisecond + rand.N(wait+time.Millisecond)
			time.Sleep(wait)
			waited += wait
		}
		o.mu.Lock()
		if err != nil {
			return nil, nil, "", err
		}
	}
	o.gen++
	// Under the file written, which a link may lead to though it led
	// elsewhere when the save was asked for (see saveResultMsg.written).
	landed = saveKey(path)
	o.version[landed] = landedVersion{info: written, owner: job.owner, gen: o.gen}
	// The rename itself reaches the disk only with its directory.
	if err := syncDir(dirOf(path)); err != nil {
		warn = errors.Join(warn, fmt.Errorf("syncing the directory: %w", err))
	}
	return nil, warn, landed, nil
}

// busyWait is for how long a save goes on trying to replace a file another
// program has open.
const busyWait = 2 * time.Second

// rename puts the file tmp at path, which holds cur (nil: nothing), and
// returns it as it is there, to tell it from another program's later.
func rename(tmp, path string, cur os.FileInfo) (written os.FileInfo, err error) {
	written, err = os.Stat(tmp)
	if err != nil {
		return nil, err
	}
	// On Windows SameFile reads a file's identity from its path the
	// first time it's asked; tmp's path is gone once it's renamed.
	os.SameFile(written, written)
	restore := func() {}
	if cur != nil {
		if restore, err = makeReplaceable(path, cur); err != nil {
			return nil, err
		}
	}
	renamed := follow(tmp, written)
	err = renameFile(tmp, path)
	written = renamed()
	if err != nil {
		restore()
		return nil, err
	}
	return written, nil
}

// recheck refuses a save, right before its rename, if path no longer holds
// cur (nil: nothing), or holds it with a link or without its write
// permission. The sync, and a wait for a busy file, can take a while:
// another program may have linked the file or pointed the symlink
// elsewhere meanwhile. A change between this check and the rename still
// slips through, as for the FIFO check in replace.
func (o *saveOrder) recheck(path string, cur os.FileInfo, job saveJob, allowed allowance) (*foundVersion, error) {
	target, err := linkTarget(job.requested)
	if err != nil {
		return nil, err
	}
	if target != path {
		again, statErr := os.Stat(target)
		if statErr != nil {
			again = nil
		}
		found, err := o.changedOnDisk(target, again, job)
		return found, err
	}
	again, againErr := os.Stat(path)
	switch {
	case (cur == nil) != (againErr != nil) || (cur != nil && !sameVersion(cur, again)):
		if againErr != nil {
			again = nil
		}
		found, err := o.changedOnDisk(path, again, job)
		return found, err
	case againErr == nil && !allowed.linked && hardLinked(path, again):
		found := newFoundVersion(o.gen, path, again, allowed)
		found.target = path
		return found, &fs.PathError{Op: "save", Path: path, Err: ErrHardLinked}
	case againErr == nil && !allowed.readOnly && readOnly(path, again):
		found := newFoundVersion(o.gen, path, again, allowed)
		found.target = path
		return found, &fs.PathError{Op: "save", Path: path, Err: ErrReadOnly}
	}
	return nil, nil
}

// maxRowCacheEntries bounds rowCache's size. It's not a true LRU — the
// cache is simply cleared once it's exceeded — but that's enough to stop
// memory from growing without limit while remaining generous for ordinary
// scrolling.
const maxRowCacheEntries = 20000

// New creates a Model over an already-opened file. savePath is where "w"
// saves to by default; pass "" if there's no sensible default. colorColumns
// turns on qsv-lens-style alternating per-column color. border draws
// box-drawing borders around the grid (see renderRow/gridWidth). noHeader
// treats file row 0 as ordinary data instead of a pinned header (see
// headerFields). caseInsensitive makes "/" search (and n/N) fold case for
// the whole session (-i).
func New(filename, savePath string, file *csvindex.File, colorColumns, border, noHeader, caseInsensitive bool) *Model {
	headerRows := 1
	if noHeader {
		headerRows = 0
	}
	return &Model{
		file:            file,
		keys:            keymap.Vi(),
		overlay:         edits.New(),
		filename:        filename,
		savePath:        savePath,
		colorColumns:    colorColumns,
		border:          border,
		headerRows:      headerRows,
		caseInsensitive: caseInsensitive,
		maxOrderRows:    maxOrderRows,
		freeMemory:      memory.Available,
		profileRoom:     maxProfileRoom,
		sortCol:         -1,
		sumCol:          -1,
		input:           newInput(),
		rowCache:        make(map[int]shownRow),
		pendingSheet:    -1,
		failedSheet:     -1,
		sheetOverlays:   make(map[int]*edits.Overlay),
		sheetDirty:      make(map[int]bool),
		saves:           newSaveOrder(),
		saved:           make(map[int]*edits.Overlay),
		savedPaths:      make(map[string]bool),
		conflicts:       make(map[string]bool),
		writeReadOnly:   make(map[string]bool),
		writeLinked:     make(map[string]bool),
		mustSave:        make(map[int]bool),
		refused:         make(map[string]*foundVersion),
		failed:          make(map[string]string),
		openWith:        make(map[string]string),
		autosaveDue:     make(map[int]bool),
		cutWatched:      make(map[*csvindex.File]bool),
		cutAnswered:     make(map[*csvindex.File]bool),
		cuts:            make(chan struct{}, 1),
	}
}

// NewWorkbook creates a Model over an already-opened xlsx workbook (see
// xlsxindex.Open). filename/colorColumns/border/noHeader/caseInsensitive
// mean the same as in New. filename also doubles as the default save path: unlike a
// sheet-as-CSV save, which only ever covers the one sheet on screen and so
// has no single obvious destination, "w" now rewrites the whole workbook
// (see startSave/startSaveWorkbook) — the same file it was opened from is
// the obvious place to write that back to, exactly as for a plain CSV.
//
// initialIndex selects which sheet to start on. Sheet 0 is guaranteed
// already loaded by the time xlsxindex.Open returns (see its doc), so the
// model always starts there first; if initialIndex is a different sheet
// that isn't ready yet, the switch is deferred via the exact same
// pendingSheet mechanism gt/gT uses (see switchSheet), completing on its
// own once that sheet finishes loading in the background.
func NewWorkbook(filename string, wb *xlsxindex.Workbook, initialIndex int, colorColumns, border, noHeader, caseInsensitive bool) *Model {
	first, _, _ := wb.Sheet(0)
	m := New(filename, filename, first, colorColumns, border, noHeader, caseInsensitive)
	m.workbook = wb
	m.sheets = wb
	m.sheetNames = wb.Names()

	if initialIndex == 0 {
		return m
	}
	if file, ready, err := wb.Sheet(initialIndex); ready {
		m.applySheet(initialIndex, file, err)
	} else {
		m.pendingSheet = initialIndex
	}
	return m
}

// sheetKind names what gt/gT moves between, for messages on screen.
func (m *Model) sheetKind() string {
	if m.files != nil {
		return "file"
	}
	return "sheet"
}

// NewFiles creates a Model over several CSV files opened together (see
// fileset.Open), shown as sheets so gt/gT and :n/:p move between them.
// Each file keeps its own name in the footer, its own save path (so
// autosave and "w" write the file on screen) and its own header
// detection. colorColumns/border/caseInsensitive mean the same as in New.
func NewFiles(set *fileset.Set, colorColumns, border, caseInsensitive bool) *Model {
	first, _, _ := set.Sheet(0)
	m := New(set.Path(0), set.Path(0), first, colorColumns, border, set.NoHeader(0), caseInsensitive)
	m.sheets = set
	m.files = set
	m.sheetNames = set.Names()
	return m
}

// newInput builds a fresh textinput.Model with its built-in "virtual"
// cursor (an inline reverse-video character baked into View()'s returned
// string) turned off. Instead, View() reports the real terminal cursor
// position via the returned tea.View's Cursor field (see input.Cursor()),
// which bubbletea then positions with a real cursor-movement escape
// sequence — unlike the virtual cursor, this is where a terminal's own
// IME composition overlay actually anchors, which the virtual cursor
// approach got wrong under at least one real terminal (see View's doc).
func newInput() textinput.Model {
	input := textinput.New()
	input.SetVirtualCursor(false)
	return input
}

// shownRow is a data row as View draws it: its fields, ready to display,
// and whether the row with its edits isn't valid CSV (see
// csvindex.ErrMalformed and staysMalformed).
type shownRow struct {
	fields    []string
	malformed bool
}

// preparedRow returns data row dr's fields, ready to display: overlay edits
// applied and bounded/sanitized via prepareRow. Results are cached per data
// row index since decoding walks over that row's raw content, which can be
// huge; see the rowCache field doc for why this matters.
func (m *Model) preparedRow(dr int) (shownRow, error) {
	m.syncRowCache()
	if cached, ok := m.rowCache[dr]; ok {
		return cached, nil
	}
	fields, err := rowStart(m.file, dr+m.headerRows, cellStart)
	if !shown(err) {
		return shownRow{}, err
	}
	fields = m.applyOverlay(dr, fields)
	prepareRow(fields)

	if len(m.rowCache) >= maxRowCacheEntries {
		m.rowCache = make(map[int]shownRow)
	}
	row := shownRow{fields: fields, malformed: m.staysMalformed(dr, err)}
	m.rowCache[dr] = row
	return row, nil
}

// staysMalformed reports whether data row dr, read with err, is still
// not valid CSV with its edits: whether a malformed cell is left that
// isn't edited. A save writes an edited cell as valid CSV, and the grid
// shows the row as it will be saved.
func (m *Model) staysMalformed(dr int, err error) bool {
	var malformed *csvindex.MalformedError
	if !errors.As(err, &malformed) {
		return false
	}
	for _, col := range malformed.Cols {
		if _, edited := m.overlay.Get(dr, col); !edited {
			return true
		}
	}
	return false
}

// shown reports whether a row whose read failed with err is shown: it was
// read, or it isn't valid CSV and comes with its fields as written.
func shown(err error) bool {
	return err == nil || errors.Is(err, csvindex.ErrMalformed)
}

// invalidateRow drops dr from rowCache so the next preparedRow call
// re-decodes and re-applies overlay edits for it. Must be called whenever
// overlay.Set touches dr.
func (m *Model) invalidateRow(dr int) {
	delete(m.rowCache, dr)
}

// applyOverlay overlays data row dr's unsaved edits onto fields, in place —
// preparedRow's counterpart to cellValue's own overlay resolution,
// running every edited field through previewOverlayValue instead of
// Overlay.Apply's plain substitution, so a pending xlsx formula edit
// renders as its live computed result in the grid too, not just via
// cellValue's other callers (copy, "V", re-editing). This is the actual
// row-decoding path every visible row goes through, so a fix that only
// touched cellValue left the grid itself still showing raw "=..." text —
// a real report caught exactly that gap.
func (m *Model) applyOverlay(dr int, fields []string) []string {
	computed, overlay := m.computed[m.sheetIndex], m.shownEdits()
	w := overlay.Width(dr)
	if computed != nil {
		w = max(w, computed.Width(dr))
	}
	if w > len(fields) {
		fields = append(fields, make([]string, w-len(fields))...)
	}
	if computed != nil && computed.HasRow(dr) || overlay.HasRow(dr) {
		for col := range fields {
			if v, ok := overlay.Get(dr, col); ok {
				fields[col] = m.previewOverlayValue(dr, col, v)
			} else if v, ok := m.computedValue(dr, col); ok {
				fields[col] = v
			}
		}
	}
	return fields
}

type tickMsg time.Time

func pollIndex() tea.Cmd {
	return tea.Tick(indexPollInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m *Model) Init() tea.Cmd {
	m.polling = true
	m.noticeCut()
	return tea.Batch(pollIndex(), m.waitCutShort())
}

// keySeqTimeout bounds how long handleKey waits, once a buffered key
// sequence is also a complete action on its own (currently only bare "g" —
// see keymap.Map.Lookup's doc), for a continuing keypress before firing
// that action anyway. Mirrors vim's timeoutlen: without it, "g" alone
// (less's "jump to first line") would either never fire while waiting
// forever for a "g"/"t"/"T" that isn't coming, or fire immediately and
// break "gg"/"gt"/"gT". Not applied at all while a multi-sheet workbook's
// full tab strip is showing (see handleKey's prefix case) — there, "g"
// waits indefinitely instead, the same as every other buffered prefix.
const keySeqTimeout = 400 * time.Millisecond

// keySeqTimeoutMsg reports that keySeqTimeout has elapsed since gen's
// pending sequence was buffered. gen lets a stale timer (armed for an
// earlier pending value that's since been superseded by more keypresses)
// recognize that and no-op — see pendingGen's doc.
type keySeqTimeoutMsg struct{ gen int }

// armPendingTimeout starts the countdown for whatever handleKey just
// buffered into m.pending, tagged with the current pendingGen so a later,
// unrelated keypress can invalidate it.
func (m *Model) armPendingTimeout() tea.Cmd {
	gen := m.pendingGen
	return tea.Tick(keySeqTimeout, func(time.Time) tea.Msg {
		return keySeqTimeoutMsg{gen: gen}
	})
}

// rowOrder is the composed display-position -> data-row-index mapping used
// everywhere something needs to walk "what's currently visible", in the
// same order dataRow does: filter narrows the universe of rows (nil =
// every data row, in original file order); sort permutes within whatever
// that universe is (nil = original order within it). The two are composed
// lazily on every lookup, rather than baked into one combined []uint32 that
// would need rebuilding whenever either half changes — so the common (no
// filter, no sort) case stays exactly what it was before either feature
// existed: two nil checks, no allocation, regardless of file size.
//
// A new filter always replaces filter and clears sort (see startFilterScan
// and its Update case): a sort permutation computed over the old universe
// has indices that no longer mean anything against the new, narrower one.
// Re-press 's' to sort within the new filtered set.
type rowOrder struct {
	filter []uint32 // nil = identity over [0,fullN); else filter[i] = data row index of the i'th surviving row, in ascending file order
	sort   []uint32 // nil = identity over [0,len(universe)); else a permutation of indices into that universe (sortview.Compute's output)
}

// maxOrderRows is how many data rows a rowOrder can number, as many as
// Polars allows by default. Sorting and filtering more are refused (#63).
const maxOrderRows = math.MaxUint32 + 1

// len is the number of rows in the current universe: every data row if no
// filter is active, or however many survived it.
func (o rowOrder) len(fullN int) int {
	if o.filter != nil {
		return len(o.filter)
	}
	return fullN
}

// at resolves display position pos to a data-row index, composing sort
// (which permutes positions within the current universe) with filter
// (which maps a universe position to the real underlying row it came
// from).
func (o rowOrder) at(pos int) int {
	if o.sort != nil {
		pos = int(o.sort[pos])
	}
	if o.filter != nil {
		return int(o.filter[pos])
	}
	return pos
}

func (m *Model) dataRowCount() int {
	n := max(m.file.RowCount()-m.headerRows, 0)
	return m.order.len(n)
}

func (m *Model) visibleDataRows() int {
	return max(m.gridRows()-(m.footerLines()-footerRows), 1)
}

// gridRows is how many data rows the grid has with a one-line footer:
// the viewport viewportTop is kept for. A save question's second line
// takes one of them only as drawn (see View), so keys that open or close
// it don't scroll the grid for good.
func (m *Model) gridRows() int {
	return max(m.height-headerLine-footerRows-m.borderLines(), 1)
}

// footerLines is how many lines the footer takes: footerRows, and one
// more while a save question is open, when the grid can spare a row. Its reason and file go on a line of
// their own, so that at 80 columns the file the answer would replace isn't
// cut off by the keys before it (#78). The height changes only on a key
// press that opens or closes the question, never on an async result, and
// View keeps the cursor's row on screen for that row fewer (see View).
func (m *Model) footerLines() int {
	if (m.mode == modeConfirmConflict || m.mode == modeConfirmOverwrite || m.mode == modeConfirmReopen) && m.gridRows() > 1 {
		return footerRows + 1
	}
	return footerRows
}

// bordered reports whether the grid has -border's lines: they are left out
// of a screen with no room between its two sides for even one cell, or
// for its own three beside the header, a row and the footer.
func (m *Model) bordered() bool {
	return m.border && m.width > 2 && m.height >= borderRows+headerLine+1+footerRows
}

// borderLines is how many extra screen lines -border spends on box-drawing
// lines that aren't the header or a data row: the top border, the
// header/data divider, and the bottom border. 0 when -border is off, so
// visibleDataRows and the rest of View() don't need their own on/off
// branch just to skip this budget.
func (m *Model) borderLines() int {
	if !m.bordered() {
		return 0
	}
	return borderRows
}

// gridWidth is the display-cell budget left for column content plus
// inter-column separators, after -border's own leading and trailing "│"
// (2 cells neither renderRow's plain-space layout nor the width-fitting
// helpers in scroll.go otherwise know to leave room for). Every caller
// that picks how many columns fit or how wide to allocate them uses this
// instead of m.width directly so a border never gets pushed off the right
// edge of the terminal.
func (m *Model) gridWidth() int {
	if !m.bordered() {
		return m.width
	}
	return m.width - 2
}

// dataRow maps a display position (what the cursor and viewport track) to
// the underlying data row index (0-based, excluding the header), applying
// any active filter/sort (see rowOrder).
// refuseWithoutDataRow says why and reports true when the grid has no data
// row for the cursor to be on: a file of a header alone, or a filter that
// matches nothing. A cell operation must stop then. dataRow(0) would hand
// it a row that isn't on screen: past the file's end, where an edit was
// dropped by the save that reported it saved, or under a filter the
// file's first row. An error, so S's profile line shows it too.
func (m *Model) refuseWithoutDataRow() bool {
	why := m.noDataRowReason()
	if why == "" {
		return false
	}
	m.setStatus(statusError, "%s", why)
	return true
}

// The reasons refuseWithoutDataRow gives.
const (
	noRowsMatch   = "no rows match the filter"
	noDataRowsYet = "no data rows yet"
	noDataRows    = "no data rows"
)

// noDataRowReason says why the grid has no data row, or "" when it has one.
func (m *Model) noDataRowReason() string {
	return noDataRowReasonFor(m.dataRowCount(), m.order.filter != nil, m.file.Indexed(), m.file.IndexErr())
}

// noDataRowReasonFor is noDataRowReason over its inputs: rows shown,
// whether a filter is on, and the file's indexing state. Indexing that
// failed stays unfinished, but no row is coming: that is not "yet".
func noDataRowReasonFor(rows int, filtered, indexed bool, indexErr error) string {
	switch {
	case rows > 0:
		return ""
	case filtered:
		return noRowsMatch
	case !indexed && indexErr == nil:
		return noDataRowsYet
	default:
		return noDataRows
	}
}

// dropStaleRefusal clears a refusal on screen whose reason no longer
// holds: rows arrived, loading ended, or the filter changed.
func (m *Model) dropStaleRefusal() {
	if why := m.noDataRowReason(); m.statusMsg != why {
		for _, r := range []string{noRowsMatch, noDataRowsYet, noDataRows} {
			m.endBusyNotice(r)
		}
	}
}

// leaveEmptyExpandedView closes V once the grid has no row left: it shows
// the cursor's cell, and it would show one the grid doesn't have. The
// refusal says why, unless an error is already on screen (a save that
// failed meanwhile): that one stays, as it can't be seen again.
func (m *Model) leaveEmptyExpandedView() {
	why := m.noDataRowReason()
	if m.mode != modeExpandedCell || why == "" {
		return
	}
	m.mode = modeNormal
	if m.statusKind == statusError && m.statusMsg != "" {
		return
	}
	m.setStatus(statusError, "%s", why)
}

func (m *Model) dataRow(displayPos int) int {
	n := m.dataRowCount()
	if displayPos < 0 || displayPos >= n {
		return displayPos
	}
	return m.order.at(displayPos)
}

// anyDirty reports whether the current sheet, or any other sheet whose
// edits are sitting banked in sheetDirty (see applySheet), has an unsaved
// edit. Plain quit-confirm dirty checks on the current sheet's m.dirty
// alone would miss edits left behind on a sheet the user switched away
// from without saving — this is what makes "q" catch that case too, the
// same silent-data-loss guard the single-sheet dirty flag already exists
// for (see dirty's doc), just extended across every sheet a workbook might
// have. A no-op reduction to just m.dirty for a plain CSV, since
// sheetDirty only ever gains entries via applySheet, which a plain CSV
// (workbook == nil) never calls.
func (m *Model) anyDirty() bool {
	if m.dirty {
		return true
	}
	for _, d := range m.sheetDirty {
		if d {
			return true
		}
	}
	return false
}

// totalUnsavedEdits sums unsaved edits across every sheet — the current
// one (m.overlay) plus any banked in sheetOverlays from switching away
// (see applySheet) — for the quit confirmation's count (see anyDirty's
// doc for why a single sheet's count alone would be misleading). Reduces
// to plain m.overlay.Len() for a plain CSV, which never populates
// sheetOverlays.
func (m *Model) totalUnsavedEdits() int {
	n := m.overlay.Changes(m.saved[m.sheetIndex])
	for i, ov := range m.sheetOverlays {
		if i == m.sheetIndex {
			continue // the current sheet's overlay, counted above
		}
		n += ov.Changes(m.saved[i])
	}
	return n
}

// switchSheet moves steps sheets on (delta 1, for gt) or back (delta -1,
// for gT), wrapping around and passing over hidden ones (see
// nextVisibleSheet). Only the sheet it ends on is loaded (see loadSheet);
// ending where it started changes nothing.
func (m *Model) switchSheet(delta, steps int) {
	if m.sheets == nil {
		m.setStatus(statusNeutral, "not a multi-sheet file")
		return
	}
	n := len(m.sheetNames)
	if n <= 1 {
		m.setStatus(statusNeutral, "only one sheet")
		return
	}
	// The first step is taken alone: it may leave a hidden sheet, which
	// none of the others comes back to. They go around the visible ones,
	// or all of them if none is, and whole times around are left out: a
	// count can be trillions.
	around := 0
	for i := range n {
		if m.sheets.Visible(i) {
			around++
		}
	}
	if around == 0 {
		around = n
	}
	from := m.sheetIndex
	if m.failedSheet >= 0 && delta == m.failedDelta {
		from = m.failedSheet // what can't be opened is not in the way
	}
	target := nextVisibleSheet(m.sheets, from, delta, n)
	for range (steps - 1) % around {
		target = nextVisibleSheet(m.sheets, target, delta, n)
	}
	m.failedSheet, m.failedDelta = -1, delta
	if target == m.sheetIndex {
		m.pendingSheet = -1
		return
	}
	m.loadSheet(target)
}

// switchToSheet jumps directly to the n-th (1-based) VISIBLE sheet — the
// same numbering footerSheetTabs shows once "g" is pending, and vim's own
// {count}gt semantics repurposed for xlsx sheets (unlike {count}gT, which
// stays relative — see handleKey's NextSheet/PrevSheet dispatch, and real
// vim's own gT/gt asymmetry). Out-of-range n clamps into [1, len(visible)]
// rather than erroring, matching <n>G's own clamp-not-error convention for
// an out-of-bounds row count. Counts only visible sheets, matching what the
// tab strip itself numbers (see visibleSheetsForTabs) — a hidden sheet has
// no number in the strip for a count to name.
func (m *Model) switchToSheet(n int) {
	if m.sheets == nil {
		m.setStatus(statusNeutral, "not a multi-sheet file")
		return
	}
	if len(m.sheetNames) <= 1 {
		m.setStatus(statusNeutral, "only one sheet")
		return
	}
	_, visIndices, _ := visibleSheetsForTabs(m.sheets, m.sheetNames, m.sheetIndex)
	m.failedSheet, m.failedDelta = -1, 0
	m.loadSheet(visIndices[clamp(n, 1, len(visIndices))-1])
}

// sheetJumpDigit buffers one digit of a "type a sheet number, jump the
// moment it can no longer extend to a longer valid one" gesture, shared by
// the "g"-pending tab strip and "H"'s sheet list (both let a multi-sheet
// workbook's numbers be typed directly, on request — neither previously
// let you jump without an explicit trailing "t"/"T", and "H" didn't accept
// digit input at all). Reports whether the jump actually fired this
// keystroke — the caller should then close whatever was showing the
// number (the tab strip dismisses on its own next render once "g" clears;
// "H" needs an explicit mode change) — or whether it's still just
// buffering, waiting for a digit that might follow.
//
// "Could no longer extend" is checked as n*10 > total: appending any next
// digit (0-9) to the accumulated number would multiply it by at least 10,
// so once that already exceeds the visible sheet count, no further digit
// could still name a valid, longer sheet number and there's nothing to
// gain by waiting. For a workbook with 9 or fewer sheets this fires on the
// very first digit (n*10 is already >9 for any n>=1); a workbook with 10+
// sheets only waits when the digits typed so far could still be a valid
// prefix of a longer number (e.g. "1" when there are 10-19 sheets). n==0
// (a bare "0", or leading zeros) always waits — there's no sheet 0 to jump
// to yet.
func (m *Model) sheetJumpDigit(key string) (fired bool) {
	m.count += key
	n, err := strconv.Atoi(m.count)
	if err != nil {
		return false
	}
	_, visIndices, _ := visibleSheetsForTabs(m.sheets, m.sheetNames, m.sheetIndex)
	if n == 0 || n*10 <= len(visIndices) {
		return false
	}
	m.count = ""
	// Cleared here, not left for the caller: while "g" is pending, this
	// firing already completes the gesture, so a "t"/"T" typed right
	// after (out of habit, or because the reader didn't realize the
	// number alone was enough) must not also complete "gt"/"gT" a second
	// time against whatever m.pending still held — that would silently
	// re-dispatch NextSheet/PrevSheet with an empty count right after the
	// jump this call just made, moving one sheet further than intended.
	m.pending = ""
	m.switchToSheet(n)
	return true
}

// loadSheet is switchSheet/switchToSheet's shared tail. If target is
// already loaded, the switch happens immediately; if it's still loading in
// the background (see xlsxindex.Workbook), target is recorded in
// pendingSheet instead — the tickMsg handler in Update completes it
// automatically once the sheet becomes ready.
func (m *Model) loadSheet(target int) {
	file, ready, err := m.sheets.Sheet(target)
	if !ready {
		m.pendingSheet = target
		return
	}
	m.applySheet(target, file, err)
}

// nextVisibleSheet walks from cur in delta's direction (wrapping mod n),
// skipping sheets Excel itself has hidden (xlsxindex.Workbook.Visible), and
// returns the first visible one it finds — a sheet gt/gT wouldn't have
// shown you in Excel, it shouldn't cycle you onto here either. -sheet can
// still target a hidden sheet directly by name (see resolveSheet in
// cmd/csvless), so once there, cur itself may be hidden; that's fine, this
// only cares about where delta would land next.
//
// If every other sheet is also hidden — Excel's own UI won't let the last
// visible sheet be hidden, but a workbook assembled by something other
// than Excel could still end up this way — visibility is ignored and this
// falls back to the plain single-step wraparound, so gt/gT still does
// something rather than getting stuck with nowhere it's willing to go.
func nextVisibleSheet(wb sheetSource, cur, delta, n int) int {
	target := (cur + delta + n) % n
	for range n {
		if wb.Visible(target) {
			return target
		}
		target = (target + delta + n) % n
	}
	return (cur + delta + n) % n
}

// applySheet switches onto sheet idx's file, banking the outgoing sheet's
// overlay/dirty state into sheetOverlays/sheetDirty and restoring (or
// creating fresh) state for the incoming one, then resets every other
// piece of per-file view state exactly as if a fresh file had just been
// opened: cursor, viewport, sort, filter, sum, and the row/width caches are
// all meaningless carried over to a different sheet's rows and columns.
// err, if non-nil (the sheet failed to load — see xlsxindex.Workbook.Sheet)
// is reported as a status message instead of switching.
func (m *Model) applySheet(idx int, file *csvindex.File, err error) {
	m.pendingSheet = -1
	if err != nil {
		m.setStatus(statusError, "%s %q: %v", m.sheetKind(), m.sheetNames[idx], err)
		m.failedSheet = idx
		return
	}

	m.sheetOverlays[m.sheetIndex] = m.overlay
	m.sheetDirty[m.sheetIndex] = m.dirty

	m.installFile(idx, file)
	if ov, ok := m.sheetOverlays[idx]; ok {
		m.overlay = ov
	} else {
		m.overlay = edits.New()
	}
	m.dirty = m.sheetDirty[idx]
	// The banks hold every sheet except the current one; left in place,
	// this sheet's overlay would be counted twice by totalUnsavedEdits.
	delete(m.sheetOverlays, idx)
	delete(m.sheetDirty, idx)

	m.resetView()
}

// installFile puts file on screen as sheet idx's: with several CSV files,
// its path and header row; and every row or job of the file shown before
// is dropped. The caller sets the overlay and resets the view.
func (m *Model) installFile(idx int, file *csvindex.File) {
	m.sheetIndex = idx
	m.file = file
	if m.files != nil {
		m.filename = m.files.Path(idx)
		m.savePath = m.filename
		m.headerRows = 1
		if m.files.NoHeader(idx) {
			m.headerRows = 0
		}
	}
	m.sheetGen++
	m.rowsChanged()
}

// resetView shows m.file afresh: unsorted, unfiltered, the cursor at the
// top left, nothing of the file shown before cached.
func (m *Model) resetView() {
	m.resetSortAndCursor()
	m.col = 0
	m.viewportLeft = 0
	m.order = rowOrder{}
	m.sumCol = -1
	m.stopJob(sumJob)
	m.filterQuery = ""
	m.filterExtended = false
	m.stopJob(filterJob)
	m.columnsDrawn = 0
	m.colWidthSeen = nil
	m.widthCacheRows = nil
	m.widthCacheWidths = nil
	m.rowCache = make(map[int]shownRow)
	m.row0.file, m.row0.fields, m.row0.err = nil, nil, nil
	m.skippedRows = 0
	m.malformedRows = 0
	m.indexingDone = m.file.Indexed()
	m.indexErrReported = false
	// Again now the old file's filter is gone: resetSortAndCursor saw
	// the new rows through it.
	m.dropStaleRefusal()
	m.leaveEmptyExpandedView()
}

// rowsChanged marks a change of which rows are on screen (see viewGen). Jobs
// still running were started over the old rows; their results will be
// dropped, so nothing is left waiting on them.
func (m *Model) rowsChanged() {
	m.viewGen++
	m.stopRowScans()
}

// reordered goes to the top of the same rows in another order. A search of
// the old order is stopped: where it ends is another cell now, and the next
// match another one.
func (m *Model) reordered() {
	m.row, m.viewportTop = 0, 0
	if m.searching {
		m.stopJob(searchJob)
		m.setStatus(statusNeutral, "search stopped: the order of the rows changed")
	}
}

// stopRowScans stops the scans over the rows shown.
func (m *Model) stopRowScans() {
	m.stopJob(sortJob)
	m.stopJob(searchJob)
	m.stopJob(sumJob)
}

// resetSortAndCursor invalidates any active sort and returns the cursor
// and viewport to the top. Every change of universe funnels through this:
// a sort permutation's indices were computed over the universe that
// existed when 's' was pressed, so a new filter (or its removal, or a
// sheet switch) makes them meaningless — and the cursor's display
// position is equally universe-relative, so it goes back to the top
// rather than landing on an arbitrary different row. Re-press 's' to
// sort within the new universe.
func (m *Model) resetSortAndCursor() {
	m.order.sort = nil
	m.sortCol = -1
	m.sortDir = sortview.None
	m.row, m.viewportTop = 0, 0
	m.dropStaleRefusal()
	m.leaveEmptyExpandedView()
}

type sortResultMsg struct {
	gen   int // viewGen when the job started
	job   *job
	col   int
	dir   sortview.Order
	order []uint32
	// noRoom is a sort given up for lack of memory (see sortWithin).
	noRoom bool
	err    error // why there is no order
}

// searchResultMsg reports where an async search scan (see startSearch)
// landed. foundRow/foundCol are display positions; foundRow is -1 if query
// wasn't found in any row. wrapped is true if the match was only found by
// scanning past the end (or start, for a backward search) of the file back
// around to it. fromRow/fromCol is the cursor position the search was
// dispatched from — compared against foundRow/foundCol in Update to tell
// "wrapped around to a different, earlier match" from "wrapped all the way
// back to the exact cell we started from because it's the only match in
// the whole file", which call for different messages (see Update).
type searchResultMsg struct {
	gen                int // viewGen when the job started
	job                *job
	query              string
	foundRow, foundCol int
	wrapped            bool
	fromRow, fromCol   int
}

type saveResultMsg struct {
	path string
	err  error
	// workbook is true when this save rewrote an entire xlsx workbook
	// (see startSaveWorkbook), as opposed to one CSV file/sheet — the
	// handler needs this to know whether to clear dirty on just the
	// current sheet or on every sheet, since a workbook save persists
	// all of them at once.
	workbook bool
	// saved is, per sheet, the copy of its overlay the save wrote: what
	// the file holds once it lands (see the handler in Update).
	saved map[int]*edits.Overlay
	// written is the saveKey of the file a save that landed replaced,
	// taken as it landed: what its success is recorded under, as a link
	// may lead elsewhere than when the save was asked for, or by the time
	// the result is handled.
	written string
	// req is the request this save ran for (see saveRequest).
	req saveRequest
	// found is what a save refused with ErrChangedOnDisk or ErrReadOnly
	// found at path.
	found *foundVersion
	// warn is what a save that landed could not keep (see replace).
	warn error
	// openWith are the flags the saved file needs to be read as it was
	// written (see csvindex.File.OpenWith).
	openWith string
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	m.dropOldSum()
	m.noticeCut()
	// Every change to the edits passes through here, so this is where a
	// formula preview of the edits as they now are is asked for.
	return model, tea.Batch(cmd, m.requestPreview())
}

// dropOldSum takes a profile off the screen that isn't the one of the column
// the cursor is in, or that an edit has made wrong.
func (m *Model) dropOldSum() {
	if m.sumCol >= 0 && (m.col != m.sumCol || m.sumEdits != m.editsKey()) {
		m.sumCol = -1
	}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case previewResultMsg:
		return m, tea.Batch(m.acceptPreview(msg.result), m.waitPreview())

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case cutShortMsg:
		return m, m.waitCutShort()

	case tickMsg:
		m.indexingDone = m.file.Indexed()
		m.dropStaleRefusal()

		if err := m.file.IndexErr(); err != nil && !m.indexErrReported && m.inputCutOff() == "" {
			m.indexErrReported = true
			m.setStatus(statusError, "indexing failed: %v — rows may be missing", err)
		}

		if m.pendingSheet >= 0 && m.sheets != nil && !m.answering() {
			if file, ready, err := m.sheets.Sheet(m.pendingSheet); ready {
				m.applySheet(m.pendingSheet, file, err)
			}
		}

		if m.indexingDone && m.pendingSheet < 0 {
			m.polling = false
			var cmds []tea.Cmd
			// An autosave due while "q" asks about unsaved edits waits for
			// the answer: "y" promises to quit without saving. Cancelling
			// runs it (see handleConfirmQuitKey).
			if m.mode != modeConfirmQuit {
				if save := m.autosaveIfDue(); save != nil {
					cmds = append(cmds, save)
				}
			}
			if m.searchPending && m.mode == modeNormal {
				cmds = append(cmds, m.startSearchEntry(m.searchEntryForward))
			}
			m.searchPending = false
			return m, tea.Batch(cmds...)
		}
		return m, pollIndex()

	case sortResultMsg:
		if msg.gen != m.viewGen || msg.job.stopped() {
			return m, nil
		}
		m.sorting = false
		m.endBusyNotice(busySorting)
		if msg.err != nil && !errors.Is(msg.err, xlsxindex.ErrStopped) {
			m.scanFailed(msg.err)
			return m, nil
		}
		if msg.noRoom {
			m.setStatus(statusError, "not enough memory to sort by this column")
			return m, nil
		}
		m.sortCol = msg.col
		m.sortDir = msg.dir
		m.order.sort = msg.order
		m.reordered()
		return m, nil

	case filterResultMsg:
		if msg.gen != m.sheetGen || msg.job.stopped() {
			return m, nil
		}
		m.filtering = false
		m.endBusyNotice(busyFiltering)
		if msg.err != nil {
			m.scanFailed(msg.err)
			return m, nil
		}
		m.rowsChanged()
		m.filterQuery = msg.query
		m.filterExtended = msg.extended
		m.order.filter = msg.rows
		m.resetSortAndCursor()
		// A filter change likewise invalidates any shown sum: it was
		// computed over the old universe too. Re-press 'S' to sum within
		// the new filtered set.
		m.sumCol = -1
		return m, nil

	case sumResultMsg:
		if msg.gen != m.viewGen || msg.job.stopped() {
			return m, nil
		}
		if msg.err != nil {
			m.summing = false
			m.endBusyNotice(busySumming)
			m.scanFailed(msg.err)
			return m, nil
		}
		if msg.edits != m.editsKey() && msg.col == m.col {
			return m, m.startSum(msg.col) // of the cells as they are now
		}
		m.summing = false
		m.endBusyNotice(busySumming)
		if msg.col == m.col {
			m.sumCol, m.sumResult, m.sumEdits = msg.col, msg.stats, msg.edits
		}
		return m, nil

	case saveResultMsg:
		m.saveRunning = nil
		model, cmd := m.handleSaveResult(msg)
		// The next waiting save starts only now, after this result's
		// bookkeeping, so it checks against what this one left.
		if next := m.startNextSave(); next != nil {
			cmd = tea.Batch(cmd, next)
		}
		if m.quitWhenSaved && m.savesPending() == 0 {
			// q waited for the saves (see quitWhenSaved); now decide as q
			// would have: ask if anything is still unsaved, else quit.
			m.quitWhenSaved = false
			if m.quitBlocked() {
				// Quitting under a prompt, or swapping it for the quit
				// confirmation, would take keys meant for the prompt as
				// the quit answer. A failed save keeps its error.
				if msg.err == nil {
					m.setStatus(statusNeutral, "saved; press q to quit")
				}
				return m, cmd
			}
			if m.anyDirty() {
				m.mode = modeConfirmQuit
				return m, cmd
			}
			return m, tea.Quit
		}
		return model, cmd

	case editorFinishedMsg:
		m.mode = modeNormal
		m.editing = false
		if msg.err != nil {
			m.editFailed(msg.err, m.keepEditFile())
			return m, nil
		}
		m.removeEditFile() // the text is in msg
		if msg.value == msg.original {
			// Quitting $EDITOR without touching the content (or saving it
			// back unchanged) is not an edit — committing it as one anyway
			// used to overlay the cell's own displayed value over itself,
			// which is a no-op for a plain CSV cell but a real loss for an
			// xlsx formula cell: FormulaAt shows the computed value, not
			// the formula behind it, so writing that value back as an
			// overlay entry replaced the formula with a plain number the
			// moment "w" ran (Save always writes overlay entries via
			// SetCellStr — see its doc). Bailing out here before touching
			// the overlay at all leaves the formula untouched no matter
			// how many times the cell is opened and closed this way.
			return m, nil
		}
		if msg.sheet != m.sheetIndex {
			// Another sheet came on screen while the editor was open (see
			// editorFinishedMsg's sheet). Keep the edit on the sheet it was
			// made on, unsaved: autosave would write the sheet on screen.
			ov, ok := m.sheetOverlays[msg.sheet]
			if !ok {
				ov = edits.New()
				m.sheetOverlays[msg.sheet] = ov
			}
			row, col := m.editHome(msg.sheet, msg.row, msg.col)
			ov.Set(row, col, m.enteredValue(msg.sheet, row, col, msg.value))
			m.sheetDirty[msg.sheet] = true
			m.autosaveDue[msg.sheet] = true
			m.setStatus(statusNeutral, "edit kept on %q, not saved yet", m.sheetNames[msg.sheet])
			return m, nil
		}
		row, col := m.editHome(msg.sheet, msg.row, msg.col)
		m.overlay.Set(row, col, m.enteredValue(msg.sheet, row, col, msg.value))
		m.dirty = true
		m.invalidateRow(row)
		// $EDITOR's own save (":wq" or equivalent) already carries the
		// user's intent to persist, unlike the quick in-memory overlay
		// edits this viewer otherwise defers until an explicit "w" — so
		// mirror that save immediately instead of making it wait for one.
		// Skipped, same as pressing "w" would be, when there's no default
		// path (piped stdin) or the index isn't done yet (a save right
		// now would miss unread rows); the edit still lands in the
		// overlay either way, and pressing "w" later covers both cases.
		//
		// xlsx sessions are excluded outright, on request: a workbook save
		// rewrites the whole file (see startSaveWorkbook), not just the row
		// touched, so autosaving on every single-cell edit costs far more
		// per keystroke than a CSV's overlay-only write does. Edits still
		// land in the overlay above and are picked up whenever "w" runs —
		// only the automatic trigger is disabled here.
		return m, m.autosave()

	case clipboardWrittenMsg:
		return m, m.copyDone(msg)

	case searchResultMsg:
		if msg.gen != m.viewGen || msg.job.stopped() {
			return m, nil
		}
		m.searching = false
		if msg.foundRow < 0 {
			m.setStatus(statusNeutral, "pattern not found: %s", msg.query)
			return m, nil
		}
		// Retire any stale notice. Normal-mode keys already clear statusMsg,
		// but a search confirmed from the prompt never passes through one —
		// most visibly via searchPending's auto-opened prompt, which would
		// otherwise leave "still indexing; search will open once ready" on
		// screen next to the very result it promised.
		m.statusMsg, m.statusKind = "", statusNeutral
		m.row = msg.foundRow
		m.col = msg.foundCol
		m.viewportTop = scrollToShow(m.viewportTop, m.row, m.gridRows())
		// Without one of these, a search with only one match anywhere in
		// the file (or 'n'/'N' repeated past the last one) silently
		// re-lands on the exact same cell it started from — nothing on
		// screen moves, so a scan that took real time (large files can
		// have millions of rows) looks indistinguishable from one that's
		// still hung. The two messages tell apart wrapping around to a
		// different, earlier match (less/vi's "search hit BOTTOM,
		// continuing at TOP") from wrapping all the way back to the exact
		// cell the search started from, which means it's the only match
		// in the whole file — a plainer statement than "wrapped" that
		// doesn't need the reader to already know the vi convention.
		switch {
		case msg.wrapped && msg.foundRow == msg.fromRow && msg.foundCol == msg.fromCol:
			m.setStatus(statusNeutral, "no other matches")
		case msg.wrapped:
			m.setStatus(statusNeutral, "search wrapped")
		}
		return m, nil

	case keySeqTimeoutMsg:
		if msg.gen != m.pendingGen || m.pending == "" {
			// Superseded: more keys arrived (or the sequence otherwise
			// resolved) since this timer was armed. Whatever pending holds
			// now, if anything, has its own timer already in flight.
			return m, nil
		}
		action, exact, _ := m.keys.Lookup(m.pending)
		if !exact {
			// Shouldn't happen — armPendingTimeout is only ever started
			// for a pending value Lookup already reported exact — but
			// falling through to dispatch a stray zero-value Action
			// (MoveLeft) would be worse than silently dropping it.
			return m, nil
		}
		m.pending = ""
		count := m.count
		m.count = ""
		return m, m.dispatchAction(action, count)

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg: // the terminal's own paste, such as Ctrl+Shift+V
		if m.promptOpen() {
			m.input.Err = nil
			return m, m.pasteIntoPrompt(msg.Content)
		}
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	sheet := m.sheetIndex
	model, cmd := m.handleKeyPress(msg)
	switched := m.sheetIndex != sheet || m.pendingSheet >= 0
	if switched && !m.polling && (m.pendingSheet >= 0 || !m.indexingDone) {
		m.polling = true
		cmd = tea.Batch(cmd, pollIndex())
	}
	if m.sheetIndex != sheet {
		cmd = tea.Batch(cmd, m.autosaveIfDue())
	}
	// Update calls it again; called here too, a key's question opens
	// for the tests that press keys through handleKey.
	m.noticeCut()
	return model, cmd
}

func (m *Model) handleKeyPress(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// On every screen, and leaving it as it is: in less it is the terminal
	// that suspends.
	if action, ok := m.keys[key]; ok && action == keymap.Suspend {
		return m, suspend()
	}

	switch m.mode {
	case modeHelp:
		// A digit jumps straight to that sheet (see sheetJumpDigit) when
		// there's more than one to jump between — on request, since "H"
		// already lists every sheet with its number (helpSheetList)
		// but previously had no way to act on one directly. fired means
		// the jump actually happened this keystroke, so the help overlay
		// closes back to the grid on the new sheet; still buffering (more
		// digits could still extend to a longer valid number) leaves "H"
		// open so the next digit can be read the same way. V's scroll
		// keys scroll the help, and any other key (or a digit when there's
		// nothing to jump between) goes back. m.count is cleared
		// either way: a digit typed but never completed into a jump (the
		// reader changed their mind and pressed something else) shouldn't
		// leak into whatever unrelated action that other key performs.
		if len(m.sheetNames) > 1 && len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
			if m.sheetJumpDigit(key) {
				m.mode = modeNormal
			}
			return m, nil
		}
		m.count = ""
		if scroll, ok := scrolled(key, m.helpScroll, m.helpViewportHeight()); ok {
			m.helpScroll = scroll
			return m, nil
		}
		m.mode = modeNormal
		return m, nil
	case modeExpandedCell:
		return m.handleExpandedCellKey(msg)
	case modeSavePrompt, modeSearch, modeFilter:
		m.input.Err = nil // a failed paste is told until the next key
	}
	switch m.mode {
	case modeSavePrompt:
		return m.handleSavePromptKey(msg)
	case modeSearch:
		return m.handleSearchKey(msg)
	case modeFilter:
		return m.handleFilterKey(msg)
	case modeConfirmQuit:
		return m.handleConfirmQuitKey(msg)
	case modeConfirmOverwrite:
		return m.handleConfirmOverwriteKey(msg)
	case modeConfirmConflict:
		return m.handleConfirmConflictKey(msg)
	case modeConfirmReopen:
		return m.handleConfirmReopenKey(msg)
	}

	m.statusMsg, m.statusKind = "", statusNeutral

	// A digit accumulates into count instead of falling through to
	// pending/Lookup below, which would just report it unbound and drop
	// it. "0" is special-cased per vi convention: on its own (no digits
	// accumulated yet) it's the LineStart action, but once a count has
	// started, a following "0" is a normal digit (e.g. "10G").
	//
	// While "g" is pending on a multi-sheet workbook, every digit instead
	// goes to sheetJumpDigit — jump-by-number instead of vi's usual count
	// accumulation, since that's what a digit means here (the tab strip is
	// on screen showing exactly these numbers). This supersedes the "0"
	// special case too: a bare "0" right after "g" has no sensible meaning
	// as anything else. "t"/"T"/"g" themselves aren't digits, so <n>gt/
	// <n>gT/gg below are untouched — they still consume whatever
	// sheetJumpDigit has been accumulating into m.count via the normal
	// Lookup path, for a reader who prefers typing the trailing letter
	// rather than waiting on the auto-fire.
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
		if m.pending == "g" && len(m.sheetNames) > 1 {
			m.sheetJumpDigit(key)
			return m, nil
		}
		if key != "0" || m.count != "" {
			m.count += key
			return m, nil
		}
	}

	effective := m.pending + key
	action, exact, prefix := m.keys.Lookup(effective)

	if !exact && !prefix {
		// Buffered sequence dead-ends (e.g. "gx"), or a fresh key that
		// isn't bound at all: drop any buffered prefix and retry with just
		// the latest key, in case it's a valid action on its own.
		//
		// Reaching here at all with m.pending == "g" already means key
		// wasn't "t"/"T"/"g" (gt/gT/gg would have matched exact above and
		// never dead-ended), so any digits sheetJumpDigit had buffered
		// toward a sheet number are abandoned, not completed — clear them
		// so they don't leak into whatever unrelated action the retry
		// below dispatches instead (the one exact match among dead-end
		// destinations that reads count at all, GoToBottom, would
		// otherwise silently honor a stale sheet-jump digit as if it were
		// "<n>G").
		if m.pending == "g" {
			m.count = ""
		}
		effective = key
		action, exact, prefix = m.keys.Lookup(effective)
	}

	switch {
	case prefix:
		// effective could still grow into a longer bound sequence (e.g.
		// "g" en route to "gg"/"gt"/"gT"). Buffer it; if it's also bound to
		// an action on its own (like bare "g" itself), arm a timeout so a
		// press that's never continued still fires that action instead of
		// waiting forever for a second key that isn't coming — see
		// keySeqTimeout's doc. A pure prefix with no exact action of its
		// own (nothing in the current keymap, but Lookup allows for it)
		// just keeps buffering with no timeout: there's nothing to fall
		// back to if the sequence is abandoned.
		//
		// Skipped outright for a multi-sheet workbook (len(m.sheetNames) >
		// 1): while "g" is pending there, View replaces the footer with
		// the full numbered sheet tab strip (see its promptOpen-style
		// switch) — a preview meant to be read and acted on ("gt"/"gT", or
		// "<n>gt" to jump straight to a sheet by the number the strip
		// itself shows), which a 400ms auto-fire into GoToTop cut short
		// before a real report could even finish reading it, let alone
		// type a number. Without the timeout, "g" just sits pending
		// indefinitely — exactly like it did before this timeout existed —
		// until gt/gT/gg completes it, or any other key dead-ends the
		// sequence and is handled on its own right away (a movement key,
		// say, both dismissing the strip and moving the cursor in the same
		// keystroke). A single-sheet workbook or plain CSV has no strip to
		// protect, so the timeout still applies there, keeping less's own
		// "bare g jumps to the first line" snappy.
		m.pending = effective
		m.pendingGen++
		if exact && len(m.sheetNames) <= 1 {
			return m, m.armPendingTimeout()
		}
		return m, nil
	case !exact:
		// Not bound to anything, on its own or as a prefix: ignore.
		// (Critically, action here is the zero value, which is MoveLeft —
		// it must never reach dispatchAction below.)
		m.pending = ""
		return m, nil
	}

	m.pending = ""
	// Consumed here, unconditionally, exactly once per dispatched action —
	// including ones dispatchAction returns early for (Quit) — rather than
	// reset after calling it, which those early returns would skip,
	// leaving a stale count to wrongly apply to some later, unrelated
	// keypress (e.g. "5q" cancelled back out of the quit-confirm prompt,
	// then a bare "G" landing on row 5 instead of the last row).
	count := m.count
	m.count = ""
	return m, m.dispatchAction(action, count)
}

// countOf is the number typed before a key, if one was. One too large for an
// int is as good as the largest.
func countOf(count string) (n int, ok bool) {
	n, err := strconv.Atoi(count)
	return n, err == nil || errors.Is(err, strconv.ErrRange)
}

// dispatchAction performs action once, given count (vi's leading-digit
// buffer — see its field doc), the same for both handleKey's own immediate
// dispatch and a keySeqTimeoutMsg's deferred one (see armPendingTimeout).
func (m *Model) dispatchAction(action keymap.Action, count string) tea.Cmd {
	var cmd tea.Cmd
	switch action {
	case keymap.MoveLeft:
		m.col = clamp(m.col-1, 0, m.maxCol())
	case keymap.MoveRight:
		m.col = clamp(m.col+1, 0, m.maxCol())
	case keymap.MoveUp:
		m.row = clamp(m.row-1, 0, m.maxRow())
	case keymap.MoveDown:
		m.row = clamp(m.row+1, 0, m.maxRow())
	case keymap.PageDown:
		m.row = clamp(m.row+m.visibleDataRows(), 0, m.maxRow())
	case keymap.PageUp:
		m.row = clamp(m.row-m.visibleDataRows(), 0, m.maxRow())
	case keymap.HalfPageDown:
		m.row = clamp(m.row+halfPage(m.visibleDataRows()), 0, m.maxRow())
	case keymap.HalfPageUp:
		m.row = clamp(m.row-halfPage(m.visibleDataRows()), 0, m.maxRow())
	case keymap.GoToTop:
		m.row = 0
	case keymap.GoToBottom:
		m.row = m.maxRow()
		if n, ok := countOf(count); ok {
			// "<n>G": jump to row n (1-based, vi convention), clamped into
			// range rather than erroring on an out-of-bounds count.
			m.row = clamp(n-1, 0, m.maxRow())
		}
	case keymap.LineStart:
		m.col = 0
	case keymap.LineEnd:
		m.col = m.maxCol()
	case keymap.ExpandCell:
		if m.refuseWithoutDataRow() {
			break
		}
		m.mode = modeExpandedCell
		m.expandedScroll = 0
	case keymap.Help:
		m.mode = modeHelp
		m.helpScroll = 0
	case keymap.EditCell:
		cmd = m.startExternalEdit()
	case keymap.UndoCell:
		cmd = m.undoCell()
	case keymap.Save:
		cmd, _ = m.startSaveOrPrompt()
	case keymap.Cancel:
		m.cancelScans()
	case keymap.ToggleSort:
		cmd = m.toggleSort()
	case keymap.Search:
		cmd = m.startSearchEntry(true)
	case keymap.SearchBackward:
		cmd = m.startSearchEntry(false)
	case keymap.SearchNext:
		cmd = m.searchAgain(m.searchForward)
	case keymap.SearchPrev:
		cmd = m.searchAgain(!m.searchForward)
	case keymap.CopyCell:
		cmd = m.copyCellToClipboard()
	case keymap.PasteCell:
		cmd = m.pasteFromClipboard()
	case keymap.Filter:
		cmd = m.startFilterEntry()
	case keymap.Sum:
		cmd = m.toggleSum()
	case keymap.NextSheet:
		// "<n>gt": jump straight to the n-th visible sheet (vim's own
		// {count}gt semantics) rather than moving relative to the current
		// one — see switchToSheet's doc for why gT doesn't get the same
		// treatment.
		if n, ok := countOf(count); ok {
			m.switchToSheet(n)
		} else {
			m.switchSheet(1, 1)
		}
	case keymap.PrevSheet:
		// "<n>gT": vim's own {count}gT moves backward count tab pages —
		// relative, not an absolute jump like {count}gt.
		steps := 1
		if n, ok := countOf(count); ok && n > 1 {
			steps = n
		}
		m.switchSheet(-1, steps)
	case keymap.Quit:
		if m.savesPending() > 0 {
			m.quitWhenSaved = true
			m.setStatus(statusNeutral, "saving; will quit when done")
			return nil
		}
		if m.anyDirty() {
			m.mode = modeConfirmQuit
			return nil
		}
		return tea.Quit
	}

	m.dropOldSum()
	m.viewportTop = scrollToShow(m.viewportTop, m.row, m.gridRows())
	return cmd
}

// inputCutOff says why piped input ended early, or is "" if it didn't (see
// csvindex.InputError). It stays on screen as long as the file: what is
// shown, summed and saved is only the part that came.
func (m *Model) inputCutOff() string {
	var cut *csvindex.InputError
	if !errors.As(m.file.IndexErr(), &cut) {
		return ""
	}
	return cut.Error()
}

// cutOffLabel is inputCutOff where there is no room for the reason, or
// before a question about saving.
const cutOffLabel = "input cut off"

// shortCutOff is inputCutOff's footerSegment.shrink.
func shortCutOff(w int) string {
	if w < len(cutOffLabel) {
		return ""
	}
	return cutOffLabel
}

func unsavedBefore(dirty bool, text string) string {
	if dirty {
		return "[+] " + text
	}
	return text
}

// cutOffBefore is reason, why a save asks first, with the input's being cut
// off before it if it was.
func (m *Model) cutOffBefore(reason string) string {
	if m.inputCutOff() == "" {
		return reason
	}
	return cutOffLabel + ", " + reason
}

// quitQuestion is the question "q" asks about edits unsaved edits, in the
// longest wording that fits width: what the keys do matters more than the
// count, so the count goes first (see questionFooter, whose keys get
// shorter the same way).
func quitQuestion(edits, width int) string {
	count := fmt.Sprintf("%d unsaved edit(s) — ", edits)
	const keys = "y: discard, w: save, other: cancel"
	for _, question := range []string{
		count + "y: quit without saving, w: save and quit, other: cancel",
		count + "quit? " + keys,
		"quit? " + keys,
	} {
		if layout.Width(question) <= width {
			return question
		}
	}
	return layout.Truncate(keys, width)
}

// handleConfirmQuitKey guards "q" against silently discarding overlay
// edits that no save has captured yet (see the dirty field's doc) — most
// importantly piped stdin input, which never autosaves. "y"/"Y" quits
// without saving, "w"/"W" saves first and only quits once that succeeds
// (see quitAfterSave), and every other key cancels back to modeNormal —
// the same safe-by-default "anything but the one right key backs out"
// pattern modeExpandedCell and modeHelp already use for dismissal.
func (m *Model) handleConfirmQuitKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		return m, tea.Quit
	case "w", "W":
		// Set first: the save it asks for, now or after a prompt, carries
		// the quit (see requestSave).
		m.quitAfterSave = true
		cmd, started := m.startSaveOrPrompt()
		if !started {
			// startSaveOrPrompt already set statusMsg explaining why
			// (still indexing) — nothing to defer a quit onto, so just
			// drop back to the grid; "q" will ask again.
			m.quitAfterSave = false
			return m, nil
		}
		return m, cmd
	default:
		m.mode = modeNormal
		return m, m.autosaveIfDue()
	}
}

// handleExpandedCellKey scrolls the modeExpandedCell overlay (see
// renderExpandedCell) with the same less/vi vertical-movement keys the grid
// itself uses, since a cell can wrap to far more lines than fit on screen.
// "v" opens the same $EDITOR-based edit as the top-level EditCell action
// (see startExternalEdit) — matching EditCell's own key, now that "v" (not
// "e") is what starts an edit from the grid too. Anything else dismisses
// the overlay back to modeNormal; esc/q/V are the intuitive choices but no
// specific one is required since the overlay has no other purpose to
// consume keys for.
func (m *Model) handleExpandedCellKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if scroll, ok := scrolled(key, m.expandedScroll, m.expandedViewportHeight()); ok {
		m.expandedScroll = scroll
		return m, nil
	}
	if key == "v" {
		return m, m.startExternalEdit()
	}
	m.mode = modeNormal
	return m, nil
}

// scrolled is where key leaves the top line of a screen of text (V, the
// help) that shows height lines from line top on, and whether key scrolls
// at all. A top line past the end is for the drawing to limit, which knows
// how many lines there are.
func scrolled(key string, top, height int) (int, bool) {
	switch key {
	case "j", "down", "enter":
		top++
	case "k", "up":
		top--
	case "space", "ctrl+f", "f", "pgdown": // bubbletea v2 reports the space bar as "space", not " " — see keymap.go's own note
		top += height
	case "ctrl+b", "b", "pgup":
		top -= height
	case "d", "ctrl+d":
		top += halfPage(height)
	case "u", "ctrl+u":
		top -= halfPage(height)
	case "g", "<":
		top = 0
	case "G", ">":
		top = math.MaxInt
	default:
		return top, false
	}
	return max(top, 0), true
}

// halfPage is how far d and u move on a screen of height lines: at least
// one, as in less, so that they work on the lowest.
func halfPage(height int) int { return max(height/2, 1) }

// cellValue resolves what a cell currently reads as, preferring an unsaved
// Overlay edit over the file's raw field. A field its row doesn't have is
// empty, as the grid draws it. ok is false when the row can't be read,
// letting callers that care (renderExpandedCell) tell that apart from an
// empty cell.
func (m *Model) cellValue(dr, col int) (value string, ok bool) {
	if v, ok := m.editedValue(dr, col); ok {
		return v, true
	}
	value, err := m.file.Cell(dr+m.headerRows, col)
	return value, err == nil
}

// editedValue is what a cell reads as because of the edits: its own, or
// those that reach the formula behind it. ok is false for a cell that
// reads as the file has it.
func (m *Model) editedValue(dr, col int) (value string, ok bool) {
	if v, ok := m.shownEdits().Get(dr, col); ok {
		return m.previewOverlayValue(dr, col, v), true
	}
	return m.computedValue(dr, col)
}

// autosave saves the sheet on screen after an edit (v, p, U), as every
// edit to a CSV file is. Piped input and xlsx save only on "w". A file
// still indexing can't be saved yet, since a save would miss rows not
// read yet; the save is marked due instead (see autosaveIfDue).
func (m *Model) autosave() tea.Cmd {
	if m.savePath == "" || m.workbook != nil {
		return nil
	}
	m.refreshRefusal(m.savePath)
	if key := saveKey(m.savePath); m.conflicts[key] {
		m.setRefusedStatus(m.savePath, m.refused[key], false)
		return nil
	}
	if !m.file.Indexed() {
		m.autosaveDue[m.sheetIndex] = true
		return nil
	}
	delete(m.autosaveDue, m.sheetIndex)
	return m.startSave(m.savePath)
}

// autosaveIfDue starts a due autosave (see autosaveDue) once the sheet on
// screen can be saved: when its indexing finishes, or when it comes back
// on screen. Indexed never turns true when indexing fails, so this never
// writes a partial file.
func (m *Model) autosaveIfDue() tea.Cmd {
	if !m.autosaveDue[m.sheetIndex] || !m.file.Indexed() {
		return nil
	}
	return m.autosave()
}

// scanEdits is what a background scan (sort, filter, search, profile)
// reads in place of the file's cells: a copy of the edits, because the UI
// keeps editing while it runs, with every xlsx formula the edits reach, an
// edited one included, as the result the grid shows (see
// previewOverlayValue), so the scan agrees with the screen. ready is false
// while those are being calculated: the scan then waits for them (see
// waitForPreview).
func (m *Model) scanEdits() (edited *edits.Overlay, ready bool) {
	computed := m.computed[m.sheetIndex]
	if !m.previewReady() {
		return nil, false
	}
	if m.shownEdits().Len() == 0 {
		return m.shownEdits().Clone(), true
	}
	c := edits.New()
	if computed != nil {
		c = computed.Clone()
	}
	m.shownEdits().Each(func(row, col int, v string) { c.Set(row, col, m.previewOverlayValue(row, col, v)) })
	return c, true
}

// copyCellToClipboard copies the current cell's value (overlay-aware, via
// cellValue — same resolution V's full-cell view and v's editor use) to
// the system clipboard.
func (m *Model) copyCellToClipboard() tea.Cmd {
	if m.refuseWithoutDataRow() {
		// The latest y wins, a refused one too: an older y still
		// waiting for its formula must not copy after this.
		m.cancelCopies()
		return nil
	}
	return m.copyCell(m.dataRow(m.row), m.col)
}

// copyCell copies data row dr, column col's value. A formula still being
// calculated is copied once its result is in, not as the placeholder.
func (m *Model) copyCell(dr, col int) tea.Cmd {
	// The latest y wins: one still waiting would otherwise land later and
	// replace what this one copies.
	m.cancelCopies()
	if m.previewPending(dr, col) {
		m.waitForPreview(-1, func() tea.Cmd { return m.copyCell(dr, col) })
		m.previewWaiting[len(m.previewWaiting)-1].copy = true
		return nil
	}
	value, ok := m.cellValue(dr, col)
	if !ok {
		m.setStatus(statusError, "copy failed: cell unavailable")
		return nil
	}
	return m.startCopy(value)
}

// pasteFromClipboard overwrites the current cell with the system
// clipboard's contents — "p", the write counterpart to "y"'s read. Commits
// straight to the overlay and follows the same same-path autosave rule
// editorFinishedMsg's $EDITOR-edit commit does (see its doc): a paste is
// just as deliberate a replacement of the cell's value as finishing an
// edit is, so it shouldn't behave differently just because the new value
// came from the clipboard instead of a text editor.
//
// It waits for the clipboard, as Neovim and Helix do, but no longer than
// pasteTimeout (see readClipboard).
func (m *Model) pasteFromClipboard() tea.Cmd {
	if m.refuseWithoutDataRow() {
		return nil
	}
	value, err := m.readClipboard()
	if err != nil {
		m.setStatus(statusError, "paste failed: %s", clipboardError(err, pasteTimeout))
		return nil
	}
	dr, col := m.editHome(m.sheetIndex, m.dataRow(m.row), m.col)
	m.overlay.Set(dr, col, m.enteredValue(m.sheetIndex, dr, col, m.pastedValue(value)))
	m.dirty = true
	m.invalidateRow(dr)
	m.setStatus(statusSuccess, "pasted from clipboard")
	return m.autosave()
}

// undoCell restores the current cell to the source file's own value — "U",
// the counterpart to every path that writes a cell (v's $EDITOR commit, p's
// paste). Because edits live as a sparse overlay over an untouched source
// (see the edits package doc), "restore the original" is just dropping the
// overlay entry: the original value was never overwritten to begin with, so
// nothing has to be journaled to get back to it.
//
// It's deliberately per-cell rather than a full undo stack: the overlay
// records only a cell's latest value, not the sequence of values it passed
// through, so there's no earlier state to step back to even in principle.
// Editing a cell twice and pressing "U" restores the file's value, not the
// intermediate edit.
//
// Undoing writes through with the same same-path autosave rule the edit
// paths use (see editorFinishedMsg's doc): if a save already persisted the
// edit being undone, leaving the undo unsaved would make the screen and the
// file disagree about the cell's value.
func (m *Model) undoCell() tea.Cmd {
	if m.refuseWithoutDataRow() {
		return nil
	}
	dr, col := m.editHome(m.sheetIndex, m.dataRow(m.row), m.col)
	if !m.overlay.Delete(dr, col) {
		m.setStatus(statusNeutral, "no edit to undo in this cell")
		return nil
	}
	// Undoing an edit no save has written leaves nothing unsaved; undoing
	// one the file holds makes the file differ from the screen.
	m.dirty = m.overlay.Changes(m.saved[m.sheetIndex]) > 0 || m.mustSave[m.sheetIndex]
	m.invalidateRow(dr)
	m.setStatus(statusSuccess, "restored original value")
	return m.autosave()
}

// editorCommand splits an $EDITOR value into a command name and its
// arguments (see splitEditor). An empty one is defaultEditor, which may be
// "" too.
func editorCommand(spec string) (name string, args []string) {
	fields := splitEditor(spec)
	if len(fields) == 0 {
		return defaultEditor(), nil
	}
	return fields[0], fields[1:]
}

// trimEditorOutput turns what an editor left in the temp file back into a
// cell value, given original, the value writeEditTempFile wrote there
// followed by one line break. The file ends in a line break so an editor
// adds none on save (vim's 'fixeol', nano): with the value written as it
// was, a line break the editor added and one the user typed at the end
// were the same bytes. That last line break is stripped.
//
// Windows editors may also start the file with a UTF-8 BOM and save every
// line break as CRLF; the user typed neither. A BOM original lacks is
// stripped, and when original has no CR and every line break in the file
// is CRLF, they all become LF again. Otherwise a CR is the value's own,
// except one before the last line break when original does not end in
// one. A value ending in a bare CR is written as a CRLF, which editors
// read as a DOS line break and hide.
func trimEditorOutput(b []byte, original string) string {
	s := string(b)
	if !strings.HasPrefix(original, bom) {
		s = strings.TrimPrefix(s, bom)
	}
	if !strings.Contains(original, "\r\n") && !strings.HasSuffix(original, "\r") && allCRLF(s) {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	if t, ok := strings.CutSuffix(s, "\n"); ok {
		s = t
		if !strings.HasSuffix(original, "\r") {
			s = strings.TrimSuffix(s, "\r")
		}
	}
	return s
}

// allCRLF reports whether s has line breaks and every one is CRLF.
func allCRLF(s string) bool {
	n := strings.Count(s, "\n")
	return n > 0 && strings.Count(s, "\r\n") == n
}

// bom is the UTF-8 byte order mark.
const bom = "\ufeff"

// editorFinishedMsg reports the outcome of an $EDITOR session started by
// startExternalEdit. original is what the cell held before the editor ran
// — carried along so a session that leaves the content untouched (quitting
// without saving, or saving with no actual change) can be told apart from
// a real edit; see its use where this message is handled.
type editorFinishedMsg struct {
	// sheet is the sheet the edit started on. bubbletea can deliver a
	// tick that completes a pending sheet switch before this message, so
	// another sheet may be on screen by the time it arrives.
	sheet    int
	row, col int
	value    string
	original string
	err      error
}

// writeEditTempFile creates a fresh temp file holding value (a cell's
// current content, which can legitimately span multiple lines — a quoted
// CSV field can contain embedded newlines) for $EDITOR to open, followed
// by one line break that trimEditorOutput strips on the way back (see why
// there).
func writeEditTempFile(value string) (path string, err error) {
	tmp, err := os.CreateTemp("", "csvless-cell-*.txt")
	if err != nil {
		return "", err
	}
	path = tmp.Name()
	_, writeErr := tmp.WriteString(editorText(value) + "\n")
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.Join(writeErr, closeErr)
	}
	return path, nil
}

// readEditTempFile reads back what the editor left at path once it exits,
// as trimEditorOutput turns it into a value for a cell that held original.
func readEditTempFile(path, original string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return restoreLineBreaks(original, trimEditorOutput(content, editorText(original))), nil
}

// crBreaks matches a line break with CRs in front of its LF: more than one
// is what writing a CRLF as text on Windows makes.
var crBreaks = regexp.MustCompile(`\r+\n`)

// editorText is a cell's value as an editor is given it: without the CRs in
// front of an LF, which restoreLineBreaks puts back. They can't be left for
// the editor to keep: nano makes every line break of a file the same as it
// saves, Windows editors write CRLFs, and the file ends in an LF (see
// trimEditorOutput), so others would show each CR of a CRLF cell.
func editorText(value string) string { return crBreaks.ReplaceAllString(value, "\n") }

// restoreLineBreaks gives each line of edited, made from editorText of
// original, the line break it had in original. A changed line keeps its own,
// and a new one gets that of the line beside it. A CR the user typed in
// front of an LF stays as it is.
func restoreLineBreaks(original, edited string) string {
	if !strings.Contains(original, "\r\n") {
		return edited
	}
	was, is := strings.Split(original, "\n"), strings.Split(edited, "\n")
	crs := make([]string, len(was)-1) // of each line break, in front of its LF
	for i := range crs {
		text := strings.TrimRight(was[i], "\r")
		was[i], crs[i] = text, was[i][len(text):]
	}
	from := 0
	for from < min(len(was), len(is)) && was[from] == is[from] {
		from++
	}
	wasEnd, isEnd := len(was), len(is)
	for wasEnd > from && isEnd > from && was[wasEnd-1] == is[isEnd-1] {
		wasEnd--
		isEnd--
	}
	// Where original has each line between those, and edited has it last.
	at, last := map[string][]int{}, map[string]int{}
	for i := from; i < wasEnd; i++ {
		at[was[i]] = append(at[was[i]], i)
	}
	for i := from; i < isEnd; i++ {
		last[is[i]] = i
	}
	var out strings.Builder
	next := from // the first line of original not yet passed
	for i, line := range is {
		out.WriteString(line)
		if i == len(is)-1 {
			break
		}
		k, same := i, true // the line of original whose line break it gets
		switch {
		case i >= isEnd:
			k = i - isEnd + wasEnd
		case i >= from:
			places := at[line]
			n, _ := slices.BinarySearch(places, next)
			switch {
			case n < len(places): // not changed
				k = places[n]
				next = k + 1
			case n > 0: // moved up
				k = places[n-1]
			case next < wasEnd && last[was[next]] <= i: // in place of one gone
				k = next
				next++
			default: // new
				k, same = next, false
			}
		}
		if k >= len(crs) {
			k, same = len(crs)-1, false
		}
		cr := crs[k]
		if !same && cr != "" {
			cr = "\r"
		}
		if !strings.HasSuffix(line, "\r") {
			out.WriteString(cr)
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// withLF is s with an LF for every CRLF, as the grid shows a cell.
func withLF(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// startExternalEdit opens the current cell in $EDITOR (or defaultEditor if unset):
// its value is written to a temp file, the editor runs with the terminal
// handed over via tea.ExecProcess (which blocks the Program's event loop
// for the duration, so there's no risk of a second edit racing this one),
// and whatever's left in the file when the editor exits becomes the cell's
// new value. Unlike the old bubbles/textinput-based in-place edit, this
// handles multi-line cells (a quoted CSV field can legitimately contain
// embedded newlines) and never truncates what's shown, matching
// renderExpandedCell's "see the whole cell" guarantee.
//
// An xlsx formula cell is seeded with the formula text ("=B2+50"), not its
// computed value ("150") that cellValue alone would give: without this, a
// real report found the formula behind a cell had no way to be seen or
// edited via "v" at all, and quitting the editor even without changing
// anything committed the computed value as the cell's new content — which
// used to overwrite the formula with a plain number the moment "w" ran
// (see editorFinishedMsg's own no-op guard, and Workbook.Save's doc on
// writing a leading "=" back as a live formula rather than literal text).
func (m *Model) startExternalEdit() tea.Cmd {
	if m.refuseWithoutDataRow() {
		return nil
	}
	dr, col := m.editHome(m.sheetIndex, m.dataRow(m.row), m.col)
	// A cell that can't be read would open empty, and saving it would
	// write that over a value never seen. It is read once: another program
	// can cut the file at any moment.
	value, ok := m.editSeedValue(dr, col)
	if !ok {
		why := m.cutNotice()
		if why == "" {
			why = "edit failed: cell unavailable"
		}
		m.setStatus(statusError, "%s", why)
		return nil
	}

	name, args := editorCommand(os.Getenv("EDITOR"))
	if name == "" {
		m.setStatus(statusError, "no editor found; set EDITOR")
		return nil
	}
	path, err := writeEditTempFile(value)
	if err != nil {
		m.setStatus(statusError, "edit failed: %v", err)
		return nil
	}

	cmd := exec.Command(name, append(args, path)...)

	m.editing = true
	m.editPath, m.editSeed = path, value
	done := m.editorDone(path, dr, col, value)
	if m.onEditor != nil {
		ended, finish := m.onEditor(), done
		done = func(err error) tea.Msg {
			ended()
			return finish(err)
		}
	}
	return tea.ExecProcess(cmd, done)
}

// OnEditor has start called whenever $EDITOR is about to take the terminal,
// and the function it returns called once csvless has it back.
func (m *Model) OnEditor(start func() (ended func())) { m.onEditor = start }

// answering reports whether a prompt or a question is open whose answer is
// for the sheet on screen: another that lands then would get it instead. The
// question whether to reopen a file goes with the file (see noticeCut).
func (m *Model) answering() bool {
	switch m.mode {
	case modeNormal, modeExpandedCell, modeHelp, modeConfirmReopen:
		return false
	}
	return true
}

// quitBlocked reports whether a quit decided when a save lands (q or "w"
// at the quit prompt, waiting for it) must not go ahead: a prompt or
// overlay is open, so the next keys belong to it rather than to a quit
// confirmation, or $EDITOR is still running on a cell. The tab strip a
// "g" opens with several sheets or files counts as an overlay although
// the mode stays normal.
func (m *Model) quitBlocked() bool {
	return m.mode != modeNormal || m.editing || (m.pending == "g" && len(m.sheetNames) > 1)
}

// editorDone builds the callback bubbletea runs once $EDITOR exits on the
// temp file at path, seeded with value from data row dr, column col of the
// sheet on screen now. The file stays until its result has arrived: it may
// not, when a signal ends the program meanwhile.
func (m *Model) editorDone(path string, dr, col int, value string) tea.ExecCallback {
	sheet := m.sheetIndex
	return func(err error) tea.Msg {
		if err != nil {
			return editorFinishedMsg{sheet: sheet, row: dr, col: col, err: err}
		}
		newValue, readErr := readEditTempFile(path, value)
		if readErr != nil {
			return editorFinishedMsg{sheet: sheet, row: dr, col: col, err: readErr}
		}
		return editorFinishedMsg{sheet: sheet, row: dr, col: col, value: newValue, original: value}
	}
}

// removeEditFile removes the temp file of the edit that ended.
func (m *Model) removeEditFile() {
	if m.editPath != "" {
		_ = os.Remove(m.editPath)
	}
	m.editPath, m.editSeed = "", ""
}

// keepEditFile is removeEditFile for an edit that isn't made, as its editor
// failed or csvless is ending: a text written there stays, and kept is its
// path, as kubectl and sudoedit keep theirs. The cell isn't given it, as
// VisiData would: an editor that fails can mean not to (vim's :cq), and git
// takes it so.
func (m *Model) keepEditFile() (kept string) {
	if m.editPath == "" {
		return ""
	}
	text, err := readEditTempFile(m.editPath, m.editSeed)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (text == "" || text == m.editSeed) {
		m.removeEditFile()
		return ""
	}
	kept = m.editPath
	m.editPath, m.editSeed = "", ""
	m.keptEdits = append(m.keptEdits, kept)
	return kept
}

// editFailed says that an edit isn't made, and where its text is, if kept.
// The path is shown whole or not at all, for which it gets the whole
// footer.
func (m *Model) editFailed(err error, kept string) {
	m.setStatus(statusError, "edit failed: %v", err)
	if kept == "" {
		return
	}
	m.setWordings(
		fmt.Sprintf("edit failed: %v; your text is in %s", err, kept),
		"edit failed; your text is in "+kept,
		"your text is in "+kept,
		"edit failed; quit to see where your text is",
		"edit failed",
	)
}

// KeptEdits are the files that hold the text of edits that weren't made,
// for csvless to name as it ends: the footer's notice is gone with the next
// key. Call it after Close.
func (m *Model) KeptEdits() []string { return m.keptEdits }

// startSaveOrPrompt is "w": save now. With a default path (a normal file —
// every edit already autosaves there, see editorFinishedMsg's handling,
// and edits made before indexing finishes are saved once it does, see
// tickMsg's, so this is mostly redundant for one) it saves straight away. Without one (piped stdin has no source file to fall back to) it
// opens a one-line prompt for where to save, since there's no way around
// needing a path from the user somewhere.
//
// started reports whether saving-or-prompting actually got underway,
// which callers that need to know (handleConfirmQuitKey's "w" case, to
// decide whether to set quitAfterSave) can't infer from the returned Cmd
// alone: textinput.Focus() legitimately returns a nil Cmd on success once
// its virtual cursor is off (see newInput) — there's no blink loop left
// to kick off — so a nil Cmd no longer means "nothing happened" the way
// it used to.
func (m *Model) startSaveOrPrompt() (cmd tea.Cmd, started bool) {
	// Checked before the path prompt too: a stdin session would otherwise
	// type a path and save only the rows indexed so far.
	if !m.file.Indexed() {
		m.mode = modeNormal
		m.setStatus(statusNeutral, "still indexing; wait before saving so no rows are missed")
		return nil, false
	}
	if m.savePath == "" {
		m.input = newInput()
		m.input.Prompt = "save to: "
		if m.inputCutOff() != "" {
			m.input.Prompt = cutOffLabel + "; save to: "
		}
		m.mode = modeSavePrompt
		return m.input.Focus(), true
	}
	key := saveKey(m.savePath)
	m.refreshRefusal(m.savePath)
	if m.conflicts[key] {
		m.mode = modeConfirmConflict
		m.questionFailed = ""
		m.questionPermit = m.refused[key]
		m.questionShown, m.questionFile = questionPath(m.savePath, m.questionPermit)
		return nil, true
	}
	if why := m.failed[key]; why != "" {
		m.mode = modeConfirmConflict
		m.questionFailed, m.questionPermit = why, nil
		m.questionShown, m.questionFile = questionPath(m.savePath, nil)
		return nil, true
	}
	m.mode = modeNormal
	return m.requestSave(m.savePath, nil, m.takeQuitAfterSave()), true
}

// takeQuitAfterSave hands the pending "save, then quit" (see
// quitAfterSave) to the save being asked for now.
func (m *Model) takeQuitAfterSave() bool {
	quit := m.quitAfterSave
	m.quitAfterSave = false
	return quit
}

// handleConfirmConflictKey answers modeConfirmConflict, "w" on a file
// that changed on disk: "o" overwrites that change with this session's
// version, "c" saves a copy elsewhere instead (the save prompt), and any
// other key cancels, along with a quit waiting on the save. After a save
// that failed, "w" tries again in place of "o".
func (m *Model) handleConfirmConflictKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.mode = modeNormal
	answer := strings.ToLower(msg.String())
	if m.questionFailed != "" {
		switch answer {
		case "w":
			return m, m.requestSave(m.savePath, nil, m.takeQuitAfterSave())
		case "o":
			answer = ""
		}
	}
	switch answer {
	case "o":
		return m, m.requestSave(m.savePath, m.questionPermit, m.takeQuitAfterSave())
	case "c":
		m.input = newInput()
		m.input.Prompt = "save a copy to: "
		m.mode = modeSavePrompt
		return m, m.input.Focus()
	default:
		m.quitAfterSave = false
		m.setStatus(statusNeutral, "not saved")
		return m, nil
	}
}

// allowed is what the user has said saves to key may overwrite.
func (m *Model) allowed(key string) allowance {
	return allowance{readOnly: m.writeReadOnly[key], linked: m.writeLinked[key]}
}

func (m *Model) handleSavePromptKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		m.quitAfterSave = false
		return m, nil
	case "enter":
		path := strings.TrimSpace(m.input.Value())
		m.mode = modeNormal
		if path == "" {
			m.setStatus(statusError, "no file path to save to")
			m.quitAfterSave = false
			return m, nil
		}
		if why := m.wrongExtension(path); why != "" {
			m.setStatus(statusError, "not saved: %s", why)
			m.quitAfterSave = false
			return m, nil
		}
		// A save can only replace a regular file (see saveOrder.replace);
		// asking whether to overwrite a FIFO or a directory would offer
		// what can't be done.
		if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
			m.setStatus(statusError, "%s: %v", path, csvindex.NotRegular(info.Mode()))
			m.quitAfterSave = false
			return m, nil
		}
		// A save replaces whatever is at path, so a mistyped path would
		// destroy an unrelated file. Ask first, except for a file this
		// session has already written. Lstat, so a symlink to nothing still
		// counts as something there; any error but "no such file" asks too,
		// since it can't rule a file out.
		// A path whose last save was refused because it changed on disk
		// (or was deleted) is asked about again, and "y" then overwrites
		// that change.
		// The save may replace only what is there now: a file that turns
		// up or changes before it runs is refused. Asked about, that is
		// what the question showed (for a conflicted path, the conflict).
		// Not asked about, it is a free path, or a file a save of this
		// session put there and nothing has changed since; anything else
		// at a path saved to before goes through the usual check.
		_, err := os.Lstat(path)
		exists := !errors.Is(err, fs.ErrNotExist)
		key := saveKey(path)
		m.refreshRefusal(path)
		switch {
		case m.conflicts[key]:
			m.questionPermit = m.refused[key]
		case !m.savedPaths[key] || (exists && m.saves.holdsOwnSave(path)):
			m.questionPermit = m.saves.found(path, m.allowed(key))
		default:
			m.questionPermit = nil
		}
		// A file saved to before that is read-only or hard-linked now is
		// asked about too: the save would be refused.
		if m.conflicts[key] || (exists && !m.savedPaths[key]) || (m.questionPermit != nil && m.questionPermit.needsYes()) {
			m.overwritePath = path
			m.questionShown, m.questionFile = questionPath(path, m.questionPermit)
			m.mode = modeConfirmOverwrite
			return m, nil
		}
		return m, m.requestSave(path, m.questionPermit, m.takeQuitAfterSave())
	}
	return m, m.updatePrompt(msg)
}

// wrongExtension is why a save can't be to path, for its extension: a
// workbook is written as the type it is, which Excel refuses under the
// extension of another, and a CSV isn't a workbook.
func (m *Model) wrongExtension(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if m.workbook != nil {
		if own := strings.ToLower(filepath.Ext(m.savePath)); ext != own {
			return "this is an " + own + " file; give it a name that ends in " + own
		}
	} else if ext == ".xlsx" || ext == ".xlsm" {
		return "a CSV can't be saved as " + ext
	}
	return ""
}

// handleConfirmOverwriteKey answers modeConfirmOverwrite: "y" replaces
// overwritePath, anything else cancels the save (and a quit waiting on
// it), the same "anything but the one right key backs out" rule as
// handleConfirmQuitKey.
func (m *Model) handleConfirmOverwriteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.mode = modeNormal
	path := m.overwritePath
	m.overwritePath = ""
	switch msg.String() {
	case "y", "Y":
		return m, m.requestSave(path, m.questionPermit, m.takeQuitAfterSave())
	default:
		m.quitAfterSave = false
		m.setStatus(statusNeutral, "not saved")
		return m, nil
	}
}

// refreshRefusal brings the refusal of a save to path up to date with
// what is there now, before "w" or the save prompt asks about it, and
// before autosave checks it (so a refusal forgotten here lets autosave
// go on, and a permit replaced here is the one a later "o" gets). chmod,
// adding a name and removing one keep the size and modification time, so
// the file still looks like the one refused: made writable with its other
// names gone, the refusal is forgotten (else the save would go on being
// refused and asked about); otherwise the question says what the file is
// now, so that one yes covers it. A file changed since is asked about as
// changed on disk, and the yes then covers only that version, as if this
// save had found it. Either way the save goes through replace's usual
// check, so a change made after the question is still caught.
func (m *Model) refreshRefusal(path string) {
	key := saveKey(path)
	found := m.refused[key]
	if !m.conflicts[key] || found == nil {
		return
	}
	// A save of this session (an "o") has replaced the refused file and
	// its result is on its way: that settles the refusal, and the file
	// there is no change from outside.
	if m.saves.landedSince(path, found.gen) {
		return
	}
	cur := m.saves.found(path, m.allowed(key))
	if !found.sameAs(cur) {
		cur.changed = true
		m.refused[key] = cur
		return
	}
	if !found.changed && !cur.needsYes() {
		delete(m.conflicts, key)
		delete(m.refused, key)
		return
	}
	// A new record: a queued "o" holds the old one as its permit, and
	// must cover only what the user said yes to.
	updated := *found
	updated.readOnly, updated.linked, updated.target = cur.readOnly, cur.linked, cur.target
	m.refused[key] = &updated
}

// refusalReason says why a save to found was refused, as in "out.csv
// is read-only".
func refusalReason(found *foundVersion) string {
	var why []string
	if found.changed {
		why = append(why, "changed on disk")
	}
	if found.readOnly {
		why = append(why, "is read-only")
	}
	if found.linked {
		why = append(why, "has other hard links")
	}
	return strings.Join(why, " and ")
}

// questionFooter is a save question's footer (see footerLines): on two
// lines, "reason: file" and then keys, or short (a shorter wording of the
// same keys) where keys don't fit; on one line, when the screen is too
// low for two, short after the file, kept whole before it. The file keeps
// its name (file) before the reason. shown and file are already safe to
// print (questionPath).
func questionFooter(reason, shown, file, keys, short string, width, lines int) string {
	if lines < 2 {
		tail := " — " + short
		room := width - layout.Width(tail)
		if room <= 0 {
			return layout.Truncate(short, width)
		}
		return reasonAndFile(reason, shown, file, room) + tail
	}
	if layout.Width(keys) > width {
		keys = short
	}
	return reasonAndFile(reason, shown, file, width) + "\n" + layout.Truncate(keys, width)
}

// reasonAndFile is "reason: shown" in room cells: shown loses its start
// first, and the reason goes before the file name would; of a reason with
// cutOffBefore's, that part goes last.
func reasonAndFile(reason, shown, file string, room int) string {
	label := reason + ": "
	name := layout.Width(file) + layout.Width("…")
	if room-layout.Width(label) < min(layout.Width(shown), name) {
		if strings.HasPrefix(reason, cutOffLabel+", ") {
			return reasonAndFile(cutOffLabel, shown, file, room)
		}
		return layout.TruncateFront(shown, room)
	}
	return label + layout.TruncateFront(shown, room-layout.Width(label))
}

// questionReason is refusalReason as a question's label, as in
// "read-only: out.csv".
func questionReason(found *foundVersion) string {
	var why []string
	if found.changed {
		why = append(why, "changed on disk")
	}
	if found.readOnly {
		why = append(why, "read-only")
	}
	if found.linked {
		why = append(why, "hard-linked")
	}
	return strings.Join(why, ", ")
}

// breaksLink is the warning an overwrite of found carries when it has
// other hard links: they keep the old contents.
func breaksLink(found *foundVersion) string {
	if found.linked {
		return " (breaks the hard link)"
	}
	return ""
}

// breaksLinkShort is breaksLink for a one-line question.
func breaksLinkShort(found *foundVersion) string {
	if found.linked {
		return " (breaks hard link)"
	}
	return ""
}

// questionPath is path as a question about permit shows it: when it is
// a symlink, the file the yes covers follows it (permit.target, or the
// link's target now when there is no permit), since that one may not be
// the file the user opened or typed. file is the name of that file.
func questionPath(path string, permit *foundVersion) (shown, file string) {
	named := func(p string) string { return layout.Inert(filepath.Base(p)) }
	if info, err := os.Lstat(path); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return layout.Inert(path), named(path)
	}
	target := ""
	if permit != nil {
		target = permit.target
	} else if t, err := linkTarget(path); err == nil {
		target = t
	}
	if target == "" {
		return layout.Inert(path), named(path)
	}
	return layout.Inert(path) + " → " + layout.Inert(target), named(target)
}

// recordYes records, once a save given permit has landed at key, the
// user's yes to its read-only file or hard links (see writeReadOnly,
// writeLinked): later saves there don't ask again. Recorded only then,
// since a save refused because the file was replaced meanwhile would
// otherwise carry the yes over to a file it wasn't given for.
func (m *Model) recordYes(key string, permit *foundVersion) {
	if permit == nil {
		return
	}
	if permit.readOnly {
		m.writeReadOnly[key] = true
	}
	if permit.linked {
		m.writeLinked[key] = true
	}
}

// setRefusedStatus says why a save to path was refused (found, see
// foundVersion) and what to do. For a copy, "w" would ask about the
// session's own file, so it points at saving the copy again instead.
func (m *Model) setRefusedStatus(path string, found *foundVersion, copied bool) {
	why := "changed on disk"
	if found != nil && (found.changed || found.needsYes()) {
		why = refusalReason(found)
	}
	if copied {
		m.setStatus(statusError, "%s %s; the copy was not saved — w, then c, to save it there anyway or elsewhere", path, why)
		return
	}
	m.setStatus(statusError, "%s %s; edits kept, not saved — w to overwrite it or save a copy", path, why)
}

// refuseMaybeUTF16 says that nothing was saved into a file that may be
// UTF-16 (see csvindex.MaybeUTF16Error) and gives the command that converts
// it, at path. The footer's 48 columns for a status would cut the command,
// which would then do something else: it gets the whole line, with FILE for
// the name where that doesn't fit, or isn't there.
func (m *Model) refuseMaybeUTF16(from csvindex.Encoding, path string) {
	const refused = "not saved: "
	wordings := []string{refused + csvindex.ConvertCommand(from, "FILE"), refused + "convert it to UTF-8 first", "not saved"}
	if path != "" {
		command := csvindex.ConvertCommand(from, path)
		wordings = append([]string{refused + "looks like UTF-16; " + command, refused + command}, wordings...)
	}
	wordings = append([]string{wordings[0] + "  (if it is UTF-8: -encoding=utf8)"}, wordings...)
	m.setStatus(statusError, "%s", wordings[0])
	m.setWordings(wordings...)
}

// setWordings has the status just set take the whole footer, in the first
// of wordings that fits.
func (m *Model) setWordings(wordings ...string) {
	m.statusWordings = nil
	for _, w := range wordings {
		m.statusWordings = append(m.statusWordings, layout.Inert(w))
	}
}

// saveFailure is the footer's notice of a save of path, named name, that
// failed with err. The file goes first, as vim and nano put it: with
// several open, the one on screen may not be the one whose save failed.
// err's own "save <path>:" is dropped rather than said twice.
func saveFailure(name, path string, err error) string {
	if pe, ok := err.(*fs.PathError); ok && pe.Op == "save" && pe.Path == path {
		err = pe.Err
	}
	if why := fileFailure(err); why != "" {
		return fmt.Sprintf("%s: save failed: %s", name, why)
	}
	return fmt.Sprintf("%s: save failed: %v", name, err)
}

// fileFailure is why a save couldn't write its file, without the path of
// the temp file it writes, which pushed the reason out of the footer; "" for
// an error of what was to be written, which saving elsewhere gives too.
func fileFailure(err error) string {
	if errors.Is(err, csvindex.ErrMoved) || errors.Is(err, csvindex.ErrCutShort) {
		return ""
	}
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe) && (pe.Op == "open" || pe.Op == "createtemp"):
		return fmt.Sprintf("can't write in its folder: %v", pe.Err)
	case pe != nil:
		return pe.Err.Error()
	case errors.As(err, &le):
		return le.Err.Error()
	}
	return ""
}

// saveFailureName is what saveFailure calls path: its name only, as the
// whole path would push why the save failed out of an 80-column footer;
// with another file open of the same name (x/a.csv and y/a.csv), as
// many of the last parts of its path as tell the two apart (x/a.csv).
func (m *Model) saveFailureName(path string) string {
	for parts := 1; ; parts++ {
		name, whole := lastParts(path, parts)
		shared := false
		for _, other := range m.sheetNames { // the files' paths, if several
			if theirs, _ := lastParts(other, parts); other != path && theirs == name {
				shared = true
			}
		}
		if !shared || whole {
			return name
		}
	}
}

// lastParts is path's last n parts, the separators between them kept,
// and whether that is the whole path.
func lastParts(path string, n int) (string, bool) {
	end := len(path)
	for range n {
		end = strings.LastIndexAny(path[:end], pathSeparators)
		if end < 0 {
			return path, true
		}
	}
	return path[end+1:], false
}

// handleSaveResult is Update's saveResultMsg handling (see saveRunning
// for what Update does around it). Saves run one at a time, so results
// arrive in the order the saves ran.
func (m *Model) handleSaveResult(msg saveResultMsg) (tea.Model, tea.Cmd) {
	key := msg.req.key
	if msg.err != nil {
		if msg.req.toOpened {
			delete(m.failed, key) // "w" asks about the last failure
		}
		var maybe *csvindex.MaybeUTF16Error
		switch {
		case errors.As(msg.err, &maybe):
			path := m.savePath // "" for piped input
			if m.files != nil {
				path = m.files.Path(msg.req.owner)
			}
			m.refuseMaybeUTF16(maybe.From, path)
		case errors.Is(msg.err, ErrChangedOnDisk) || errors.Is(msg.err, ErrReadOnly) || errors.Is(msg.err, ErrHardLinked):
			// Under the file the save found: a symlink pointed elsewhere
			// since the save was asked for leads there now, and "w" asks
			// about the path under that file's key.
			if msg.found != nil && msg.found.target != "" {
				key = saveKey(msg.found.target)
			}
			m.conflicts[key] = true
			m.refused[key] = msg.found
			m.setRefusedStatus(msg.path, msg.found, !msg.req.toOpened && m.ownKey(msg.req.owner) != "")
		default:
			said := saveFailure(m.saveFailureName(msg.path), msg.path, msg.err)
			m.setStatus(statusError, "%s", said)
			if why := fileFailure(msg.err); why != "" && msg.req.toOpened {
				m.failed[key] = why
				m.setWordings(said+" — w to try again or save a copy", said+" — w: retry or copy", said)
			}
			if m.workbook != nil && errors.Is(msg.err, csvindex.ErrMoved) {
				// A workbook isn't reopened in the session (see reopen).
				changed := m.saveFailureName(msg.path) + ": not saved: changed by another program"
				m.setWordings(changed+" since it was opened — quit and open it again", changed+"; open it again", changed)
			}
		}
		// The buffers this save was for stay unsaved, even if their
		// overlay now matches what an earlier save wrote: that is no
		// longer what the file holds, or never got there.
		for sheet := range msg.saved {
			m.markUnsaved(sheet)
		}
		// Don't quit on a save that didn't actually happen — that's
		// exactly the data loss "w" at the quit prompt exists to
		// avoid. Leave dirty set so a plain "q" still asks again.
		return m, nil
	}
	if msg.written != "" {
		key = msg.written
	}
	m.savedPaths[key] = true
	m.recordYes(key, msg.req.permit)
	delete(m.conflicts, key)
	delete(m.refused, key)
	delete(m.failed, key)
	delete(m.openWith, msg.path)
	if msg.openWith != "" {
		m.openWith[msg.path] = msg.openWith
	}
	// A copy (c, to a path other than the buffer's own file) doesn't make
	// the buffer saved: its own file still doesn't hold the edits, and a
	// copy elsewhere can be replaced without this session noticing.
	copied := !msg.req.toOpened && m.ownKey(msg.req.owner) != ""
	if copied {
		m.setStatus(statusSuccess, "saved a copy to %s; %s still has unsaved edits", msg.path, m.filename)
		if msg.openWith != "" && msg.warn == nil {
			m.setStatus(statusError, "saved a copy to %s; open it with %s", msg.path, msg.openWith)
			m.setWordings(m.statusMsg, "copy saved; open it with "+msg.openWith)
		}
		if msg.warn != nil {
			m.setStatus(statusError, "saved a copy to %s, but %v", msg.path, msg.warn)
		}
	} else {
		m.setStatus(statusSuccess, "saved to %s", msg.path)
		if msg.openWith != "" && msg.warn == nil {
			m.setStatus(statusError, "saved to %s; open it with %s from now on", msg.path, msg.openWith)
			m.setWordings(m.statusMsg, "saved; open it with "+msg.openWith+" from now on", "saved; now needs "+msg.openWith)
		}
		if msg.warn != nil {
			m.setStatus(statusError, "saved to %s, but %v", msg.path, msg.warn)
		}
		// A workbook save covers every sheet (see startSaveWorkbook), a
		// CSV save only its own buffer; msg.saved lists exactly the
		// sheets the save wrote. Dirty is then recomputed against what
		// the file holds rather than cleared: an edit or U made while
		// the save ran leaves the screen differing from the file.
		for sheet, wrote := range msg.saved {
			m.saved[sheet] = wrote
			delete(m.mustSave, sheet)
			m.recomputeDirty(sheet)
		}
	}
	if !copied && !msg.workbook && msg.req.toOpened {
		m.saveEditsMadeMeanwhile(msg.req.owner)
	}
	// Another open file whose own file this save just replaced (a copy
	// saved over it) no longer has its saved edits there. One not opened
	// yet will be read as it is now.
	if !msg.workbook && m.files != nil {
		for sheet := range m.sheetNames {
			if _, wrote := msg.saved[sheet]; !wrote && m.ownKey(sheet) == key && m.files.Asked(sheet) {
				m.markUnsaved(sheet)
			}
		}
	}
	if msg.req.quit {
		if m.savesPending() > 0 {
			// Other saves are still waiting or writing; quit once they
			// finish (see quitWhenSaved) rather than end the program
			// under them.
			m.quitWhenSaved = true
			return m, nil
		}
		if m.anyDirty() {
			// "w" at the quit prompt only ever saves the sheet on
			// screen for a plain CSV (see startSave). Other sheets can
			// still hold edits banked in sheetDirty from an earlier
			// switch (see applySheet) — quitting now would discard
			// those silently, exactly what the dirty guard exists to
			// prevent, so stay open and say so instead. A copy's own
			// status already says why its sheet stays unsaved.
			if !copied {
				m.setStatus(statusSuccess, "saved; other %ss still have unsaved edits — switch to them and save before quitting", m.sheetKind())
			}
			return m, nil
		}
		if m.quitBlocked() {
			// Same as a q that waited (see Update's saveResultMsg).
			m.setStatus(statusNeutral, "saved; press q to quit")
			return m, nil
		}
		return m, tea.Quit
	}
	return m, nil
}

// saveEditsMadeMeanwhile queues a save of owner's buffer to its own
// file, which a save just replaced, when the buffer still differs from
// it: edits made while that save ran, which autosave skipped because the
// file was refused until the save (an "o") landed. It runs after the
// result is handled (see startNextSave), and before a quit waiting on
// this save, which then waits for it too (see savesPending).
func (m *Model) saveEditsMadeMeanwhile(owner int) {
	if m.workbook != nil || m.ownKey(owner) == "" {
		return
	}
	dirty := m.dirty
	if owner != m.sheetIndex {
		dirty = m.sheetDirty[owner]
	}
	if !dirty {
		return
	}
	path := m.savePath
	if m.files != nil {
		path = m.files.Path(owner)
	}
	key := saveKey(path)
	for _, q := range m.saveQueue {
		if q.owner == owner && q.key == key {
			// A save of it already waiting (an autosave, or another "o")
			// takes the buffer when it starts, these edits included.
			return
		}
	}
	m.saveQueue = append(m.saveQueue, saveRequest{owner: owner, path: path, key: key, toOpened: true})
}

// ownKey is the path (as saveKey) of the file buffer owner was opened
// from, or "" for one with no file of its own (piped input), every save
// of which counts. It is resolved now: a directory symlink on the path
// pointed elsewhere during the session is not supported (see
// docs/architecture.md).
func (m *Model) ownKey(owner int) string {
	switch {
	case m.files != nil && owner >= 0:
		return saveKey(m.files.Path(owner))
	case m.savePath != "":
		return saveKey(m.savePath)
	}
	return ""
}

// markUnsaved marks sheet's buffer as holding edits no file has (see
// mustSave).
func (m *Model) markUnsaved(sheet int) {
	m.mustSave[sheet] = true
	m.recomputeDirty(sheet)
}

// recomputeDirty sets sheet's dirty flag from its overlay against what
// was last saved, and mustSave.
func (m *Model) recomputeDirty(sheet int) {
	if sheet == m.sheetIndex {
		m.dirty = m.overlay.Changes(m.saved[sheet]) > 0 || m.mustSave[sheet]
		return
	}
	if ov, ok := m.sheetOverlays[sheet]; ok {
		m.sheetDirty[sheet] = ov.Changes(m.saved[sheet]) > 0 || m.mustSave[sheet]
	} else if m.mustSave[sheet] {
		m.sheetDirty[sheet] = true
	}
}

// saveRequest is a save asked for: of buffer owner (a sheet's index, or -1
// for a whole workbook) to path, with an optional permit (see
// saveJob.permit), and whether to quit once it lands (w at the quit
// prompt). Its contents are taken when it starts, not when asked for.
type saveRequest struct {
	owner  int
	path   string
	key    string
	permit *foundVersion
	quit   bool
	// toOpened is whether path was, when the save was asked for, the
	// file its owner opened: then that file is what the path must hold
	// (see saveJob.opened). Settled then rather than when the save starts,
	// since a directory symlink on the path can be pointed elsewhere
	// meanwhile, and the save would then have nothing to check against.
	toOpened bool
}

// startSave asks for the buffer on screen (every sheet, for a workbook)
// to be saved to path. It writes a fresh temp file in path's own directory
// and os.Rename's it into place rather than truncating path directly:
// path may be the file csvindex.File still has mmap'd, and truncating a
// file out from under a live mapping corrupts or crashes the whole
// program. Renaming instead leaves the old inode — and this session's
// mapping of it — untouched; only the directory entry moves, atomically,
// to the new content.
func (m *Model) startSave(path string) tea.Cmd {
	return m.requestSave(path, nil, false)
}

// startSaveWorkbook is startSave for a workbook session (tests call it by
// name).
func (m *Model) startSaveWorkbook(path string, permit *foundVersion) tea.Cmd {
	return m.requestSave(path, permit, false)
}

// requestSave asks for a save (see saveRequest) of the buffer on screen.
// Saves run one at a time: when one is running this one waits, joined
// with a waiting save of the same buffer to the same path if there is
// one (plain saves only: one with a permit or a quit stays its own), and
// returns nil; it starts when the running save's result is handled.
func (m *Model) requestSave(path string, permit *foundVersion, quit bool) tea.Cmd {
	owner := m.sheetIndex
	if m.workbook != nil {
		owner = -1
	}
	req := saveRequest{owner: owner, path: path, key: saveKey(path), permit: permit, quit: quit}
	req.toOpened = req.key == m.ownKey(owner)
	if m.saveRunning == nil {
		return m.runSave(req)
	}
	if n := len(m.saveQueue); n > 0 && permit == nil && !quit {
		last := m.saveQueue[n-1]
		if last.owner == owner && last.key == req.key && last.permit == nil && !last.quit {
			return nil
		}
	}
	m.saveQueue = append(m.saveQueue, req)
	return nil
}

// savesPending counts the save running and the ones waiting.
func (m *Model) savesPending() int {
	n := len(m.saveQueue)
	if m.saveRunning != nil {
		n++
	}
	return n
}

// startNextSave starts the first waiting save, if none is running.
func (m *Model) startNextSave() tea.Cmd {
	if m.saveRunning != nil || len(m.saveQueue) == 0 {
		return nil
	}
	req := m.saveQueue[0]
	m.saveQueue = m.saveQueue[1:]
	return m.runSave(req)
}

// runSave starts req's save, taking its owner's contents now.
func (m *Model) runSave(req saveRequest) tea.Cmd {
	m.saveRunning = &req
	m.saves.forget()
	if m.workbook != nil {
		return m.runSaveWorkbook(req)
	}
	file, overlay, headerRows, err := m.bufferOf(req.owner)
	if err != nil {
		return func() tea.Msg { return saveResultMsg{path: req.path, req: req, err: err} }
	}
	overlay = overlay.Clone()
	saved := map[int]*edits.Overlay{req.owner: overlay}
	job := saveJob{key: req.key, owner: req.owner, permit: req.permit, writeReadOnly: m.writeReadOnly[req.key], writeLinked: m.writeLinked[req.key], requested: req.path, detach: file.Detach}
	if m.files != nil {
		job.detach = m.files.Detach
	}
	if req.toOpened {
		job.opened = file.OpenedInfo()
	}
	saves := m.saves
	path := req.path
	own := req.toOpened || m.ownKey(req.owner) == "" // not a copy
	// Every data row in the file, not dataRowCount: that is how many rows
	// the current filter shows, and a save covers the whole file.
	headerRows = min(headerRows, file.RowCount()) // an empty file has no header either
	n := file.RowCount() - headerRows
	return func() tea.Msg {
		if !saves.begin() {
			return saveResultMsg{path: path, req: req, saved: saved, err: errSessionEnding}
		}
		defer saves.end()
		dest, err := linkTarget(path)
		if err != nil {
			return saveResultMsg{path: path, req: req, saved: saved, err: err}
		}
		tmp, err := createSaveTemp(dest)
		if err != nil {
			return saveResultMsg{path: path, req: req, saved: saved, err: err}
		}
		tmpPath := tmp.Name()
		if err := writeBuffer(tmp, file, headerRows, n, overlay); err != nil {
			_ = tmp.Close()
			removeTemp(tmpPath)
			if errors.Is(err, csvindex.ErrMoved) || errors.Is(err, csvindex.ErrCutShort) {
				err = &fs.PathError{Op: "save", Path: path, Err: err}
			}
			return saveResultMsg{path: path, req: req, saved: saved, err: explainSaveError(err)}
		}
		found, warn, landed, err := saves.replace(tmp, dest, job)
		if err != nil {
			removeTemp(tmpPath)
			return saveResultMsg{path: path, req: req, saved: saved, err: err, found: found}
		}
		if own {
			saves.holds(saved)
		}
		return saveResultMsg{path: path, req: req, saved: saved, warn: warn, written: landed, openWith: file.OpenWith(dest)}
	}
}

// writeBuffer writes a CSV buffer to w as a save does. The error is
// file.LostRows if the rows can't be read any more.
func writeBuffer(w io.Writer, file *csvindex.File, headerRows, dataRows int, overlay *edits.Overlay) error {
	// Asked before too, not to write gigabytes for nothing.
	if file.Moved() {
		return file.LostRows()
	}
	// Reproduce the source's framing around the rows: a UTF-8 BOM up
	// front if it had one. The rows come in the source's own encoding
	// (see edits.WriteCSV), so a save changes only edited cells and not
	// how the file itself is framed.
	if preamble := file.Preamble(); preamble != nil {
		if _, err := w.Write(preamble); err != nil {
			return err
		}
	}
	if err := edits.WriteCSV(w, file, headerRows, dataRows, overlay); err != nil {
		// The rows past the cut can't be read: WriteCSV says only
		// which one it stopped at. It can stop at an edited row before
		// the cut too, one written over so that it splits differently,
		// so look for the cut first.
		file.HasRow(file.RowCount() - 1)
		if isCut(file) {
			return file.LostRows()
		}
		return err
	}
	if file.Moved() {
		return file.LostRows()
	}
	return nil
}

// bufferOf is sheet's file, overlay and header row count: the screen's
// for the sheet on screen, or what applySheet banked for another open file
// (a save asked for there may start after a switch).
func (m *Model) bufferOf(sheet int) (file *csvindex.File, overlay *edits.Overlay, headerRows int, err error) {
	if sheet == m.sheetIndex {
		return m.file, m.overlay, m.headerRows, nil
	}
	if m.files == nil {
		return nil, nil, 0, fmt.Errorf("sheet %d is not on screen", sheet)
	}
	f, ready, err := m.files.Sheet(sheet)
	if err != nil {
		return nil, nil, 0, err
	}
	if !ready {
		return nil, nil, 0, fmt.Errorf("%s is not open", m.files.Path(sheet))
	}
	overlay, ok := m.sheetOverlays[sheet]
	if !ok {
		overlay = edits.New()
	}
	headerRows = 1
	if m.files.NoHeader(sheet) {
		headerRows = 0
	}
	return f, overlay, headerRows, nil
}

// explainSaveError names the cell a save failed on, as a cell reference
// ("cell B2: ..."), and puts a hint first for a value that needs a
// different -encoding. Every other startSave failure (temp-file creation,
// rename) is left as-is: those are genuine I/O errors whose message is
// already the useful part.
func explainSaveError(err error) error {
	var cellErr *edits.CellError
	if errors.As(err, &cellErr) {
		if ref, refErr := xlsxindex.CellRef(cellErr.Col, cellErr.Row, 0); refErr == nil {
			err = fmt.Errorf("cell %s: %w", ref, cellErr.Err)
		}
	}
	// The hint comes first so a narrow footer, which cuts the end off,
	// still shows it.
	var other *csvindex.OtherBytesError
	if errors.As(err, &other) {
		return fmt.Errorf("needs -encoding=sjis/utf8: %w", err)
	}
	return err
}

// runSaveWorkbook rewrites the whole xlsx workbook backing m.workbook to
// req.path, applying every sheet's overlay (the current one, plus
// whatever's banked in sheetOverlays from switching away — see applySheet)
// rather than just the sheet on screen (see xlsxindex.Workbook.Save's doc
// for why). It follows the same temp-file-then-rename pattern as startSave.
func (m *Model) runSaveWorkbook(req saveRequest) tea.Cmd {
	wb := m.workbook
	headerRows := m.headerRows
	overlays := make(map[int]*edits.Overlay, len(m.sheetOverlays)+1)
	for i, ov := range m.sheetOverlays {
		overlays[i] = ov.Clone()
	}
	overlays[m.sheetIndex] = m.overlay.Clone()
	shown, names := m.sheetIndex, m.sheetNames
	job := saveJob{key: req.key, owner: -1, permit: req.permit, writeReadOnly: m.writeReadOnly[req.key], writeLinked: m.writeLinked[req.key], requested: req.path}
	if req.toOpened {
		job.opened = wb.OpenedInfo()
	}
	saves := m.saves
	path := req.path
	return func() tea.Msg {
		if !saves.begin() {
			return saveResultMsg{path: path, req: req, saved: overlays, err: errSessionEnding}
		}
		defer saves.end()
		dest, err := linkTarget(path)
		if err != nil {
			return saveResultMsg{path: path, req: req, saved: overlays, err: err}
		}
		tmp, err := createSaveTemp(dest)
		if err != nil {
			return saveResultMsg{path: path, req: req, saved: overlays, err: err}
		}
		tmpPath := tmp.Name()
		if err := wb.Save(tmp, overlays, headerRows); err != nil {
			_ = tmp.Close()
			removeTemp(tmpPath)
			var text *xlsxindex.UnsavableTextError
			if errors.As(err, &text) && text.Sheet != shown {
				text.Ref = names[text.Sheet] + "!" + text.Ref
			}
			return saveResultMsg{path: path, req: req, saved: overlays, err: err}
		}
		found, warn, landed, err := saves.replace(tmp, dest, job)
		if err != nil {
			removeTemp(tmpPath)
			return saveResultMsg{path: path, req: req, saved: overlays, err: err, found: found}
		}
		if req.toOpened {
			saves.holds(overlays)
		}
		return saveResultMsg{path: path, req: req, workbook: true, saved: overlays, warn: warn, written: landed}
	}
}

// startSearchEntry opens the "/" (forward) or "?" (backward) prompt — or
// arranges for it to open once indexing finishes, in whichever direction
// was requested — see searchPending's doc.
func (m *Model) startSearchEntry(forward bool) tea.Cmd {
	m.searchEntryForward = forward
	if !m.file.Indexed() {
		m.searchPending = true
		m.setStatus(statusNeutral, "still indexing; search will open once ready")
		return nil
	}
	if m.searching {
		m.setStatus(statusNeutral, busySearching)
		return nil
	}
	m.searchPending = false
	m.input = newInput()
	if forward {
		m.input.Prompt = "/"
	} else {
		m.input.Prompt = "?"
	}
	m.mode = modeSearch
	return m.input.Focus()
}

func (m *Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		return m, nil
	case "enter":
		query := m.input.Value()
		m.mode = modeNormal
		if query == "" {
			return m, nil
		}
		re, err := m.compileSearchPattern(query)
		if err != nil {
			m.setStatus(statusError, "invalid pattern: %v", err)
			return m, nil
		}
		forward := m.searchEntryForward
		m.startJob(searchJob)
		m.searching = true
		m.searchQuery = query
		m.searchRe = re
		m.searchForward = forward
		return m, m.startSearch(re, query, forward)
	}
	return m, m.updatePrompt(msg)
}

// searchAgain repeats the last confirmed query, matching less/vi's 'n'
// (forward=true) and 'N' (forward=false): it continues from just past the
// cursor in the given direction, so repeat presses keep advancing instead
// of re-landing on the same match.
func (m *Model) searchAgain(forward bool) tea.Cmd {
	if m.searchQuery == "" {
		m.setStatus(statusNeutral, "no previous search")
		return nil
	}
	if !m.file.Indexed() {
		m.setStatus(statusNeutral, "still indexing; can't search yet")
		return nil
	}
	if m.searching {
		m.setStatus(statusNeutral, busySearching)
		return nil
	}
	m.startJob(searchJob)
	m.searching = true
	return m.startSearch(m.searchRe, m.searchQuery, forward)
}

// compileSearchPattern compiles query into a regexp, folding in a leading
// "(?i)" when caseInsensitive is set (-i) so the whole session's searches
// fold case, matching csvlens's own -i flag. query itself is a real regexp
// pattern, not a literal string escaped first: this is closer to real
// less/vi, where "/" is inherently regex, than the plain substring match
// this used to be.
func (m *Model) compileSearchPattern(query string) (*regexp.Regexp, error) {
	pattern := query
	if m.caseInsensitive {
		pattern = "(?i)" + pattern
	}
	return regexp.Compile(pattern)
}

// isPlainLiteral reports whether pattern has no regex metacharacters at
// all — the condition under which File.RawContains's cheap literal-byte
// substring pre-filter (see findMatch's doc) is still valid. A pattern
// with metacharacters can't be pre-filtered that way (bytes.Contains has
// no notion of ".", "+", character classes, etc.), and neither can a
// case-insensitive match (bytes.Contains is byte-for-byte, with no case
// folding) — both fall back to a full decode-and-regexp-match on every
// row instead.
func isPlainLiteral(pattern string) bool {
	return regexp.QuoteMeta(pattern) == pattern
}

// startSearch dispatches an async scan of every data row for re, starting
// at display position from and wrapping around once, in display order —
// i.e. honoring the current filter/sort (order), since that's the order
// the user is actually looking at. It's async for the same reason sorting
// is (see extractSortKeys's doc): scanning a huge file must not block the
// UI goroutine. Unlike sort's key extraction, though, a match can be in any
// column, so each row needs a full File.Row decode rather than a single
// FieldAt — there's no way to search one column's worth of value only.
// Matching is against the file's own content, not unsaved overlay edits:
// edits.Overlay isn't safe for concurrent access from this background
// goroutine while the main loop can mutate it via 'e'.
func (m *Model) startSearch(re *regexp.Regexp, query string, forward bool) tea.Cmd {
	j := m.jobs[searchJob]
	file := m.file
	n := m.dataRowCount()
	order := m.order
	headerRows := m.headerRows
	plain := isPlainLiteral(query) && !m.caseInsensitive
	fromRow, fromCol := m.row, m.col
	edited, ready := m.scanEdits()
	if !ready {
		return m.waitForPreview(m.viewGen, unlessStopped(j, func() tea.Cmd { return m.startSearch(re, query, forward) }))
	}
	gen := m.viewGen
	return func() tea.Msg {
		row, col, wrapped := findMatch(j, file, edited, n, order, headerRows, re, query, plain, forward, fromRow, fromCol)
		return searchResultMsg{gen: gen, job: j, query: query, foundRow: row, foundCol: col, wrapped: wrapped, fromRow: fromRow, fromCol: fromCol}
	}
}

// findMatch scans up to n rows starting at display position from and
// moving forward or backward, wrapping around once, returning the display
// position and column of the first row whose field matches re, and
// whether reaching it required wrapping past the end (or start, searching
// backward) of the file. Returns row=-1 if no row matches. The rows are
// looked at on several goroutines (see parallel.First).
//
// File.RawContains is checked first as a cheap pre-filter, but only when
// plain is true (see isPlainLiteral's doc) — a rare query against a huge
// file means fully CSV-decoding (File.Row) many rows that don't match
// along the way, and that decode — not the match itself — is what
// dominates the scan on a real CSV in the wild, where a single row can be
// hundreds of KB. RawContains needs no such decode, so a non-matching row
// costs a plain byte scan instead. It can false-positive (see its doc), so
// a raw hit still goes through the real Row decode below to confirm before
// being reported as a match; it can never false-negative, so no genuine
// match is ever skipped by relying on it. When plain is false (the pattern
// has regex metacharacters, or the search is case-insensitive), there's no
// way to pre-filter on raw bytes at all, so every row goes straight to a
// full decode.
func findMatch(j *job, file *csvindex.File, edited *edits.Overlay, n int, order rowOrder, headerRows int, re *regexp.Regexp, query string, plain bool, forward bool, fromRow, fromCol int) (row, col int, wrapped bool) {
	if n == 0 {
		return -1, -1, false
	}
	var queryBytes []byte
	if plain {
		queryBytes = []byte(query)
	}
	dir := 1
	if !forward {
		dir = -1
	}
	start := wrapIndex(fromRow, n)
	// One full cycle over every cell, starting just past (fromRow, fromCol)
	// in the search direction: the rest of the start row, every other row,
	// then the start row again up to and including the starting cell, so a
	// search whose only match is the cursor's own cell ends back on it.
	step, col, ok := parallel.First(n+1, j.stopped, func(step int) (int, bool) {
		pos := wrapIndex(start+step*dir, n)
		lo, hi := 0, math.MaxInt
		switch {
		case step == 0 && forward:
			lo = fromCol + 1
		case step == 0:
			hi = fromCol - 1
		case step == n && forward:
			hi = fromCol
		case step == n:
			lo = fromCol
		}
		if lo > hi {
			return -1, false
		}
		dr := order.at(pos)
		c := -1
		if edited.HasRow(dr) {
			c = editedRowMatchIn(file, edited, dr, headerRows, re.Match, lo, hi, forward)
		} else if !plain || file.RawContains(dr+headerRows, queryBytes) {
			c = rawRowMatchIn(file, dr+headerRows, re.Match, lo, hi, forward)
		}
		return c, c >= 0
	})
	if !ok {
		return -1, -1, false
	}
	pos := wrapIndex(start+step*dir, n)
	return pos, col, step == n || (forward && pos < start) || (!forward && pos > start)
}

// rawRowMatchIn returns the column in [lo, hi] of file row fileRow whose
// value matches: the leftmost one searching forward, the rightmost one
// searching backward. -1 if none does.
func rawRowMatchIn(file *csvindex.File, fileRow int, match func([]byte) bool, lo, hi int, forward bool) int {
	found := -1
	file.FieldsFunc(fileRow, func(c int, value []byte) bool {
		if c > hi {
			return false
		}
		if c >= lo && match(value) {
			found = c
			return !forward // backward keeps looking for a later column
		}
		return true
	})
	return found
}

// editedRowMatch returns the first column of data row dr, with its edits
// applied, whose value matches, or -1. The scans' fast paths match the
// file's raw bytes, which don't hold the edits; a row with edits is
// decoded and checked here instead, so what they find agrees with the
// screen.
func editedRowMatch(file *csvindex.File, edited *edits.Overlay, dr, headerRows int, match func([]byte) bool) int {
	return editedRowMatchIn(file, edited, dr, headerRows, match, 0, math.MaxInt, true)
}

// editedRowMatchIn is rawRowMatchIn for a row with edits: its edited
// values, columns [lo, hi], leftmost match forward or rightmost backward.
// The other cells are matched where they are in the file, as
// rawRowMatchIn does: one can be hundreds of MB.
func editedRowMatchIn(file *csvindex.File, edited *edits.Overlay, dr, headerRows int, match func([]byte) bool, lo, hi int, forward bool) int {
	return editedCellMatchIn(file, edited, dr, headerRows, func(_ int, value []byte) bool { return match(value) }, lo, hi, forward)
}

// editedCellMatchIn is editedRowMatchIn for a match that depends on the
// column too.
func editedCellMatchIn(file *csvindex.File, edited *edits.Overlay, dr, headerRows int, match func(col int, value []byte) bool, lo, hi int, forward bool) int {
	found, width := -1, 0
	// check matches one column and reports whether to go on to the next.
	check := func(c int, value []byte) bool {
		if c > hi {
			return false
		}
		if v, ok := edited.Get(dr, c); ok {
			value = []byte(v)
		}
		if c >= lo && match(c, value) {
			found = c
			return !forward
		}
		return true
	}
	ok := file.FieldsFunc(dr+headerRows, func(c int, value []byte) bool {
		width = c + 1
		return check(c, value)
	})
	if !ok {
		return -1
	}
	if forward && found >= 0 {
		return found
	}
	// Past the row's end are the cells an edit added, with the empty ones
	// between (see edits.Overlay.Apply).
	for c := width; c < edited.Width(dr) && check(c, nil); c++ {
	}
	return found
}

// editedRowMatches is editedRowMatch for a filter, which only needs to
// know whether any column matched.
func editedRowMatches(file *csvindex.File, edited *edits.Overlay, dr, headerRows int, match func(col int, value []byte) bool) bool {
	return editedCellMatchIn(file, edited, dr, headerRows, match, 0, math.MaxInt, true) >= 0
}

// wrapIndex is i mod n, always in [0, n) even for negative i — Go's % keeps
// the dividend's sign, which would send a backward scan below zero.
func wrapIndex(i, n int) int {
	return ((i % n) + n) % n
}

// filterPrompt renders the "&" prompt's leading marker for extended's two
// states, shared by startFilterEntry/handleFilterKey (the live prompt) and
// the footer's echo of the active filter, so both always agree with each
// other about what mode is in effect. "&/" pairs visually with "/" search,
// since extended mode is what brings regex matching to the filter too.
func filterPrompt(extended bool) string {
	if extended {
		return "&/"
	}
	return "&"
}

// filterPromptHint returns a trailing discoverability nudge for the "&"
// prompt, worded for whichever direction Tab would currently take — the
// segment this effectively stands in for while the prompt has taken over
// the footer's one line (see promptOpen in View). Dropped entirely
// (returns "") if it wouldn't fit next to the prompt's own text, the same
// lowest-priority treatment fitFooter gives "[H]" in the normal footer — a
// query long enough to crowd it out is more important to keep visible than
// the hint.
func filterPromptHint(input textinput.Model, extended bool, width int) string {
	// Names the actual capability (comparisons, regex), not just that
	// "advanced" exists — the point is letting someone who doesn't already
	// know this feature exists recognize it's what they want, not just
	// that pressing Tab does *something*.
	msg := "tab for >,<,=,regex filter"
	if extended {
		msg = "tab for plain filter"
	}
	// Right-aligned to width, like the normal footer's position pin —
	// pinned to a fixed spot rather than immediately trailing the typed
	// text, so it doesn't visibly slide rightward with every keystroke
	// (which reads as though typing is somehow moving or "doing"
	// something on its own). Padding is computed from the plain message,
	// not the styled one: hintStyle.Render wraps it in ANSI escapes,
	// which layout.Width (built for raw cell content) would count as
	// ordinary runes and so over-measure by however many escape-code
	// bytes got added.
	// used is an estimate, not input.View()'s literal output: even with
	// SetVirtualCursor(false), textinput.Model.View() renders one column
	// wider than Prompt+Value alone (a reserved cursor cell) — measured
	// directly, not documented, so the "-1" below is a safety margin
	// rather than a derived constant. Getting this wrong undercounts the
	// line's real width, and the terminal silently drops whatever falls
	// past the pane's right edge instead of wrapping — the padding still
	// gets computed and written, it just doesn't reach the exact column
	// the math intended (see TestFilterPromptHint_FitsPaneWidth, which
	// pins this against tmux's actual rendered width from before this
	// margin existed).
	used := layout.Width(input.Prompt) + layout.Width(input.Value()) + 1
	gap := width - used - layout.Width(msg)
	if gap < 2 {
		return ""
	}
	return strings.Repeat(" ", gap) + hintStyle.Render(msg)
}

// searchPromptHint is filterPromptHint's counterpart for the "/"/"?"
// prompts — same right-aligned, hintStyle, width-drop-if-tight treatment.
// The forward ("/") case points toward "&" rather than explaining "/"
// itself: a search is already self-explanatory once you're typing into it,
// but a "/" user narrowing down to a subset of rows may not know "&" exists
// as the more direct way to do exactly that (filtering, rather than
// jumping the cursor match by match) — the same discoverability gap
// filterPromptHint closes for the reverse direction (its own "tab for ...
// filter" wording assumes you already found "&"). The backward ("?") case
// instead points toward "H", since "?" doubling as backward-search rather
// than help (as it does in many other tools) is the one thing about it
// that isn't already self-explanatory.
func searchPromptHint(input textinput.Model, forward bool, width int) string {
	msg := "& to filter"
	if !forward {
		msg = "H for help"
	}
	used := layout.Width(input.Prompt) + layout.Width(input.Value()) + 1
	gap := width - used - layout.Width(msg)
	if gap < 2 {
		return ""
	}
	return strings.Repeat(" ", gap) + hintStyle.Render(msg)
}

// startFilterEntry opens the "&" prompt (mirrors startSearchEntry), used to
// narrow the visible rows down to those matching a substring anywhere in
// the row — less's own "&pattern" convention. Pre-fills the prompt with
// the currently active filter query (if any), so re-pressing "&" to edit
// or clear it doesn't require retyping it from scratch, and resumes it in
// whichever mode (plain/extended) that filter was last confirmed in.
func (m *Model) startFilterEntry() tea.Cmd {
	if !m.file.Indexed() {
		m.setStatus(statusNeutral, "still indexing; can't filter yet")
		return nil
	}
	if m.refuseTooManyRows("filter") {
		return nil
	}
	if m.filtering {
		m.setStatus(statusNeutral, busyFiltering)
		return nil
	}
	m.input = newInput()
	m.filterPromptExtended = m.filterExtended
	m.input.Prompt = filterPrompt(m.filterPromptExtended)
	m.input.SetValue(m.filterQuery)
	m.mode = modeFilter
	return m.input.Focus()
}

// handleFilterKey handles keys typed at the "&" prompt. Tab toggles
// extended mode (comparison operators / regex, see splitFilterOperator)
// without touching the typed query — a lightweight mode switch in the
// spirit of qsv lens's Tab-driven UX (see AGENTS.md's competitive
// research). Confirming a non-empty query dispatches an async scan
// (startFilterScan); confirming an empty query explicitly clears any
// active filter instead, restoring every row — matching less's own "&"
// with an empty pattern.
func (m *Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		return m, nil
	case "tab":
		m.filterPromptExtended = !m.filterPromptExtended
		m.input.Prompt = filterPrompt(m.filterPromptExtended)
		return m, nil
	case "enter":
		query := m.input.Value()
		extended := m.filterPromptExtended
		m.mode = modeNormal
		if query == "" {
			m.rowsChanged()
			m.order.filter = nil
			m.filterQuery = ""
			m.filterExtended = false
			m.resetSortAndCursor()
			// Removing a filter changes the universe just as much as
			// applying one does (see filterResultMsg), so a sum computed
			// over the filtered rows can't survive as though it described
			// the whole file.
			m.sumCol = -1
			return m, nil
		}
		// A leading comparison operator (extended mode only) is matched
		// without regex; anything else in extended mode is compiled as a
		// real regexp up front, the same way "/" search validates it,
		// so a typo reports "invalid pattern" instead of silently
		// matching nothing.
		var re *regexp.Regexp
		if extended {
			if _, _, ok := splitFilterOperator(query); !ok {
				var err error
				re, err = m.compileSearchPattern(query)
				if err != nil {
					m.setStatus(statusError, "invalid pattern: %v", err)
					return m, nil
				}
			}
		}
		// The filter would drop their results (see filterResultMsg).
		m.stopRowScans()
		m.startJob(filterJob)
		m.filtering = true
		return m, m.startFilterScan(query, extended, re)
	}
	return m, m.updatePrompt(msg)
}

// filterResultMsg reports an async row-filter scan's outcome: rows is
// every data-row index (in ascending file order) whose row matched query
// anywhere in its fields — becoming the new rowOrder.filter. extended
// records which mode produced rows, so the Update handler can restore it
// alongside query (see filterPrompt).
type filterResultMsg struct {
	gen      int // sheetGen when the job started
	job      *job
	query    string
	extended bool
	rows     []uint32
	err      error // no rows then
}

// startFilterScan dispatches an async scan of the entire (unfiltered) file
// for query — mirroring startSearch's async-dispatch rationale, scanning a
// huge file must not block the UI goroutine. It always scans every data
// row from scratch, never composing with a currently active filter: a new
// filter query replaces the previous one rather than narrowing it further
// (see handleFilterKey and the filterResultMsg Update case, which also
// clears any active sort — its permutation's indices were computed over
// the old, wider universe). re is non-nil only when extended is true and
// query itself is being matched as a regex rather than a comparison
// expression (see handleFilterKey).
func (m *Model) startFilterScan(query string, extended bool, re *regexp.Regexp) tea.Cmd {
	j := m.jobs[filterJob]
	file := m.file
	headerRows := m.headerRows
	n := max(m.file.RowCount()-headerRows, 0)
	edited, ready := m.scanEdits()
	if !ready {
		return m.waitForPreview(-1, unlessStopped(j, func() tea.Cmd { return m.startFilterScan(query, extended, re) }))
	}
	numbers := m.scanNumbers()
	gen := m.sheetGen
	return func() tea.Msg {
		if extended && re == nil { // it compares
			if err := numbers.read(j.stopped); err != nil {
				return filterResultMsg{gen: gen, job: j, err: err}
			}
		}
		rows := filterRows(j, file, edited, numbers, n, headerRows, query, extended, re)
		return filterResultMsg{gen: gen, job: j, query: query, extended: extended, rows: rows}
	}
}

// filterOperators are the comparison prefixes an extended filter query may
// start with — vex-tui's own filter syntax, folded in here as an opt-in
// alternative to plain substring matching (see splitFilterOperator).
// Longest first so ">=" isn't mistaken for a lone ">" prefix.
var filterOperators = [...]string{">=", "<=", ">", "<", "="}

// splitFilterOperator reports whether query starts with one of
// filterOperators, and if so, the operator and the trimmed operand after
// it. ok is false when query has no recognized operator prefix, meaning
// extended mode should fall back to treating the whole query as a regexp
// instead (see handleFilterKey).
func splitFilterOperator(query string) (op, operand string, ok bool) {
	for _, o := range filterOperators {
		if strings.HasPrefix(query, o) {
			return o, strings.TrimSpace(query[len(o):]), true
		}
	}
	return "", "", false
}

// matchFilterOperator evaluates field against op/operand (from
// splitFilterOperator). field is trimmed first: real fixed-width source
// data pads a field with trailing spaces (e.g. testdata/KEN_ALL.CSV's old
// 5-digit postal code column stores "060" as `"060  "`), and
// strconv.ParseFloat rejects any whitespace rather than ignoring it, so an
// untrimmed field would silently fail to parse as a number at all and fall
// through to the "=" case's exact-match branch, where the padding then
// keeps it from matching there either — "=060" would report no rows even
// though the column visibly reads "060". The four ordering operators
// require both sides to parse as numbers and are false otherwise (a
// comparison against text is meaningless); "=" additionally falls back to
// a case-insensitive exact match (also against the trimmed field) when
// either side doesn't parse, since equality is still meaningful for text
// (mirroring vex-tui's own fallback for "=").
func matchFilterOperator(field, op, operand string) bool {
	// parseNumericField, not a bare strconv.ParseFloat, on both sides: a
	// thousands-grouped field like "1,000" (see parseNumericField's doc)
	// needs the same treatment whether it's the field being tested or the
	// operand typed after the operator (so "=1000" matches a field that
	// reads "1,000", and vice versa) — matching computeSum's own fix for
	// the identical formatting quirk.
	_, actualOK := parseNumericField(field)
	_, targetOK := parseNumericField(operand)
	if !actualOK || !targetOK {
		// The exact-match fallback is deliberately just whitespace-
		// trimmed, not comma-stripped: unlike the numeric comparison
		// above, this is a literal text equality check (e.g. for a
		// non-numeric column), where silently treating "1,000" and
		// "1000" as the same string would be a different, broader
		// change in meaning than tolerating a number format.
		return op == "=" && strings.EqualFold(strings.TrimSpace(field), strings.TrimSpace(operand))
	}
	return holds(op, sortview.CompareNumbers(field, operand))
}

// holds reports whether op is true of two numbers that compare as c.
func holds(op string, c int) bool {
	switch op {
	case ">=":
		return c >= 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	case "<":
		return c < 0
	default: // "="
		return c == 0
	}
}

// filterRows scans all n data rows for a match anywhere in their fields,
// split across workers via parallel.Map: each worker appends only to
// a slice of its own (no shared mutable state, so no lock needed
// mid-scan), and concatenating the slices in the order of their ranges
// yields a correctly globally-ordered (ascending file order) result.
//
// Plain (non-extended) mode matches query as a literal substring, with the
// same RawContains-pre-filter-then-Row-decode two-step findMatch's doc
// explains for search. Extended mode always decodes the row first — the
// pre-filter is a raw byte scan with no notion of "greater than" or regex
// metacharacters, the same reasoning isPlainLiteral applies to search —
// and then matches each field either against re (regex; re != nil) or, if
// re is nil, against a comparison expression via
// splitFilterOperator/matchFilterOperator.
func filterRows(j *job, file *csvindex.File, edited *edits.Overlay, numbers cellNumbers, n, headerRows int, query string, extended bool, re *regexp.Regexp) []uint32 {
	if n == 0 {
		return []uint32{}
	}

	var op, operand string
	var hasOp bool
	if extended && re == nil {
		op, operand, hasOp = splitFilterOperator(query)
	}
	queryBytes := []byte(query)

	fieldMatches := func(row, col int, value []byte) bool {
		switch {
		case re != nil:
			return re.Match(value)
		case hasOp:
			return numbers.match(row, col, string(value), op, operand)
		default:
			return bytes.Contains(value, queryBytes)
		}
	}

	results := parallel.Map(n, func(start, end int) []uint32 {
		var local []uint32
		for i := start; i < end && !j.stopped(); i++ {
			if edited.HasRow(i) {
				if editedRowMatches(file, edited, i, headerRows, func(col int, value []byte) bool { return fieldMatches(i, col, value) }) {
					local = append(local, uint32(i))
				}
				continue
			}
			if !extended && !file.RawContains(i+headerRows, queryBytes) {
				continue
			}
			matched := false
			file.FieldsFunc(i+headerRows, func(col int, value []byte) bool {
				if fieldMatches(i, col, value) {
					matched = true
					return false
				}
				return true
			})
			if matched {
				local = append(local, uint32(i))
			}
		}
		return local
	})

	// Deliberately non-nil even when nothing matches: rowOrder.filter uses
	// nil as its own "no filter active at all" sentinel (see its doc), so
	// a genuinely empty *result* (a query that matches zero rows) has to
	// stay distinguishable from that — otherwise filtering down to zero
	// rows would look identical to no filter being active, and the full,
	// unfiltered row count would silently come back instead.
	rows := []uint32{}
	for _, local := range results {
		rows = append(rows, local...)
	}
	return rows
}

// refuseTooManyRows says so and reports true when the file has more data
// rows than a rowOrder can number (see maxOrderRows). An error, so that a
// column profile on the footer line doesn't hide it (see renderFooter).
func (m *Model) refuseTooManyRows(action string) bool {
	if int64(m.file.RowCount()-m.headerRows) <= m.maxOrderRows {
		return false
	}
	m.setStatus(statusError, "too many rows to %s", action)
	return true
}

// toggleSort cycles the current column through ascending, descending, and
// unsorted, per AGENTS.md's three-state design. Switching to a different
// column always starts at ascending.
func (m *Model) toggleSort() tea.Cmd {
	if !m.file.Indexed() {
		m.setStatus(statusNeutral, "still indexing; can't sort yet")
		return nil
	}
	if m.refuseTooManyRows("sort") {
		return nil
	}
	if m.sorting {
		m.setStatus(statusNeutral, busySorting)
		return nil
	}

	col := m.col
	next := sortview.Asc
	if m.sortCol == col {
		switch m.sortDir {
		case sortview.Asc:
			next = sortview.Desc
		case sortview.Desc:
			next = sortview.None
		}
	}

	if next == sortview.None {
		m.sortCol = -1
		m.sortDir = sortview.None
		m.order.sort = nil
		m.reordered()
		return nil
	}
	m.startJob(sortJob)
	m.sorting = true
	return m.startSort(col, next)
}

func (m *Model) startSort(col int, dir sortview.Order) tea.Cmd {
	j := m.jobs[sortJob]
	file := m.file
	n := m.dataRowCount()
	headerRows := m.headerRows
	universe := m.order.filter
	edited, ready := m.scanEdits()
	if !ready {
		return m.waitForPreview(m.viewGen, unlessStopped(j, func() tea.Cmd { return m.startSort(col, dir) }))
	}
	numbers := m.scanNumbers()
	freeMemory := m.freeMemory
	gen := m.viewGen
	return func() tea.Msg {
		var failed error
		order, ok := sortWithin(freeMemory, n, func(giveUp *atomic.Bool) []uint32 {
			if failed = numbers.read(func() bool { return j.stopped() || giveUp.Load() }); failed != nil {
				return nil
			}
			keys := extractSortKeys(j, giveUp, file, edited, numbers, universe, n, col, headerRows)
			numeric := sortview.LooksNumeric(keys)
			if !numeric && numbers.sheet != nil {
				// Texts among them: all by what they show.
				keys = extractSortKeys(j, giveUp, file, edited, cellNumbers{}, universe, n, col, headerRows)
			}
			if giveUp.Load() {
				return nil
			}
			return sortview.Compute(n, keys, dir, numeric, j.stopped)
		})
		return sortResultMsg{gen: gen, job: j, col: col, dir: dir, order: order, noRoom: !ok, err: failed}
	}
}

// extractSortKeys reads column col from every one of the n rows in the
// current universe (every data row if universe is nil, or however many
// survived an active filter — see rowOrder), i.e. file rows
// universe[i]+headerRows for each i in [0,n) (or i+headerRows directly
// when universe is nil — see Model.headerRows's doc). It uses File.FieldAt
// rather than File.Row so that, on a wide file, extracting one column's
// worth of sort keys doesn't pay to decode every other column of every row
// too — on this project's own real-world sample data (several million
// rows, ~100 columns) that dwarfed the cost of the sort itself. The
// extraction is also split across worker goroutines, each owning a
// disjoint slice of keys — see parallel.Chunks for the fan-out shape and
// why one CPU is left for bubbletea's renderer.
func extractSortKeys(j *job, giveUp *atomic.Bool, file *csvindex.File, edited *edits.Overlay, numbers cellNumbers, universe []uint32, n, col, headerRows int) []string {
	keys := make([]string, n)
	parallel.Chunks(n, func(start, end int) {
		for i := start; i < end && !j.stopped() && !giveUp.Load(); i++ {
			dr := universeRow(universe, i)
			v, ok := edited.Get(dr, col)
			if !ok {
				v, _ = file.FieldAt(dr+headerRows, col)
			}
			if number, _, ok := numbers.at(dr, col); ok {
				v = strconv.FormatFloat(number, 'g', -1, 64)
			}
			keys[i] = v
		}
	})
	return keys
}

// sumColType classifies a column for display purposes, mirroring the
// classic spreadsheet column-profile report: fully-parseable-as-numbers
// gets arithmetic, everything else gets a peek at what's actually in
// there.
type sumColType int

const (
	sumColText   sumColType = iota // no value parsed as a number
	sumColNumber                   // every non-null value parsed as a number
	sumColMixed                    // some, but not all, non-null values parsed as a number
)

// sumStats is the outcome of an async column-profile scan (toggleSum).
// nonNull applies to every column regardless of type. sum/avg/min/max are
// only meaningful when colType is sumColNumber (or sumColMixed, over just
// its numeric values). topValue/topCount — the most frequent value and how
// many times it occurs — are only computed for sumColText: a real report
// found the previous "e.g. a, b, c" sample list uninteresting for a column
// of addresses or emoji (any old few values, in row order, told the reader
// nothing), where "what value actually repeats, and how often" is real
// information. topCount <= 1 means nothing repeats at all (every value
// distinct), in which case topValue isn't shown — see sumFooterLine/
// renderHelpSumDetail.
type sumStats struct {
	nonNull, unique    int
	sum, avg, min, max float64
	whole              wholeStats
	colType            sumColType
	topValue           string
	topCount           int
	// uncounted is true when the values took too much memory to tell apart
	// (see valueRoom): unique and topValue are then not known.
	uncounted bool
}

// sumResultMsg reports an async column-sum scan's outcome for col.
type sumResultMsg struct {
	gen   int // viewGen when the job started
	job   *job
	col   int
	edits string // editsKey of the edits it counts
	err   error  // no stats then
	stats sumStats
}

// toggleSum computes (or clears) a sum/average/count for the current
// column, bound to 'S' (capital — lowercase 's' is already ToggleSort).
// Pressing it again on the same column clears the result rather than
// recomputing; moving to a different column also clears it (see
// handleKey's post-dispatch check) rather than auto-recomputing on every
// cursor move, matching sort's own "only recomputes on an explicit toggle"
// precedent and avoiding an expensive scan firing on every arrow key.
func (m *Model) toggleSum() tea.Cmd {
	if m.sumCol == m.col {
		m.sumCol = -1
		return nil
	}
	if !m.file.Indexed() {
		m.setStatus(statusNeutral, "still indexing; can't sum yet")
		return nil
	}
	if m.summing {
		m.setStatus(statusNeutral, busySumming)
		return nil
	}
	m.startJob(sumJob)
	m.summing = true
	return m.startSum(m.col)
}

// startSum dispatches an async sum/average/count scan of the current
// column over the current filtered universe (m.order.filter — nil if no
// filter is active, meaning every data row) — deliberately not
// m.order.sort, since a sum is order-independent: summing a column gives
// the same total whichever order its rows are visited in, so there's
// nothing for a sort permutation to usefully contribute here, unlike
// filter which actually changes which rows are included at all.
func (m *Model) startSum(col int) tea.Cmd {
	j := m.jobs[sumJob]
	file := m.file
	n := m.dataRowCount()
	headerRows := m.headerRows
	universe := m.order.filter
	edited, ready := m.scanEdits()
	if !ready {
		return m.waitForPreview(m.viewGen, unlessStopped(j, func() tea.Cmd { return m.startSum(col) }))
	}
	numbers, key := m.scanNumbers(), m.editsKey()
	room, freeMemory := m.profileRoom, m.freeMemory
	gen := m.viewGen
	return func() tea.Msg {
		if err := numbers.read(j.stopped); err != nil {
			return sumResultMsg{gen: gen, job: j, err: err}
		}
		return sumResultMsg{gen: gen, job: j, col: col, edits: key, stats: computeSum(j, profileRoom(room, freeMemory), file, edited, numbers, universe, n, col, headerRows)}
	}
}

// parseNumericField parses field as a number, tolerating two real-world
// formatting quirks strconv.ParseFloat itself rejects outright rather than
// ignoring: surrounding whitespace (a fixed-width padded field, e.g.
// testdata/KEN_ALL.CSV's old postal code column stores "060" as
// `"060  "`) and thousands-separator commas (e.g. "1,000", the common
// spreadsheet/accounting export format for a quoted CSV field — see
// sum-comma.csv). Stripping commas unconditionally rather than validating
// thousands-grouping (e.g. requiring exactly 3 digits between commas) is a
// deliberate simplification: a field containing a literal comma had to be
// quoted in the source CSV to begin with (an unquoted comma would already
// be a field separator), so by the time one reaches here it's already
// either a grouped number or non-numeric text that will fail to parse
// regardless of whether its commas were stripped first.
func parseNumericField(field string) (float64, bool) {
	field = strings.ReplaceAll(strings.TrimSpace(field), ",", "")
	f, err := strconv.ParseFloat(field, 64)
	return f, err == nil && !math.IsNaN(f) // "NaN", a text like "N/A"
}

// computeSum reads column col from every one of the n rows in the current
// universe (see extractSortKeys's doc for what "universe" means and why
// File.FieldAt, not File.Row, is used), split across workers via
// parallel.Map — each accumulates its own local partial over a
// disjoint row range with no shared mutable state, so no lock is needed
// mid-scan, and the partials are merged once all of them finish. A blank
// or missing field counts toward null rather than nonNull; among nonNull
// values, one that doesn't parse as a float is skipped for the arithmetic
// (sum/min/max) but still counts toward nonNull and unique, so a column
// that's mostly-but-not-entirely numeric still gets its numeric part
// profiled. This is looser than sortview.LooksNumeric, which calls a
// column numeric only if every non-empty value in its sample parses.
// colType is computed here (rather than reusing
// sortview.LooksNumeric directly) since that only samples a small prefix,
// while this scan needs the true totals anyway and so has already read
// every value by the time it's done.
//
// freq holds every distinct nonNull value's occurrence count in memory for
// the scan's duration (one map per worker, merged at the end) — no worse,
// in the worst case of an all-distinct column, than extractSortKeys
// already holding one string per row for a sort, so this isn't a new class
// of memory tradeoff for the project (an int per entry instead of a
// zero-size struct{}, to support topValue/topCount below, doesn't change
// that).
func computeSum(j *job, room int64, file *csvindex.File, edited *edits.Overlay, numbers cellNumbers, universe []uint32, n, col, headerRows int) sumStats {
	if n == 0 {
		return sumStats{}
	}

	type partial struct {
		nonNull, numeric int
		sum, min, max    float64
		whole            wholeStats
	}
	values := newValueCounts(room)
	partials := parallel.Map(n, func(start, end int) partial {
		var p partial
		seen := values.counter()
		defer seen.flush()
		haveNumeric := false
		for i := start; i < end && !j.stopped(); i++ {
			dr := universeRow(universe, i)
			v, ok := edited.Get(dr, col)
			if !ok {
				v, ok = file.FieldAt(dr+headerRows, col)
			}
			if !ok || v == "" {
				continue
			}
			p.nonNull++
			seen.add(v)
			// parseNumericField, not a bare strconv.ParseFloat(v, 64):
			// v itself still reflects the field's real content for
			// freq/nonNull above, but the numeric attempt needs to
			// tolerate real spreadsheet-export formatting
			// strconv.ParseFloat itself rejects outright — see
			// parseNumericField's doc.
			f, date, formatted := numbers.at(dr, col)
			if !formatted || date { // a sum of dates means nothing
				f, ok = parseNumericField(v)
				formatted = false
			}
			if ok {
				p.whole.add(v, formatted)
				p.sum += f
				if !haveNumeric {
					p.min, p.max = f, f
					haveNumeric = true
				} else {
					p.min = min(p.min, f)
					p.max = max(p.max, f)
				}
				p.numeric++
			}
		}
		return p
	})

	var stats sumStats
	numeric := 0
	haveMinMax := false
	for w := range partials {
		p := &partials[w]
		stats.nonNull += p.nonNull
		numeric += p.numeric
		stats.sum += p.sum
		stats.whole.merge(p.whole)
		if p.numeric > 0 {
			if !haveMinMax {
				stats.min, stats.max = p.min, p.max
				haveMinMax = true
			} else {
				stats.min = min(stats.min, p.min)
				stats.max = max(stats.max, p.max)
			}
		}
	}
	stats.unique, stats.uncounted = values.unique()

	switch {
	case stats.nonNull == 0:
		stats.colType = sumColText
	case numeric == stats.nonNull:
		stats.colType = sumColNumber
	case numeric > 0:
		stats.colType = sumColMixed
	default:
		stats.colType = sumColText
	}
	// avg covers sumColMixed too, not just sumColNumber: sum-comma.csv
	// (Hello/World alongside "1,000"/666) is the real report — a mixed
	// column's sum/min/max were already computed over just the numeric
	// values (see the merge loop above), so gating avg's computation to
	// "every value parsed" alone was the one place still treating a
	// column with some non-numeric values as though it had none — the
	// same Excel SUM()-style "ignore text, total the numbers" reasoning
	// sumFooterLine now applies to the whole group of four.
	if numeric > 0 {
		stats.avg = stats.sum / float64(numeric)
	}

	// topValue/topCount (the most frequent value, replacing the old
	// sample-values list) only mean anything for a purely non-numeric
	// column — a numeric or mixed column already gets arithmetic instead.
	// Ties (multiple values sharing the max count) are broken by picking
	// the lexicographically smallest: the counts are maps, so Go's
	// randomized iteration order would otherwise make the choice differ
	// run to run for the exact same data, which would make this flaky to
	// test and inconsistent to look at across repeated S presses.
	if stats.colType == sumColText {
		for v, c := range values.all() {
			if j.stopped() {
				return sumStats{}
			}
			if c > stats.topCount || (c == stats.topCount && v < stats.topValue) {
				stats.topValue, stats.topCount = v, c
			}
		}
	}

	return stats
}

func (m *Model) maxRow() int {
	n := m.dataRowCount() - 1
	if n < 0 {
		return 0
	}
	return n
}

// headerFields returns the labels shown on the pinned top row: the file's
// real row 0 when m.headerRows > 0 (the normal case), or synthetic "col 1",
// "col 2", ... labels under --no-header, where row 0 is ordinary data
// rather than a header.
//
// The result always spans every column the grid knows about, which on a
// ragged file is more than row 0 itself has (see columnsDrawn). Columns
// past row 0's last field have no name to show, so they borrow the
// --no-header convention and get "col N" labels.
//
// malformed reports whether the labels come from a header row that isn't
// valid CSV (see csvindex.ErrMalformed).
func (m *Model) headerFields() (labels []string, malformed bool, err error) {
	var fields []string
	if m.file.RowCount() > 0 {
		fields, err = m.readRow0()
	}
	// An empty file, or a header cut off the file, has no labels: the
	// columns are numbered, and the grid and its footer are still drawn.
	if errors.Is(err, csvindex.ErrCutShort) || errors.Is(err, csvindex.ErrMoved) {
		fields, err = nil, nil
	}
	if !shown(err) {
		return nil, false, err
	}
	malformed = err != nil && m.headerRows > 0
	if m.headerRows > 0 {
		fields = m.applyOverlay(-m.headerRows, fields) // a formula can be a label
	}
	n := m.columnCount(len(fields))
	if m.headerRows == 0 {
		fields = fields[:0] // row 0 is data, not labels: relabel every column
	}
	for i := len(fields); i < n; i++ {
		fields = append(fields, fmt.Sprintf("col %d", i+1))
	}
	return fields, malformed, nil
}

// rowStart is a variable so tests can count the reads.
var rowStart = (*csvindex.File).RowStart

// readRow0 returns the start of each cell of file row 0, in a slice of the
// caller's own. Whether the file still has the row is asked each time:
// where no other row is read, that is what finds a file cut short. A read
// that failed is tried again: the next one may not.
func (m *Model) readRow0() ([]string, error) {
	if m.row0.file != m.file || !shown(m.row0.err) || !m.file.HasRow(0) {
		m.row0.fields, m.row0.err = rowStart(m.file, 0, cellStart)
		m.row0.file = m.file
	}
	return slices.Clone(m.row0.fields), m.row0.err
}

// columnCount reports how many columns the grid spans, given row 0's own
// field count: the widest of that, the grid drawn so far, and the
// cursor's column. The grid reaches the cursor's column even when no row
// it read has that many fields: a file of blank lines has rows of none,
// held in one empty column, and a row the cursor was put on may have been
// cut off the file since.
func (m *Model) columnCount(row0Fields int) int {
	return max(row0Fields, m.columnsDrawn, m.col+1)
}

// noteRowWidths widens the grid to fit rows, which View calls with the rows
// it is about to render, and to the cursor's column, so that a column the
// cursor drew stays when it moves off — see columnsDrawn for why the
// sample is the visible rows rather than the whole file.
func (m *Model) noteRowWidths(rows [][]string) {
	m.columnsDrawn = m.columnCount(0)
	for _, fields := range rows {
		m.columnsDrawn = max(m.columnsDrawn, len(fields))
	}
}

func (m *Model) maxCol() int {
	header, _, err := m.headerFields()
	if err != nil {
		return 0
	}
	return len(header) - 1
}

func (m *Model) columnName(col int) string {
	header, _, err := m.headerFields()
	if err != nil || col < 0 || col >= len(header) {
		return fmt.Sprintf("column %d", col+1)
	}
	// Sanitized, not raw: headerFields returns a fresh slice of the cells'
	// starts, so View's own prepareRow never touches this one, and a
	// header cell is as free as any other to hold an embedded newline. maxColWidth because that's already the cap
	// the grid shows this same string under.
	return footerText(header[col], maxColWidth)
}

// markSortedColumn reports which column (absolute index) is sorted and its
// already-width-carved label + marker text, for renderRow to render with
// separate styles (see sortMarkerStyle) — col is -1 (with label/marker
// both "") if there's no active sort, the sorted column has scrolled out of
// the visible window, or it was allocated no width at all (see below), the
// spreadsheet/qsv-lens convention for
// showing sortedness, and where the footer's old "sort:<name> asc"
// segment moved when the footer went single-line: sortedness is a
// property of exactly one column, so it reads best on that column, and a
// 2-cell marker frees the room a footer segment carrying a (possibly
// maxColWidth-wide) column name used to claim.
//
// It runs after columnWidths and layout.Allocate, and carves the marker out
// of the column's already-allocated width by truncating the label, never by
// widening the column: widths must be computed from the unmarked header so
// that toggling a sort cannot change any column's width. An earlier version
// appended the marker before measurement, which widened the sorted column
// by two cells and visibly jolted the whole grid sideways on every press of
// "s". When the column's width comes from its data rather than its label,
// the label has padding to spare and survives unshortened.
//
// U+25B2/U+25BC are East-Asian-ambiguous-width: 1 cell, or 2 under
// RUNEWIDTH_EASTASIAN=1 (see layout.AmbiguousWide). Every width here is
// measured with layout.Width, so the cells below are 1 cell in the
// default setting.
//
// A header short enough to fit its column on its own (e.g. a 2-cell "id" in
// a 3-cell column, the column only 1 cell wider than the header because
// that's as wide as the data gets) can still lose every character once the
// full 2-cell marker (" ▲"/" ▼") is carved out: 1 leftover cell is too
// little even for one real character plus Truncate's own ellipsis, so the
// label used to degrade to a bare "…" — indistinguishable from showing
// nothing. compactMarker (just the glyph, no leading space) is tried next in
// that narrow case: it needs only 1 cell, which is often just enough to keep
// the label whole, so the marker abuts the label without its usual gap
// rather than vanishing the label to make room for one.
//
// Once neither marker width leaves room for the whole label, the label is
// truncated under compactMarker rather than under full: the gap is a luxury
// only affordable while the label fits, and the compact marker always leaves
// one more cell of real characters. Narrower still — where even that leaves
// only Truncate's bare ellipsis, or nothing at all — the label is dropped
// and the marker rendered alone. The marker wins that trade because it is
// the only sortedness indicator there is: a column with no marker reads as
// unsorted even as its rows reorder, so ascending, descending and off would
// all look alike, whereas the name is the one thing the user pressing "s"
// on this column already knows. Only a 0-cell column (where not even the
// compact marker fits) gives up and returns -1.
func (m *Model) markSortedColumn(header []string, allocated []int) (col int, label, marker string) {
	col = m.sortCol
	if col < 0 || col >= len(header) || col < m.viewportLeft || col-m.viewportLeft >= len(allocated) {
		return -1, "", ""
	}
	full, compactMarker := " ▲", "▲"
	if m.sortDir == sortview.Desc {
		full, compactMarker = " ▼", "▼"
	}
	w := allocated[col-m.viewportLeft]
	headerText := header[col]
	headerWidth := layout.Width(headerText)

	for _, cand := range [2]string{full, compactMarker} {
		if room := w - layout.Width(cand); room >= headerWidth {
			return col, headerText, cand
		}
	}

	marker = compactMarker
	if w < layout.Width(marker) {
		// Only under RUNEWIDTH_EASTASIAN=1, where "▲"/"▼" are 2 cells:
		// a 1-cell column still shows which way it is sorted.
		marker = "^"
		if m.sortDir == sortview.Desc {
			marker = "v"
		}
	}
	if w < layout.Width(marker) {
		return -1, "", ""
	}
	label = layout.Truncate(headerText, w-layout.Width(marker))
	if layout.OnlyCutMark(label) {
		label = ""
	}
	return col, label, marker
}

func (m *Model) View() tea.View {
	if m.mode != modeExpandedCell {
		m.expanded = expandedCell{} // it can be hundreds of MB
	}
	if m.width == 0 {
		return m.newView("")
	}

	switch m.mode {
	case modeHelp:
		return m.newView(m.renderHelp())
	case modeExpandedCell:
		return m.newView(m.renderExpandedCell())
	}

	visible := m.visibleDataRows()
	// The viewport as drawn: a save question's second footer line takes a
	// row the cursor may be on, so the rows drawn move down by one then,
	// without moving viewportTop, which the question closing gives back.
	top := scrollToShow(m.viewportTop, m.row, visible)
	var dataRows [][]string
	// shownAt is each row in dataRows's display position: a row that
	// can't be read is left out, and the rows below it move up.
	var shownAt []int
	m.skippedRows, m.malformedRows = 0, 0
	for i := range visible {
		displayPos := top + i
		if displayPos >= m.dataRowCount() {
			break
		}
		dr := m.dataRow(displayPos)
		row, err := m.preparedRow(dr)
		if err != nil {
			m.skippedRows++
			continue
		}
		if row.malformed {
			m.malformedRows++
		}
		dataRows = append(dataRows, row.fields)
		shownAt = append(shownAt, displayPos)
	}

	// Before headerFields, which spans however many columns these rows turn
	// out to need — on a ragged file that's more than row 0 alone has.
	m.noteRowWidths(dataRows)

	header, headerMalformed, err := m.headerFields()
	if err != nil {
		lines := wrapWords(layout.Inert(fmt.Sprintf("error reading header: %v", err)), max(m.width, 1))
		return m.newView(strings.Join(lines[:clamp(m.height, 1, len(lines))], "\n"))
	}
	if headerMalformed {
		m.malformedRows++
	}
	prepareRow(header)

	// Only asked of an xlsx sheet (m.workbook != nil): a plain CSV's fields
	// are untyped strings with no spreadsheet cell behind them, so a
	// numeric-looking value there is as likely to be a code (zip, ID) as a
	// number, and left-aligning it is the safer default. See
	// numericColumns's doc for why this samples only the rows on screen.
	// Computed before columnWidths (not just before renderRow) since a
	// column whose values' combined integer/fraction widths exceed any
	// single value's own length (e.g. "999" and "1.55" in the same column)
	// needs the wider, decimal-aware width folded in before layout.Allocate
	// ever runs, or there'd be no room left to align on.
	var numericCols []bool
	var decimalIntWidths, decimalWidths []int
	if m.workbook != nil {
		numericCols, decimalIntWidths, decimalWidths = numericColumns(dataRows, len(header))
	}

	// Ideal widths for every column, not just the ones that'll end up
	// visible: which columns fit starting at any given viewportLeft depends
	// on their content-derived widths, so this has to be known before the
	// visible window can be picked.
	widths := m.columnWidths(header, dataRows)
	for i := range widths {
		if i < len(numericCols) && numericCols[i] && decimalWidths[i] > widths[i] {
			widths[i] = decimalWidths[i]
		}
	}

	gridWidth := m.gridWidth()
	m.viewportLeft = clamp(m.viewportLeft, 0, max(len(widths)-1, 0))
	m.viewportLeft = scrollLeftToShow(widths, m.viewportLeft, m.col, gridWidth)

	right := lastVisibleColumn(widths, m.viewportLeft, gridWidth)
	window := widths[m.viewportLeft : right+1]
	available := max(gridWidth-(len(window)-1)*len(separator), 0)
	allocated := layout.Allocate(window, available)
	sortCol, sortLabel, sortMarker := m.markSortedColumn(header, allocated)

	var b strings.Builder
	if m.bordered() {
		b.WriteString(borderRule(allocated, borderSet.topLeft, borderSet.topMid, borderSet.topRight))
		b.WriteByte('\n')
	}
	renderRow(&b, header, allocated, m.viewportLeft, -1, true, m.colorColumns, m.bordered(), sortCol, sortLabel, sortMarker, nil, nil, nil, editMarks{})
	b.WriteByte('\n')
	if m.bordered() {
		b.WriteString(borderRule(allocated, borderSet.midLeft, borderSet.midMid, borderSet.midRight))
		b.WriteByte('\n')
	}

	// Only look up per-cell edit marks at all when the session has any edits
	// to mark, so an ordinary read-only session pays nothing for the feature.
	hasEdits := m.overlay.Len() > 0
	for i, fields := range dataRows {
		cursorCol := -1
		if shownAt[i] == m.row {
			cursorCol = m.col
		}
		var marks editMarks
		if hasEdits {
			marks = editMarks{overlay: m.shownEdits(), dataRow: m.dataRow(shownAt[i])}
		}
		renderRow(&b, fields, allocated, m.viewportLeft, cursorCol, false, m.colorColumns, m.bordered(), -1, "", "", numericCols, decimalIntWidths, decimalWidths, marks)
		b.WriteByte('\n')
	}

	for range visible - len(dataRows) {
		if m.bordered() {
			renderRow(&b, nil, allocated, m.viewportLeft, -1, false, false, true, -1, "", "", nil, nil, nil, editMarks{})
		}
		b.WriteByte('\n')
	}
	if m.bordered() {
		b.WriteString(borderRule(allocated, borderSet.bottomLeft, borderSet.bottomMid, borderSet.bottomRight))
		b.WriteByte('\n')
	}

	// Every branch here must write exactly footerLines lines and no
	// trailing newline — the budget above (1 header + visible) leaves room
	// for that many and no more. A prompt or the quit confirmation takes
	// over the whole line, the same way less and vi surrender their one
	// bottom line to whatever question is currently being asked.
	promptOpen := m.promptOpen()
	input := shownInput(m.input)
	promptCursor := 0
	if !promptOpen {
		m.promptShift = 0
	}
	switch {
	case promptOpen:
		var line string
		line, promptCursor, m.promptShift = promptWindow(input, m.width, m.promptShift)
		switch {
		case input.Err != nil:
			line, promptCursor = withPromptError(input, m.width, line, promptCursor)
		case m.mode == modeFilter:
			line += filterPromptHint(input, m.filterPromptExtended, m.width)
		case m.mode == modeSearch:
			line += searchPromptHint(input, m.searchEntryForward, m.width)
		}
		b.WriteString(line)
	case m.mode == modeConfirmConflict:
		reason, keys := "changed on disk", "o: overwrite with this session's version, c: save a copy, other: cancel"
		short := "o: overwrite, c: copy, other: cancel"
		if m.questionFailed != "" {
			reason = "save failed, " + m.questionFailed
			keys, short = "w: try again, c: save a copy, other: cancel", "w: retry, c: copy, other: cancel"
		}
		if p := m.questionPermit; p != nil && p.needsYes() {
			reason, keys = questionReason(p), "o: overwrite it anyway"+breaksLink(p)+", c: save a copy, other: cancel"
			short = "o: overwrite" + breaksLinkShort(p) + ", c: copy, other: cancel"
		}
		b.WriteString(questionFooter(reason, m.questionShown, m.questionFile, keys, short, m.width, m.footerLines()))
	case m.mode == modeConfirmOverwrite:
		reason, keys, short := "file exists", "y: overwrite, other: cancel", "y: overwrite, other: cancel"
		if p := m.questionPermit; p != nil && (p.changed || p.needsYes()) {
			reason, keys = questionReason(p), "y: overwrite"+breaksLink(p)+", other: cancel"
			short = "y: overwrite" + breaksLinkShort(p) + ", other: cancel"
		}
		b.WriteString(questionFooter(m.cutOffBefore(reason), m.questionShown, m.questionFile, keys, short, m.width, m.footerLines()))
	case m.mode == modeConfirmReopen:
		b.WriteString(m.reopenQuestion())
	case m.mode == modeConfirmQuit:
		b.WriteString(quitQuestion(m.totalUnsavedEdits(), m.width))
	case m.pending == "g" && len(m.sheetNames) > 1:
		// The same whole-line takeover a prompt gets, on request: the tab
		// strip used to be just one more footerSegment, bounded to
		// footerSheetTabsWidth (40) and competing with name/delimiter for
		// room, so on a wide terminal with more than a handful of sheets
		// it still couldn't show them all. Rendered here at the real
		// m.width instead of that fixed cap, with nothing else on the
		// line to share space with (see footerSheetTabs, unchanged
		// itself — only the width budget it's given grew). <n>gt still
		// reaches a sheet this window doesn't have room to show (see
		// switchToSheet, which counts visibleSheetsForTabs' indices
		// directly rather than reading this display window).
		visNames, _, visCurrent := visibleSheetsForTabs(m.sheets, m.sheetNames, m.sheetIndex)
		tabs := footerSheetTabs(visNames, visCurrent, m.width)
		// helpMoreHint restyled faint after footerSheetTabs has already
		// settled on a final line — same reason renderFooter restyles it
		// after truncateWithHint, not before (see truncateWithHint's doc).
		b.WriteString(strings.Replace(tabs, helpMoreHint, hintStyle.Render(helpMoreHint), 1))
	default:
		b.WriteString(m.renderFooter(m.width))
	}

	// A header, a row and a footer are drawn on any screen. A lower one
	// shows the last of them, as less's always does: the footer is where a
	// prompt or a question is, and the row above it has the cursor.
	lines := strings.Split(b.String(), "\n")
	above := max(len(lines)-max(m.height, 1), 0)
	view := m.newView(strings.Join(lines[above:], "\n"))
	if promptOpen {
		// The input line is always the last one written above — see
		// input.Cursor's doc on why a real cursor (rather than the
		// library's inline "virtual" one, which newInput turns off) is
		// what an IME's composition overlay actually anchors to.
		//
		// c.X from input.Cursor() itself is not used as-is: it's derived
		// from input.Position(), a rune *count*, not a display *width* —
		// wrong by exactly the extra column each double-width CJK rune
		// needs, the same class of bug this real-cursor switch exists to
		// fix in the first place. promptWindow measures it with
		// layout.Width, as the grid is.
		if c := input.Cursor(); c != nil {
			c.X = promptCursor
			c.Y = len(lines) - 1 - above
			view.Cursor = c
		}
	}
	return view
}

// newView wraps content as a tea.View with the alt screen declared on —
// v2 moved this from a tea.NewProgram start-up option (tea.WithAltScreen)
// to a per-render View field, so every return path through View() needs
// to set it instead of it being fixed once at startup.
//
// The whole frame goes through layout.ComposeVoicedPairs: text that is not
// a grid cell (file and sheet names, prompts, help) reaches the frame
// without layout.PrepareCell, and the renderer, run at grapheme width,
// counts a halfwidth kana and its voiced mark as 1 cell where terminals
// draw 2. Composing keeps every width, so the finished layout stands.
func (m *Model) newView(content string) tea.View {
	v := tea.NewView(layout.ComposeVoicedPairs(content))
	v.AltScreen = true
	return v
}

// prepareRow bounds and sanitizes every field in place: it caps each
// field to what could possibly matter for a column no wider than
// maxColWidth cells, and strips embedded newlines/tabs so a multi-line
// quoted CSV cell (valid per RFC 4180) can never inject extra physical
// lines into the fixed-height grid. It must run before width calculation
// and rendering, on every row shown in the grid, and before that field's
// full (possibly huge — a real CSV in the wild can have single fields
// hundreds of KB long) length is ever inspected.
func prepareRow(fields []string) {
	for i, f := range fields {
		fields[i] = layout.PrepareCell(f, maxColWidth)
	}
}

// columnWidths estimates each column's ideal display width by sampling the
// header and currently visible rows only, per AGENTS.md: never scan a
// whole large file just to compute widths.
// columnWidths computes the ideal (content-derived, maxColWidth-capped)
// width of every column from header and the currently visible rows. The
// header's own contribution is recomputed every call — cheap, one cell per
// column — but the (usually much larger) contribution from rows is cached
// via rowsIdentical whenever the exact same row slices drove the last
// computation, since profiling found this dominating render time otherwise.
func (m *Model) columnWidths(header []string, rows [][]string) []int {
	widths := make([]int, len(header))
	for i, h := range header {
		// At least one, for the cursor to be seen in an empty column.
		widths[i] = max(layout.WidthCapped(h, maxColWidth), 1)
	}

	rowWidths := m.dataRowWidths(rows, len(header))
	for i, w := range rowWidths {
		if w > widths[i] {
			widths[i] = w
		}
	}

	// Fold the sample into the monotonic per-column maximum and return
	// that, so a column widens for newly seen content but never narrows
	// when it scrolls (or sorts) back out of view — see colWidthSeen.
	for len(m.colWidthSeen) < len(widths) {
		m.colWidthSeen = append(m.colWidthSeen, 0)
	}
	// A column showing previewPendingText is drawn that wide for now, but
	// the placeholder is not content: remembered, it would keep the column
	// wide after the result is in. The column's other cells still are.
	pending := m.pendingColumns()
	for i := range widths {
		if pending[i] {
			content := layout.WidthCapped(header[i], maxColWidth)
			for _, row := range rows {
				if i < len(row) && row[i] != previewPendingText {
					content = max(content, layout.WidthCapped(row[i], maxColWidth))
				}
			}
			m.colWidthSeen[i] = max(m.colWidthSeen[i], content)
			widths[i] = max(widths[i], m.colWidthSeen[i])
			continue
		}
		if widths[i] > m.colWidthSeen[i] {
			m.colWidthSeen[i] = widths[i]
		} else {
			widths[i] = m.colWidthSeen[i]
		}
	}
	return widths
}

// numericColumns reports, for each of numCols columns, whether it should
// align its data cells on the decimal point: every non-blank value among
// the rows currently on screen parses as a number (via
// sortview.LooksNumeric, the same all-or-nothing rule "s" already uses to
// decide a numeric vs. string sort). Sampling only the visible rows —
// rather than scanning the whole sheet once up front — keeps this
// consistent with columnWidths' own "never scan a whole large file just to
// lay out the screen" rule; the tradeoff is that a column mixing numbers
// and text elsewhere in the sheet can flip alignment as different rows
// scroll into view.
//
// intWidth[i] (meaningful only where numeric[i] is true) is the widest
// integer part — the display width of whatever precedes a value's first
// '.', or the whole value if it has none — seen for that column in the
// same sample. renderRow left-pads each numeric cell so this many columns
// are reserved for its integer part, lining up every row's decimal point
// (or, for an all-integer column, simply right-aligning it: every value's
// "integer part" is then the whole value, so this degenerates to the same
// right-alignment the feature started as).
//
// totalWidth[i] is intWidth[i] plus the widest fractional part (its '.'
// and everything after it) seen in the same sample, i.e. the narrowest
// column width that can fit every sampled value with its decimal point
// aligned. This can exceed any single value's own length — e.g. "999" and
// "1.55" together need 3 (from "999") + 3 (".55" plus its neighbor's
// unwritten integer digit, from "1.55") = 6 columns to align both, one
// more than "1.55" needs on its own — so the caller widens the column to
// totalWidth before laying it out, not just to the widest raw value.
func numericColumns(rows [][]string, numCols int) (numeric []bool, intWidth, totalWidth []int) {
	samples := make([][]string, numCols)
	for _, fields := range rows {
		for i, f := range fields {
			if i >= numCols {
				break
			}
			samples[i] = append(samples[i], f)
		}
	}
	numeric = make([]bool, numCols)
	intWidth = make([]int, numCols)
	fracWidth := make([]int, numCols)
	for i, s := range samples {
		if !sortview.LooksNumeric(s) {
			continue
		}
		numeric[i] = true
		for _, v := range s {
			if v == "" {
				continue
			}
			intPart := v
			frac := 0
			if dot := strings.IndexByte(v, '.'); dot >= 0 {
				intPart = v[:dot]
				frac = layout.Width(v[dot:])
			}
			if w := layout.Width(intPart); w > intWidth[i] {
				intWidth[i] = w
			}
			if frac > fracWidth[i] {
				fracWidth[i] = frac
			}
		}
	}
	totalWidth = make([]int, numCols)
	for i := range totalWidth {
		totalWidth[i] = intWidth[i] + fracWidth[i]
	}
	return numeric, intWidth, totalWidth
}

// dataRowWidths returns, for each of numCols columns, the widest cell seen
// across rows, reusing the previous result outright when rows consists of
// the exact same []string values (by address, via rowsIdentical) as last
// time — see widthCacheRows's doc for why identity is a safe stand-in for
// "unchanged".
func (m *Model) dataRowWidths(rows [][]string, numCols int) []int {
	if len(m.widthCacheWidths) == numCols && rowsIdentical(rows, m.widthCacheRows) {
		return m.widthCacheWidths
	}

	widths := make([]int, numCols)
	for _, fields := range rows {
		for i, f := range fields {
			if i >= numCols {
				break
			}
			if w := layout.WidthCapped(f, maxColWidth); w > widths[i] {
				widths[i] = w
			}
		}
	}
	m.widthCacheRows = rows
	m.widthCacheWidths = widths
	return widths
}

// rowsIdentical reports whether a and b hold the exact same []string values
// in the same order, checked by address rather than content: preparedRow's
// rowCache already guarantees the very same slice comes back unchanged
// unless something invalidated it (a different row, an edit, or eviction),
// so pointer equality is a correct, allocation-free way to detect "nothing
// that columnWidths cares about has changed" without re-measuring anything.
func rowsIdentical(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		switch {
		case len(a[i]) == 0 && len(b[i]) == 0:
			continue // both empty: no backing array to compare, but nothing to differ on either
		case len(a[i]) != len(b[i]):
			return false
		case &a[i][0] != &b[i][0]:
			return false
		}
	}
	return true
}

var (
	headerStyle = lipgloss.NewStyle().Bold(true)
	cursorStyle = lipgloss.NewStyle().Reverse(true)
	// cursorEditedStyle keeps the cursor's reverse video and adds the edited
	// cell's underline, so parking the cursor on a modified cell doesn't hide
	// that it's modified — the one place the two markers have to coexist.
	// Not a lipgloss.Style, which underlines spaces without reversing them:
	// the cursor was gone in a cell edited to nothing.
	cursorEditedStyle = ansiStyle("\x1b[4;7m")
	// hintStyle dims a piece of UI chrome that isn't part of the file's
	// data or the user's own typed input, so it can't be mistaken for
	// either — currently only filterPromptHint's "tab for ..." nudge.
	hintStyle = lipgloss.NewStyle().Faint(true)
	// footerErrorStyle/footerSuccessStyle color a footer status segment by
	// semantic kind (see statusKind/setStatus). columnColorCodes already
	// deliberately skips red and yellow "to avoid looking like
	// errors/warnings" — this is that reservation finally being spent,
	// not a new convention. Plain ANSI-16 codes (9=bright red, 10=bright
	// green), like columnColorCodes, for terminal-theme compatibility
	// rather than a fixed hex. Success isn't urgent, so it isn't bold.
	footerErrorStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	footerSuccessStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	// helpTitleStyle/helpSectionStyle/helpKeyStyle deliberately use only
	// weight/decoration (Bold, like headerStyle; Underline, used nowhere
	// else) rather than a color: this screen sits alongside
	// columnColorCodes' per-column hues and the footer's error/success
	// colors, and giving keybindings their own hue risks a reader mistaking
	// a keybinding for a column identity or a status signal.
	helpTitleStyle   = lipgloss.NewStyle().Bold(true).Underline(true)
	helpSectionStyle = lipgloss.NewStyle().Bold(true)
	helpKeyStyle     = lipgloss.NewStyle().Bold(true)
	// sortMarkerStyle gives the ▲/▼ marker (markSortedColumn) a fixed
	// accent independent of both headerStyle's bold and whichever hue
	// headerColorStyles assigned that particular column — bright cyan
	// (14): cool-toned, clear of red/yellow (reserved for error/warning by
	// columnColorCodes) and of the footer's error/success colors. It's
	// also one of columnColorCodes' own 8 cycling hues, so on roughly
	// 1-of-8 columns the marker's color will coincidentally match that
	// column's own header hue — accepted, since the ▲/▼ glyph shape (not
	// just its color) is what actually carries the "this column is
	// sorted" signal in that case. Only applied when colorColumns is on
	// (see renderRow) — like the header's own hue, it's a cosmetic accent
	// layered onto column-identity coloring, not a safety signal that
	// should survive -color=false the way footerErrorStyle does.
	sortMarkerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
)

// columnColor is one entry of columnColorCodes: a base ANSI hue (0-7,
// matching the standard palette index — 4=blue, 2=green, etc.) plus
// whether to use its bright variant.
type columnColor struct {
	code   int
	bright bool
}

// columnColorCodes are the standard (theme-relative, not fixed-RGB) ANSI
// colors cycled across columns when column coloring is on, qsv-lens style.
// Using the base 16 named colors rather than the 256-color cube means the
// actual displayed hue follows whatever palette the user's terminal is
// themed with, so it stays readable on both light and dark backgrounds —
// a fixed-RGB color picked for one background can be unreadable on the
// other. Red/yellow are skipped to avoid looking like an error/warning
// highlight; each of the remaining four hues also gets a bright variant,
// doubling how many columns can be told apart before colors repeat while
// staying inside that same theme-relative palette.
var columnColorCodes = []columnColor{
	{4, false}, {2, false}, {5, false}, {6, false}, // blue, green, magenta, cyan
	{4, true}, {2, true}, {5, true}, {6, true}, // ...and their bright variants
}

// headerColorStyles and columnColorANSI are both derived from
// columnColorCodes once at package init, so toggling column color on
// doesn't pay any per-render setup cost.
var headerColorStyles = buildHeaderColorStyles()
var columnColorANSI = buildColumnColorANSI()

const ansiReset = "\x1b[0m"

// ansiStyle is a style by its escape sequence.
type ansiStyle string

func (s ansiStyle) Render(text string) string { return string(s) + text + ansiReset }

// ansiUnderline marks an edited cell in the two branches that build their
// output from raw escapes rather than lipgloss (see renderRow's comment on
// why data cells avoid lipgloss.Style.Render). SGR codes accumulate, so
// appending this after a column's color escape underlines without disturbing
// the hue, and the single ansiReset already closing those branches clears
// both at once.
const ansiUnderline = "\x1b[4m"

func buildHeaderColorStyles() []lipgloss.Style {
	styles := make([]lipgloss.Style, len(columnColorCodes))
	for i, c := range columnColorCodes {
		palette := c.code
		if c.bright {
			palette += 8 // lipgloss's ANSI16 palette puts bright variants at index+8
		}
		styles[i] = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(strconv.Itoa(palette)))
	}
	return styles
}

func buildColumnColorANSI() []string {
	codes := make([]string, len(columnColorCodes))
	for i, c := range columnColorCodes {
		base := 30 // normal-intensity foreground SGR codes start at 30
		if c.bright {
			base = 90 // bright-intensity foreground SGR codes start at 90
		}
		codes[i] = fmt.Sprintf("\x1b[%dm", base+c.code)
	}
	return codes
}

// cellPadding is sliced for cell padding instead of calling strings.Repeat
// per cell: renderRow pads every cell of every visible row on every frame,
// and each Repeat call allocates. Columns never exceed maxColWidth (40)
// cells, so 64 spaces always suffices; writePadding keeps a Repeat
// fallback anyway so a future width-cap change degrades to the old cost
// instead of corrupting the grid.
const cellPadding = "                                                                "

func writePadding(b *strings.Builder, n int) {
	if n <= 0 {
		return
	}
	if n <= len(cellPadding) {
		b.WriteString(cellPadding[:n])
		return
	}
	b.WriteString(strings.Repeat(" ", n))
}

// renderRow renders the visible column window (widths, already
// layout.Allocate'd) of one row, appending it to b. Writing into the
// caller's builder rather than returning a string avoids a cells slice, a
// strings.Join, and a per-cell padding Repeat on every row of every frame
// — this is the hottest loop in View. colOffset is the absolute index of
// widths[0] within the full row, since fields/cursorCol are both indexed by
// absolute column position while widths only covers the columns currently
// scrolled into view.
// sortCol/sortLabel/sortMarker (from markSortedColumn) name the one header
// cell, if any, that needs its ▲/▼ marker rendered in sortMarkerStyle
// rather than inheriting the rest of the cell's style — sortCol is -1 (with
// sortLabel/sortMarker both "") from every data-row call, the same "-1
// never matches a real idx" sentinel convention cursorCol already uses.
// editMarks tells renderRow which cells of the row it's drawing carry an
// unsaved edit, so they can be underlined (see renderRow's edited branches).
// It's a struct rather than a prebuilt set or a closure per row because
// renderRow runs for every visible row of every frame: the zero value (what
// the header and the padding rows pass) marks nothing at zero cost, and even
// a session with edits pays only a map lookup per cell, no allocation.
type editMarks struct {
	overlay *edits.Overlay
	dataRow int
}

func (e editMarks) has(col int) bool {
	return e.overlay != nil && e.overlay.Has(e.dataRow, col)
}

func renderRow(b *strings.Builder, fields []string, widths []int, colOffset, cursorCol int, isHeader, colorColumns, border bool, sortCol int, sortLabel, sortMarker string, numericCols []bool, decimalIntWidths, decimalWidths []int, marks editMarks) {
	if border {
		b.WriteString(borderVBar)
	}
	for i, w := range widths {
		idx := colOffset + i
		if i > 0 {
			if border {
				b.WriteString(borderVBar)
			} else {
				b.WriteString(separator)
			}
		}

		if isHeader && idx == sortCol {
			style := headerStyle
			if colorColumns {
				style = headerColorStyles[idx%len(headerColorStyles)]
			}
			markerStyle := style
			if colorColumns {
				markerStyle = sortMarkerStyle
			}
			pad := max(w-layout.Width(sortLabel)-layout.Width(sortMarker), 0)
			b.WriteString(style.Render(sortLabel))
			b.WriteString(markerStyle.Render(sortMarker))
			writePadding(b, pad)
			continue
		}

		text := ""
		if idx < len(fields) {
			text = fields[idx]
		}
		cell, cellWidth := layout.TruncateWidth(text, w)
		// idx < len(numericCols) covers both a nil slice (header's call,
		// and any plain-CSV render — see numericColumns's doc) and a
		// column beyond what the sample happened to cover.
		rightAlign := !isHeader && idx < len(numericCols) && numericCols[idx]

		// leftPad/rightPad split w-cellWidth's total padding around cell so
		// its decimal point lands at a fixed column: decimalWidths[idx] (the
		// widest a value needs to be to fit every sampled row's decimal
		// point — see numericColumns' doc) worth of slack goes on the left
		// as a block, right-justifying that whole block against the
		// column's real (possibly wider, e.g. from the header) width w;
		// within the block, decimalIntWidths[idx]-cellIntWidth more spaces
		// push this cell's integer part flush with the widest one, so every
		// row's decimal point (or, missing one, its last digit) lines up.
		// An all-integer column has no '.' in any cell, so cellIntWidth
		// always equals cellWidth and decimalWidths[idx] equals
		// decimalIntWidths[idx]: the slack and int-padding terms collapse
		// to plain leftPad = w-cellWidth, rightPad = 0 — the same
		// right-alignment this feature started as, before it had a decimal
		// point to line up on.
		leftPad, rightPad := 0, w-cellWidth
		if rightAlign {
			cellIntWidth := cellWidth
			if intPart, _, ok := strings.Cut(cell, "."); ok {
				cellIntWidth = layout.Width(intPart)
			}
			slack := max(w-decimalWidths[idx], 0)
			leftPad = clamp(slack+max(decimalIntWidths[idx]-cellIntWidth, 0), 0, rightPad)
			rightPad -= leftPad
		}

		// lipgloss.Style.Render has real per-call overhead (profiling
		// showed it costing as much as the CJK-aware width calculation
		// itself), so the cursor cell aside, data cells are colored (when
		// colorColumns is on) by concatenating a precomputed raw ANSI
		// escape rather than going through lipgloss — cheap enough that it
		// doesn't reintroduce the cost that was profiled away. Only the
		// header row (already paying for lipgloss for its bold style) and
		// the one cursor cell use lipgloss.Style.Render.
		// An edited cell is underlined, and the underline runs the column's
		// full width (padding included, like cellPad's lipgloss branches) so
		// it reads as "this cell is modified" rather than as decoration on
		// the text itself. Underline is a decoration, not a hue, so it
		// composes with per-column coloring and the cursor's reverse video
		// instead of competing with either — and it survives -color=false,
		// since "you changed this" is information about your own unsaved
		// work, not a cosmetic accent.
		edited := marks.has(idx)
		switch {
		case isHeader:
			style := headerStyle
			if colorColumns {
				style = headerColorStyles[idx%len(headerColorStyles)]
			}
			b.WriteString(style.Render(cell + cellPad(w-cellWidth)))
		case idx == cursorCol:
			render := cursorStyle.Render
			if edited {
				render = func(s ...string) string { return cursorEditedStyle.Render(s[0]) }
			}
			b.WriteString(render(cellPad(leftPad) + cell + cellPad(rightPad)))
		case colorColumns:
			b.WriteString(columnColorANSI[idx%len(columnColorANSI)])
			if edited {
				b.WriteString(ansiUnderline)
			}
			writePadding(b, leftPad)
			b.WriteString(cell)
			writePadding(b, rightPad)
			b.WriteString(ansiReset)
		case edited:
			b.WriteString(ansiUnderline)
			writePadding(b, leftPad)
			b.WriteString(cell)
			writePadding(b, rightPad)
			b.WriteString(ansiReset)
		default:
			writePadding(b, leftPad)
			b.WriteString(cell)
			writePadding(b, rightPad)
		}
	}
	if border {
		b.WriteString(borderVBar)
	}
}

// cellPad is writePadding for the two lipgloss branches, which need the
// padding inside the styled string (so the style's background, if any,
// covers it) rather than appended after.
func cellPad(n int) string {
	if n <= 0 {
		return ""
	}
	if n <= len(cellPadding) {
		return cellPadding[:n]
	}
	return strings.Repeat(" ", n)
}

// Widths the footer bounds its unbounded inputs to before they ever reach
// fitFooter. Without these, one pathological value (a 300KB header cell, a
// pasted regex) would consume the whole line and fitFooter would have
// nothing left to give away but everything else.
const (
	// footerQueryWidth bounds the echoed / and & patterns. The input itself
	// is deliberately not capped — see newInput.
	footerQueryWidth  = 24
	footerStatusWidth = 48
	// footerSampleWidth bounds a non-numeric column profile's most frequent
	// value (sumFooterLine's sumColText branch, sumStats.topValue).
	footerSampleWidth = 10
	// footerNameWidth bounds the file name segment (footerName), which
	// also covers the current sheet name for an xlsx workbook — folded in
	// directly as "file:Sheet" rather than its own separately-bounded
	// segment (see footerSegments' doc). Chosen to match the value this
	// project used the one other time it showed a file name in the
	// footer, before that was removed (see footerSegments' doc) and then
	// brought back with front-truncation instead.
	footerNameWidth = 40
)

// footerText bounds a raw string — from the file, from the user, or from an
// error — for display in the footer. PrepareCell first, because it cuts a
// cheap byte prefix before sanitizing (a CSV field can be hundreds of KB,
// and RFC 4180 lets it hold a newline, which would add a physical line to a
// screen whose height is fixed arithmetic); Truncate second, because
// PrepareCell bounds bytes, not display width. Both are needed: this is the
// same two-step the grid does via prepareRow and renderRow.
func footerText(s string, width int) string {
	return layout.Truncate(layout.PrepareCell(s, width), width)
}

// visibleSheetsForTabs builds the name list, remapped current-sheet index,
// and real workbook indices footerSheetTabs/switchToSheet should work
// from: every sheet Excel itself doesn't hide, in workbook order, plus the
// current sheet even if it is hidden (reachable only via -sheet naming it
// directly — see resolveSheet in cmd/csvless) so the tab strip never omits
// where you actually are. Matches nextVisibleSheet's own notion of
// "visible" so this preview agrees with what gt/gT will actually do next,
// and its 1-based position in visNames is exactly the number <n>gt accepts
// (see switchToSheet) and footerSheetTabs displays.
func visibleSheetsForTabs(wb sheetSource, names []string, current int) (visNames []string, visIndices []int, visCurrent int) {
	for i, name := range names {
		if !wb.Visible(i) && i != current {
			continue
		}
		if i == current {
			visCurrent = len(visNames)
		}
		// Names are for display only (tabs, the help list), and come from
		// the file: shown, never obeyed (see layout.Inert).
		visNames = append(visNames, layout.Inert(name))
		visIndices = append(visIndices, i)
	}
	return visNames, visIndices, visCurrent
}

// footerSheetTabs renders every sheet name as a numbered, Excel-style tab
// strip — the current sheet bracketed ("[2:Sheet2]"), the rest plain
// ("Sheet1"), space separated, in workbook order. The 1-based number
// prefixing each name is what <n>gt accepts (see switchToSheet) — this
// strip is the reference for it, so the two have to agree. Plain "[...]"
// punctuation rather than a lipgloss style: unlike the sort marker or
// footer status coloring, this needs no ANSI-awareness workaround anywhere
// downstream.
//
// The full strip is bounded to maxWidth via truncateWithHint, which always
// keeps helpMoreHint intact and, only if that still doesn't leave enough
// room, cuts into the tab strip itself — possibly mid-sheet-name on a
// narrow terminal. This used to instead window down to a contiguous run of
// sheets centered on the current one, never cutting a name mid-word, but
// that guarantee cost the one thing that actually matters on a narrow
// terminal: helpMoreHint itself could still be the first thing dropped.
// Now that "H" always shows every sheet name whole, one per line
// (helpSheetList), a truncated name here costs a curious reader
// nothing they can't get immediately via H — see truncateWithHint's own
// doc for the full reasoning, shared with the SUM footer line.
func footerSheetTabs(names []string, current, maxWidth int) string {
	if len(names) <= 1 {
		return ""
	}
	tabs := make([]string, len(names))
	for i, n := range names {
		label := fmt.Sprintf("%d:%s", i+1, n)
		if i == current {
			tabs[i] = "[" + label + "]"
		} else {
			tabs[i] = label
		}
	}
	return truncateWithHint(strings.Join(tabs, " "), helpMoreHint, maxWidth)
}

// sumFooterLine renders a column profile (toggleSum) as one plain-text
// line — sum, avg, min, max, then the core n:%d count, in that reading
// order — for a numeric or mixed column (sum/min/max/avg computed over
// just the values that parsed as numbers; see computeSum's doc). A purely
// non-numeric column instead gets its most frequent value and how many
// times it recurs (topValue/topCount — see sumStats' doc for why this
// replaced a plain "e.g. a, b, c" sample list), plus a unique/nonNull
// ratio; topValue is omitted when topCount <= 1 (nothing repeats, so
// "most frequent" wouldn't mean anything beyond "the first one seen").
// sumColMixed getting the same arithmetic treatment as sumColNumber,
// rather than falling to topValue/topCount like a purely non-numeric
// column, mirrors a spreadsheet's own SUM()/AVERAGE(): a real report
// (sum-comma.csv: "Hello"/"World" rows alongside "1,000"/666) asked for
// the total of whatever numbers a column has, not for the column to be
// refused entirely because it also has some text in it.
//
// Unlike the rest of the footer, this doesn't return footerSegments for
// fitFooter to fit and possibly drop whole fields from: renderFooter
// bounds the whole line (plus helpMoreHint) via truncateWithHint instead,
// which may cut into this string directly rather than dropping sum/avg/
// min/max/n as clean, whole units the way an earlier version did — see
// truncateWithHint's doc for why that tradeoff is fine now.
func sumFooterLine(r sumStats) string {
	var parts []string
	switch r.colType {
	case sumColNumber, sumColMixed:
		parts = []string{
			"sum:" + r.sumText(),
			"avg:" + sumFooterNumber(r.avg),
			"min:" + r.minText(),
			"max:" + r.maxText(),
		}
		parts = append(parts, fmt.Sprintf("n:%d", r.nonNull))
	default: // sumColText
		if r.topCount > 1 {
			// footerText, not the raw value: a "most frequent value" is
			// still an arbitrary CSV field underneath (possibly hundreds
			// of KB, possibly holding a quoted newline — see columnName's
			// doc for the same concern), so it needs the same
			// PrepareCell-then-bound treatment before reaching the
			// footer, same as the old sample values did via
			// footerSampleWidth.
			parts = append(parts, fmt.Sprintf("top:%s ×%d", footerText(r.topValue, footerSampleWidth), r.topCount))
		}
		if r.uncounted {
			parts = append(parts, "unique:"+tooManyToCount, fmt.Sprintf("n:%d", r.nonNull))
		} else {
			parts = append(parts, fmt.Sprintf("unique:%d/%d", r.unique, r.nonNull))
		}
	}
	return strings.Join(parts, "  ")
}

// sumFooterNumber renders f at full precision, in plain decimal — never
// the 'g' verb's exponential notation (e.g. "1.23457e+06") a sum
// comfortably past a million used to fall into. A spreadsheet-like glance
// at a profile wants an ordinary-looking number (Excel itself shows plain
// digits until a column gets unreasonably narrow), not scientific notation
// for what's still a very ordinary magnitude of real-world data — a direct
// report asked for this specifically.
//
// This used to round to 6 significant digits first (avg's raw division
// tail, e.g. "20875.464362677947" for a real KEN_ALL.CSV column, otherwise
// varied the footer's length column-to-column enough to flip whether
// fitFooter's width threshold dropped the sum/avg segment or not — a real
// report). A later report reversed that trade explicitly: rounding a float
// column's min/max down to a 6-digit integer (e.g. -999752.66 shown as
// -999753) made the footer look like it had lost track of the column being
// floating point at all. Full precision here can still make the resulting
// line wider column-to-column (truncateWithHint already handles that — see
// sumFooterLine), which is the accepted cost of not silently hiding digits.
func sumFooterNumber(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// Footer segment priorities: lower is dropped first when the line won't
// fit. The cursor position isn't an ordinary segment — it's fitFooter's
// right-aligned pin — and unlike every priority below prioPin, it's never
// actually reached by the drop loop: while a sum result is on screen,
// renderFooter suppresses the pin (and the name/delimiter/help
// segments) outright rather than letting it compete down at some lower
// tier — see renderFooter's early return for m.sumCol >= 0.
const (
	// prioPinSuffix is the position pin's own "NN%"/"Top"/"Bot"/"All"
	// suffix (see footerPositionSuffix) — the single most disposable thing
	// in the footer, lower even than prioHelp. **Real-terminal
	// verification caught a design mistake here**: an earlier version
	// decided whether to include the suffix with a one-time width check
	// done entirely outside fitFooter, before the segment-priority drop
	// loop ever ran (comparing core+suffix's width against the pane's
	// total width, not against what was actually left after segments
	// claimed their share). Since that comparison almost always succeeds
	// (the pin is short relative to typical widths), the suffix rode along
	// inside the pin's own near-immortal prioPin tier and structurally
	// outranked every real segment — at width 40 with a long file path, a
	// tmux capture showed the delimiter and "…30/40:1 60%" surviving while
	// the file name (prioName, revived specifically so it would be
	// visible) was the first thing dropped. That inverts what both the
	// suffix (explicitly "may be omitted if it doesn't fit") and the file
	// name (the whole point of reviving it) were supposed to do. Giving
	// the suffix its own real tier in the same drop loop as everything
	// else — rather than baking it into the pin string before the loop
	// ever sees it — is what actually makes it the first thing to go.
	prioPinSuffix = iota

	prioHelp // a first-run hint; a returning user has stopped reading it

	// prioDelim now gives way to prioName below — an earlier version of
	// this block had it the other way ("a wrong delimiter guess fails
	// silently, and the moment a parse error shows is when it's needed
	// most"), inheriting the pre-file-name-revival policy mechanically
	// instead of checking it against idea 0's own wording in
	// docs/footer.md (the file name is meant to survive by abbreviating
	// its front; the delimiter is explicitly "may be omitted if it
	// doesn't fit"). A real-terminal capture at width 40 with a long
	// path showed exactly that inversion — delimiter surviving, file
	// name gone — and asked directly, the user confirmed idea 0's
	// ordering over the silent-misdetection rationale.
	prioDelim
	prioName // the file name (see footerSegments' doc); outranks prioDelim — see prioDelim's doc for why. Includes the current sheet name for an xlsx workbook ("file:Sheet"), folded in directly rather than its own tier
	prioState
	prioAlarm // things whose absence loses data or misleads: errors, statuses

	prioPin // never dropped; only the position pin's own core ("<row>/<rows>:<col>") uses it
)

// footerSegment is one " | "-separated run of the footer, tagged with how
// willingly it can be given up.
type footerSegment struct {
	text string
	prio int
	// shrink re-renders this segment at a smaller width w instead of
	// dropping it outright, for a segment whose whole point is to survive
	// (the file name — see footerSegments' doc on prioName). nil for every
	// other segment, which fitFooter still drops whole as before. Returning
	// "" tells fitFooter there's no room for even a shrunk version, so it
	// falls back to the ordinary whole-segment drop.
	shrink func(w int) string
}

// footerGap is the minimum width between the footer's left-hand segments
// and the right-aligned position pin.
const footerGap = 2

// fitFooter joins segs with two spaces in the order given and, so long as
// it survives the same priority-based dropping segs go through, right-
// aligns the pin — ordinarily the cursor position, the one thing a pager
// must always answer — at the line's right edge. Whole segments are
// dropped — lowest priority first — until what remains fits within width.
// Ties are broken by position, so later segments go first. pinCore may be
// "" (no pin).
//
// The pin itself is two independently-droppable pieces, not one atomic
// string: pinCore ("<row>/<rows>:<col>") and pinSuffix (the "NN%"/"Top"/
// "Bot"/"All" ruler — see footerPositionSuffix), each tagged with its own
// priority exactly like any segment's. pinSuffix is only ever shown
// alongside pinCore (never on its own) and is joined to it with a single
// space, no footerGap, once both are shown. This has to be two real
// candidates in the same drop loop as segs, rather than one pre-assembled
// string decided before the loop runs — see prioPinSuffix's doc for the
// design mistake that discovering this the hard way, via a real-terminal
// capture, corrected.
//
// renderFooter always passes prioPin for pinCorePrio, high enough it's
// never actually reached by the drop loop — while a sum result is on
// screen, renderFooter suppresses the pin outright (pinCore="") rather than
// asking fitFooter to rank it lower, so this parameter has no caller left
// that varies it. pinSuffixPrio is always prioPinSuffix.
//
// Whole segments rather than a plain truncation of the joined line: cutting
// the line cuts its right-hand end, which is where the state lives, so the
// original reported symptom (a long file name eating state/status) would
// just become a long file name eating them more politely. And a half-shown
// "filtering..." or search query makes the reader squint at something
// ambiguous, where an absent "[H]" costs a reader who already knows it
// nothing. (The SUM footer line and the "g"-pending sheet tab strip no
// longer go through fitFooter at all — see truncateWithHint, which
// accepts exactly this kind of mid-word cut for those two now that both
// have a complete version one "H" press away.)
//
// The Truncate calls are backstops for a terminal narrower than pinCore
// itself; they should be unreachable in practice, since every unbounded
// input is bounded on the way in.
// fitFooter's pin is a three-part cluster — core, then an optional
// suffix, then an optional trailing hint — all right-aligned together as
// one unit, in that fixed reading order. pinHelp exists for "[H]"
// specifically (see renderFooter): a real report asked for it at the very
// right edge, past the cursor position, matching where a status line's
// mode/help indicator conventionally sits, rather than sitting to the
// left of the pin alongside the ordinary segments. It still drops before
// every ordinary segment (prioHelp is the lowest tier above prioPinSuffix
// — see the prio const block), only its position changed, not its
// willingness to give way.
func fitFooter(segs []footerSegment, pinCore, pinSuffix, pinHelp string, pinCorePrio, pinSuffixPrio, pinHelpPrio, width int) string {
	keep := make([]footerSegment, 0, len(segs))
	for _, s := range segs {
		if s.text != "" {
			keep = append(keep, s)
		}
	}
	pinCore = layout.Truncate(pinCore, width)
	coreShown := pinCore != ""
	suffixShown := coreShown && pinSuffix != ""
	helpShown := coreShown && pinHelp != ""

	pin := func() string {
		if !coreShown {
			return ""
		}
		p := pinCore
		if suffixShown {
			p += " " + pinSuffix
		}
		if helpShown {
			p += " " + pinHelp
		}
		return p
	}

	var line string
	for {
		p := pin()
		budget := width
		if p != "" {
			budget -= layout.Width(p) + footerGap
		}
		line = joinFooter(keep)
		if (len(keep) == 0 && p == "") || layout.WidthCapped(line, budget+1) <= budget {
			break
		}

		// Find the single lowest-priority thing to give up next — the pin
		// suffix and help hint compete here exactly like any segment, but
		// the core itself never does: the sentinel starts at pinCorePrio
		// and every comparison below is strict, so nothing can match it —
		// the same structural immunity the core has always had (see
		// fitFooter's own doc). Only the fallback below ever touches the
		// core, by truncating the line rather than hiding it.
		const (
			dropNone = iota
			dropSuffix
			dropHelp
			dropSeg
		)
		drop, dropPrio, dropWhat := -1, pinCorePrio, dropNone
		if suffixShown && pinSuffixPrio < dropPrio {
			dropPrio, dropWhat = pinSuffixPrio, dropSuffix
		}
		if helpShown && pinHelpPrio < dropPrio {
			dropPrio, dropWhat = pinHelpPrio, dropHelp
		}
		for i, s := range keep {
			if s.prio < dropPrio {
				drop, dropPrio, dropWhat = i, s.prio, dropSeg
			}
		}
		switch dropWhat {
		case dropSuffix:
			suffixShown = false
		case dropHelp:
			helpShown = false
		case dropSeg:
			// A shrinkable segment (the file name — see footerSegments'
			// doc) gets one re-render at exactly the room left for it,
			// rather than disappearing outright: everything else already
			// kept, joined with its separators, plus the pin, all at their
			// current width, leaves this segment budget as the remainder.
			// Cleared after use so a still-too-wide result (shouldn't
			// happen, given the arithmetic, but this is the same
			// should-be-unreachable backstop posture as fitFooter's other
			// fallbacks) falls back to an ordinary whole-segment drop
			// next time round, instead of looping on the same shrink.
			if keep[drop].shrink != nil {
				used := 2 * (len(keep) - 1)
				for i, s := range keep {
					if i != drop {
						used += layout.Width(s.text)
					}
				}
				p := pin()
				if p != "" {
					used += layout.Width(p) + footerGap
				}
				if shrunk := keep[drop].shrink(width - used); shrunk != "" {
					keep[drop] = footerSegment{text: shrunk, prio: keep[drop].prio}
					continue
				}
			}
			keep = append(keep[:drop], keep[drop+1:]...)
		default: // everything left (pin included, if still shown) is pinned
			p := pin()
			if p != "" {
				budget = width - layout.Width(p) - footerGap
			}
			line = layout.Truncate(line, max(budget, 0))
			return finishFooter(line, p, coreShown, width)
		}
	}
	return finishFooter(line, pin(), coreShown, width)
}

func finishFooter(line, pin string, pinShown bool, width int) string {
	if !pinShown {
		return line
	}
	return line + strings.Repeat(" ", max(width-layout.Width(line)-layout.Width(pin), 0)) + pin
}

func joinFooter(segs []footerSegment) string {
	parts := make([]string, len(segs))
	for i, s := range segs {
		parts[i] = s.text
	}
	return strings.Join(parts, "  ")
}

// truncateWithHint bounds content to width, reserving room for a trailing
// hint that always survives — the SUM footer line (renderFooter) and the
// "g"-pending sheet tab strip (footerSheetTabs) both use this instead of
// fitFooter's whole-segment dropping (used for the rest of the footer) or
// footerSheetTabs' old current-sheet-centered windowing. Both used to work
// hard to avoid ever cutting a value or a sheet name mid-word, on the
// reasoning that a half-shown "sum:1234…" or a chopped sheet name would
// confuse a reader more than an absent one costs them (see fitFooter's own
// doc). That reasoning no longer holds unconditionally: a sum profile now
// has a complete, unambiguous version one "H" press away
// (renderHelpSumDetail), and so does the full sheet list
// (helpSheetList), so a narrow terminal cutting either off mid-word
// here costs a curious reader nothing they can't get immediately via H —
// and always keeping the hint itself visible (so that reader knows H is
// the way to see the rest) matters more than gracefully degrading the
// content leading up to it.
//
// layout.Truncate already never splits a display cell in half and appends
// "…" when it cuts anything, so the only new risk this signature accepts
// is a value or sheet name being cut between words, not within one.
//
// hint is right-aligned to width, the same "pad out to the line's right
// edge" treatment finishFooter already gives the position pin — on
// request, since content is usually well short of width and a hint sitting
// right after it (just a couple of spaces in) read as misplaced rather
// than the trailing, right-anchored nudge it's meant to be.
func truncateWithHint(content, hint string, width int) string {
	hintWidth := layout.Width(hint)
	if content == "" || hintWidth >= width {
		return layout.Truncate(hint, width)
	}
	const minGap = 2
	budget := width - hintWidth - minGap
	if budget <= 0 {
		// width narrower than the hint (plus its minimum gap) alone — an
		// extreme backstop, like fitFooter's own Truncate calls, that
		// should be unreachable in practice since every terminal width
		// reaching here is already bounded well above this.
		return layout.Truncate(hint, width)
	}
	truncated := layout.Truncate(content, budget)
	pad := width - layout.Width(truncated) - hintWidth
	return truncated + strings.Repeat(" ", max(pad, 0)) + hint
}

// footerName renders m.filename for the footer, front-truncated ("…tail")
// rather than end-truncated when it overflows footerNameWidth. A path's
// identifying part — the file name itself — is at the end, so end-
// truncation (footerText's usual Truncate) would keep "/very/deep/…" and
// drop exactly the part worth keeping.
func footerName(path string) string {
	if path == "" {
		return ""
	}
	return layout.TruncateFront(layout.Inert(path), footerNameWidth)
}

// footerDelimiterLabel formats r (the file's detected/forced delimiter)
// for the footer as "d:" followed by its quoted-rune escaping with the
// surrounding quotes stripped — "d:," for a comma, "d:\t" for a tab — so a
// tab still reads as the two visible characters "\t" rather than
// vanishing into the padding as an actual tab byte would, exactly as
// strconv.QuoteRune's escaping already handled before this only added the
// "d:" prefix in front of it.
func footerDelimiterLabel(r rune) string {
	q := strconv.QuoteRune(r)
	return "d:" + q[1:len(q)-1]
}

// footerSegments is everything the footer says besides the pinned cursor
// position: which file, read how, and what the viewer was asked to do.
// renderFooter only ever calls this when no sum result is on screen
// (m.sumCol < 0) — see its doc for why "S" now bypasses this and
// fitFooter entirely instead of competing for a spot here.
func (m *Model) footerSegments() []footerSegment {
	var segs []footerSegment
	// The editor-convention "modified" indicator, vim's own trailing
	// "[+]" on the file name (vim's window title shows the bracketed
	// form this way — a bare "+" reads too easily as part of the path
	// itself, especially once front-truncation is in the mix) rather
	// than a separate segment — folded in here now that the name
	// itself is shown again (it used to be its own segment while the
	// footer showed no name at all to attach it to). Appended after
	// truncation, never before, so a long dirty path always ends in
	// "...name [+]", never chops the marker away. The quit
	// confirmation still owns the actual data-loss guard (with the
	// count); this is just ambient awareness.
	// Sheet name folded directly into the file name as "file:Sheet",
	// on request, rather than a separate segment — only present for an
	// xlsx workbook (see NewWorkbook) with more than one sheet, since
	// a plain CSV or a single-sheet workbook has nothing gt/gT could
	// switch to, so there's nothing here worth naming. Just the
	// current sheet's own name — enough to answer "which sheet am I
	// on" without permanently spending footer width on every other
	// sheet's name too. While "g" is buffered (en route to
	// "gt"/"gT"/"gg" — see handleKey) View takes over the whole line
	// with the full tab strip instead of calling footerSegments at all
	// (see its promptOpen-style switch), so this branch never runs
	// during that window. Building the combined string before
	// footerName's front-truncation, rather than bounding the sheet
	// name on its own the way it used to, means a long path truncates
	// from its own front and still keeps ":Sheet" intact at the tail —
	// the same "keep the identifying end visible" behavior
	// footerName already exists for, now covering this too.
	raw := layout.Inert(m.filename)
	if m.workbook != nil && len(m.sheetNames) > 1 {
		raw += ":" + layout.Inert(m.sheetNames[m.sheetIndex])
	}
	dirty := m.anyDirty()
	const marker = " [+]"
	markerWidth := 0
	if dirty {
		markerWidth = layout.Width(marker)
	}
	// render treats w as the segment's whole output budget (name plus the
	// dirty marker, when shown), not just the name's own share of it — the
	// shape fitFooter's shrink path needs, since it only knows the total
	// room left for the segment as a whole. The initial call below passes
	// footerNameWidth+markerWidth so the name itself still gets a full
	// footerNameWidth first, exactly like the fixed-width construction
	// this replaced, with the marker riding along additively on top.
	render := func(w int) string {
		name := layout.TruncateFront(raw, w-markerWidth)
		if dirty && name != "" {
			name += marker
		}
		return name
	}
	segs = append(segs, footerSegment{
		text: render(footerNameWidth + markerWidth), prio: prioName, shrink: render,
	})
	// The delimiter says how the file was read. It's shown
	// unconditionally, even for the overwhelmingly common comma: it's
	// a guess (see csvindex.DetectDelimiter) that reinterprets every
	// row, and showing it only when it's surprising would make its
	// absence ambiguous — comma, or a build without this? A bare
	// quoted rune ('\t' etc.) used to stand for this alone, but a
	// direct request pointed out it doesn't read as unambiguously "the
	// delimiter" the way an explicit "d:" label does — see
	// footerDelimiterLabel.
	segs = append(segs, footerSegment{text: footerDelimiterLabel(m.file.Delimiter()), prio: prioDelim})
	segs = append(segs, footerSegment{text: footerText(m.statusMsg, footerStatusWidth), prio: prioAlarm})
	if notice := m.skippedNotice(); notice != "" {
		segs = append(segs, footerSegment{text: notice, prio: prioAlarm})
	}
	if notice := m.inputCutOff(); notice != "" {
		segs = append(segs, footerSegment{text: footerText(notice, footerStatusWidth), prio: prioAlarm, shrink: shortCutOff})
	}
	// The rest of these are all the same shape — a bool flag paired with a
	// fixed "still working" message, all at prioState — collapsed into one
	// table rather than five near-identical "if flag { append(...) }"
	// blocks. Order matters: fitFooter breaks same-priority ties by
	// position (later segments drop first), so this table's order is the
	// same order the blocks used to append in.
	for _, s := range [...]struct {
		active bool
		text   string
	}{
		// gt/gT to a sheet that hasn't finished loading yet (see
		// xlsxindex.Workbook) sets pendingSheet rather than blocking, so
		// without this the grid would just sit still with no sign anything
		// is happening until it completes on its own via the next tickMsg.
		{m.pendingSheet >= 0, "loading " + m.sheetKind() + "..."},
		{m.sorting, "sorting..."},
		// No echo of the last search query: a search is a completed action
		// whose result is the cursor sitting on the match, not ongoing
		// state — less and vi show nothing either, and n/N need only the
		// retained searchQuery field, not a display of it. Only the
		// in-progress scan gets a segment.
		{m.searching, "searching..."},
		{m.filtering, "filtering..."},
		{m.summing, "summing..."},
		{!m.previewReady(), "calculating..."},
	} {
		if s.active {
			segs = append(segs, footerSegment{text: s.text, prio: prioState})
		}
	}
	if m.filterQuery != "" {
		// No match count: the position pin's denominator is already the
		// filtered universe's size, so repeating it here would say the same
		// number twice. The filter itself is different in kind from a
		// search: it keeps rows hidden for as long as it's active, and with
		// no indicator those rows would just be silently missing (less
		// itself keeps a filter visible the same way, by changing its
		// prompt to "&").
		segs = append(segs, footerSegment{text: filterPrompt(m.filterExtended) + footerText(m.filterQuery, footerQueryWidth), prio: prioState})
	}
	// "[H]" itself isn't here — see renderFooter, which passes it to
	// fitFooter as the pin's trailing part instead, so it lands at the
	// line's very right edge rather than among these left-flowing
	// segments.
	return segs
}

// footerPosition is the right-aligned pin: "<row>/<rows>:<col>", where the
// old "row N/M col C" and "N rows"/"N rows indexed" segments merged — the
// denominator is the row count (of the filtered universe, when a filter is
// active), with a "+" while the background index is still growing it, the
// pager convention for "there's more coming". Queried live from the file
// rather than via the tick-updated indexingDone so the "+" clears the
// moment indexing does.
//
// The Excel-style cell reference (excelCellRef, e.g. "F4") is appended
// alongside the numeric position, on request — for a CSV session just as
// much as an xlsx one: a spreadsheet user thinks in column letters, not
// "col 6", and the numeric form alone gave no way to tell which cell a
// formula shown elsewhere (expandedFormulaLine) actually refers to without
// counting columns by hand.
func (m *Model) footerPosition() string {
	progress := ""
	if !m.file.Indexed() {
		progress = "+"
	}
	// With no data row there is no cell to name: "1/1" and a reference
	// would point at a row the grid doesn't have.
	if m.dataRowCount() == 0 {
		return fmt.Sprintf("0/0%s:%d", progress, m.col+1)
	}
	pos := fmt.Sprintf("%d/%d%s:%d", m.row+1, m.maxRow()+1, progress, m.col+1)
	if ref := m.excelCellRef(); ref != "" {
		pos += " " + ref
	}
	return pos
}

// excelCellRef returns the Excel-style cell reference ("F4") for the
// cursor's current position, for a plain CSV session just as much as an
// xlsx one — on request: it's the same column-letter-plus-row-number
// convention Excel and most spreadsheet tools use for any tabular file,
// not something specific to an actual xlsx workbook underneath.
// xlsxindex.CellRef is pure arithmetic wrapping excelize's own
// column-letter conversion (no file access), so it applies just as well to
// a CSV's row/column position as to a real worksheet cell. Uses
// m.dataRow(m.row), the same underlying-row mapping cellValue/cellFormula
// use, so the reference still names the right row while a filter has the
// on-screen row numbering out of step with the file's own rows; the row
// number itself counts every line from the very first as row 1 (m.headerRows
// folded in), matching how a spreadsheet numbers rows whether or not that
// first line is a header.
func (m *Model) excelCellRef() string {
	dr := m.dataRow(m.row)
	ref, err := xlsxindex.CellRef(m.col, dr, m.headerRows)
	if err != nil {
		return ""
	}
	return ref
}

// footerPositionSuffix is the vim-ruler-style companion to footerPosition:
// "NN%", or "Top"/"Bot"/"All" at the edges, matching vim's own ordering —
// "All" whenever the whole file already fits in one screen (no scrolling
// possible at all), checked before "Top"/"Bot" so a short file's cursor on
// row 0 reads "All", not "Top". Cursor-row-based rather than vim's own
// topmost-visible-line basis, to match footerPosition's own cursor-centric
// "<row>/<rows>:<col>" rather than introduce a second, different notion of
// "where am I" into the same pin.
//
// Empty while the background index is still growing the denominator (the
// same condition that drives footerPosition's own "+"): a percentage
// against a total that's still climbing would misrepresent progress rather
// than position.
func (m *Model) footerPositionSuffix() string {
	if !m.file.Indexed() {
		return ""
	}
	total := m.maxRow() + 1
	switch {
	case total <= m.visibleDataRows():
		return "All"
	case m.row == 0:
		return "Top"
	case m.row == m.maxRow():
		return "Bot"
	default:
		return fmt.Sprintf("%d%%", m.row*100/total)
	}
}

// helpMoreHint is the shared nudge toward a complete, unbounded version
// that's one "H" press away — the SUM footer line's profile
// (renderHelpSumDetail) and the "g"-pending sheet tab strip's full sheet
// list (helpSheetList) both use it, via truncateWithHint. Carried
// plain, unstyled, since truncateWithHint's own width accounting isn't
// ANSI-aware; both callers restyle it faint afterward, once their line's
// width is locked in and ANSI escapes added at that point no longer affect
// anything still being measured.
const helpMoreHint = "H for more"

// renderFooter returns the footer's single line, already fitted to width.
// Callers must not add a trailing newline: View's line budget counts on the
// footer being exactly footerRows tall.
//
// While a sum result is on screen (m.sumCol >= 0), this bypasses
// fitFooter/footerSegments entirely: "S" earns the whole line (see
// sumFooterLine and truncateWithHint), so there's nothing left for the
// position pin, "[H]", or any of footerSegments' usual content to compete
// for a spot in.
func (m *Model) renderFooter(width int) string {
	if m.statusMsg != "" && len(m.statusWordings) > 0 {
		return footerErrorStyle.Render(firstFitting(width, m.statusWordings...))
	}
	if m.sumCol >= 0 {
		// The profile owns the line, but not over the unsaved marker or a
		// message: a save failing, or a search finding nothing, while it is
		// shown would otherwise go unnoticed.
		var prefix, errText string
		if m.anyDirty() && width >= len("[+] ") {
			prefix = "[+] "
		}
		// A sum of only the part that came looks like the whole one.
		if m.inputCutOff() != "" && width >= len(prefix+cutOffLabel)+2 {
			prefix += cutOffLabel + "  "
		}
		if room := width - layout.Width(prefix) - 2; m.statusMsg != "" && room > 0 {
			errText = footerText(m.statusMsg, room)
			prefix += errText + "  "
		}
		line := truncateWithHint(sumFooterLine(m.sumResult), helpMoreHint, max(width-layout.Width(prefix), 0))
		line = strings.Replace(line, helpMoreHint, hintStyle.Render(helpMoreHint), 1)
		if errText != "" && m.statusKind == statusError {
			// Styled after measuring, as elsewhere: layout.Width isn't
			// ANSI-aware.
			prefix = strings.Replace(prefix, errText, footerErrorStyle.Render(errText), 1)
		}
		return prefix + line
	}

	// "[H]" rides along as the pin's own trailing part rather than an
	// ordinary footerSegment, so it lands past the cursor position at
	// the line's very right edge — a real report wanted help/hint text
	// there, matching where a status line's mode indicator
	// conventionally sits, rather than to the left of the pin among
	// name/delimiter. See fitFooter's doc for how it still keeps
	// its old (lowest-but-one) drop priority despite the new position.
	// Was "[?]" until "?" became SearchBackward and help moved to "H".
	pinCore, pinSuffix, pinHelp := m.footerPosition(), m.footerPositionSuffix(), "[H]"
	line := fitFooter(m.footerSegments(), pinCore, pinSuffix, pinHelp, prioPin, prioPinSuffix, prioHelp, width)

	// Rows cut off or with quotes out of place are always alarming, so
	// this notice is unconditionally footerErrorStyle rather than going
	// through statusKind (it isn't statusMsg at all — see footerSegments).
	// Restyled here, after fitFooter, for the same reason helpMoreHint is:
	// fitFooter's drop loop measures with layout.Width, which isn't
	// ANSI-aware, so adding escapes before that point would throw off
	// every width check for the rest of the line.
	if notice := m.skippedNotice(); notice != "" {
		line = strings.Replace(line, notice, footerErrorStyle.Render(notice), 1)
	}

	if m.inputCutOff() != "" {
		// Where there isn't room for it and the position, it goes first.
		if notice := unsavedBefore(m.anyDirty(), cutOffLabel); !strings.Contains(line, cutOffLabel) && len(notice) <= width {
			line = firstFitting(width, notice+"  "+pinCore, notice)
		}
		line = strings.Replace(line, cutOffLabel, footerErrorStyle.Render(cutOffLabel), 1)
	}

	// m.statusMsg itself is restyled by kind (see setStatus) the same
	// way — statusNeutral (the zero value, and the const clear sites set
	// it back to) intentionally falls through unstyled, matching every
	// message's appearance before statusKind existed.
	if status := footerText(m.statusMsg, footerStatusWidth); status != "" {
		switch m.statusKind {
		case statusError:
			line = strings.Replace(line, status, footerErrorStyle.Render(status), 1)
		case statusSuccess:
			line = strings.Replace(line, status, footerSuccessStyle.Render(status), 1)
		}
	}

	return line
}

// expandedViewportHeight is how many lines of a wrapped cell modeExpandedCell
// shows at once, reserving one line at the bottom for the scroll hint (see
// renderExpandedCell) and, for an xlsx formula cell, one more line above the
// content for the formula banner (see expandedFormulaLine).
func (m *Model) expandedViewportHeight() int {
	budget := 1
	if m.expandedFormulaLine() != "" {
		budget++
	}
	return max(m.height-budget, 1)
}

// expandedFormulaLine returns the "formula: =B2*2" banner modeExpandedCell
// shows above an xlsx formula cell's value, or "" for a plain value cell
// (any csvindex.File) or a non-xlsx session — in both of those cases
// there's no spreadsheet cell behind the string to ask xlsxindex.Workbook
// about. Truncated to one line rather than wrapped like the cell's own
// content: formulas are normally short, and keeping this a single line
// visually separates "the formula" from "the value" instead of letting a
// rare long one blend into the wrapped content below it.
//
// A screen of less than 3 lines has no room for it beside the value.
func (m *Model) expandedFormulaLine() string {
	if m.height < 3 {
		return ""
	}
	dr := m.dataRow(m.row)
	formula, ok := m.cellFormula(dr, m.col)
	if !ok {
		return ""
	}
	return layout.Truncate("formula: "+layout.Inert(formula), m.width)
}

// cellFormula returns the formula effectively behind data row dr, column
// col in the current sheet, and whether there actually is one — the
// shared lookup behind both expandedFormulaLine's banner and
// editSeedValue's choice of what to seed $EDITOR with.
//
// A pending, unsaved Overlay edit takes priority over whatever's on disk
// (mirroring cellValue's own overlay-first resolution): reopening "v" on a
// cell just edited to a new formula should seed that new formula, not the
// stale on-disk one, and "V" 's banner should show it too, without waiting
// for a save. An overlay edit that isn't a formula (doesn't start with
// "=") means the cell was deliberately turned into a plain value, so
// ok=false — same as a plain value cell with no pending edit at all.
//
// Falls through to Workbook.FormulaAt when there's no overlay entry.
// Always ok=false for a plain CSV session (m.workbook == nil): there's no
// spreadsheet cell behind the string to ask xlsxindex.Workbook about.
func (m *Model) cellFormula(dr, col int) (string, bool) {
	if v, ok := m.overlay.Get(m.editHome(m.sheetIndex, dr, col)); ok {
		if strings.HasPrefix(v, "=") {
			return v, true
		}
		return "", false
	}
	if m.workbook == nil {
		return "", false
	}
	return m.workbook.FormulaAt(m.sheetIndex, dr, col, m.headerRows)
}

// editSeedValue is what startExternalEdit hands $EDITOR as data row dr,
// column col's starting content: the formula behind the cell, if it has
// one, so it can actually be seen and edited — cellValue alone only ever
// has the computed result, with no way to tell it apart from a plain value
// cell holding that same string — and the whole number behind one in a
// number format, which may show it rounded (see xlsxindex.Workbook.EditText).
// Any other cell is given as it is, with the line breaks it has, where
// cellValue has an LF for a CRLF. ok is false when the cell can't be read.
func (m *Model) editSeedValue(dr, col int) (value string, ok bool) {
	if formula, ok := m.cellFormula(dr, col); ok {
		return formula, true
	}
	edit, edited := m.shownEdits().Get(dr, col)
	if m.workbook != nil {
		if text, ok := m.workbook.EditText(m.sheetIndex, dr, col, m.headerRows, edit, edited); ok {
			return text, true
		}
	}
	if edited && strings.Contains(edit, "\r\n") {
		return edit, true
	}
	if value, ok := m.editedValue(dr, col); ok {
		return value, true
	}
	value, err := m.file.CellAsWritten(dr+m.headerRows, col)
	return value, err == nil
}

// enteredValue is the edit that typed typed into data row dr, column col of
// sheet makes: in an xlsx cell with a number format, the number it means
// there (see xlsxindex.Workbook.EnteredValue).
func (m *Model) enteredValue(sheet, dr, col int, typed string) string {
	if m.workbook == nil {
		return typed
	}
	return m.workbook.EnteredValue(sheet, dr, col, m.headerRows, typed)
}

// renderExpandedCell shows a cell's full content (per AGENTS.md, "v/Enter:
// 現在セルを全体表示(省略解除)" — nothing may stay omitted here, unlike the
// grid which always truncates), wrapped to the terminal width and scrolled
// with handleExpandedCellKey. A cell can be hundreds of KB in real CSVs
// (this project's own sample data has one), so it's wrapped rather than
// dumped as one huge unbroken write, and only the current viewport window
// of lines is joined into the rendered string.
func (m *Model) renderExpandedCell() string {
	wrapped, ok := m.expandedLines()
	if !ok {
		width := max(m.width, 1)
		lines := append(wrapWords("(cell unavailable)", width), "")
		lines = append(lines, wrapWords("press any other key to go back", width)...)
		return strings.Join(lines[:clamp(m.height, 1, len(lines))], "\n")
	}

	height := m.expandedViewportHeight()
	lines := wrapped.Lines(m.expandedScroll, height)
	count, all := wrapped.Known()
	if len(lines) < height { // scrolled past the end
		m.expandedScroll = clamp(m.expandedScroll, 0, max(count-height, 0))
		lines = wrapped.Lines(m.expandedScroll, height)
	}
	end := m.expandedScroll + len(lines)
	view := strings.Join(lines, "\n")
	view += strings.Repeat("\n", height-len(lines))

	if formulaLine := m.expandedFormulaLine(); formulaLine != "" {
		view = formulaLine + "\n" + view
	}

	if m.height == 1 {
		return view
	}
	total := strconv.Itoa(count)
	if !all {
		total += "+" // more were not wrapped yet, as rows not indexed yet
	}
	position := fmt.Sprintf("line %d-%d/%s | ", m.expandedScroll+1, end, total)
	return view + "\n" + firstFitting(m.width,
		position+"j/k/space/ctrl-b/g/G scroll | v edit | any other key: back",
		position+"j/k scroll | v edit | q: back",
		"j/k scroll | v edit | q: back",
		"v edit | q: back",
		"q: back")
}

// renderHelpSumDetail appends the current column's full profile (toggleSum)
// to the "H" help screen, one field per line — the same escape hatch from
// fitFooter's width-driven segment dropping that a dedicated full-screen
// mode used to provide (modeExpandedSum/renderExpandedSum), folded into
// "H" instead: a sum's whole profile is at most a handful of lines, never
// enough to need the scroll keys that mode reserved for it, and "H"
// already has the exact same "append session-specific content beneath the
// static keybinding list" precedent for a workbook's sheet names (see
// helpSheetList). Returns nil when no sum is active (m.sumCol < 0),
// matching helpSheetList's own "nothing to add" convention — unlike
// the old full-screen mode, there's no separate view left open to show a
// "(sum cleared)" fallback in if toggleSum's result goes stale out from
// under it.
//
// Samples aren't capped to footerSampleWidth here — the whole point of
// this section is to stop hiding things — though since sumFooterNumber now
// shows full precision too, sum/avg/min/max no longer differ from the
// footer's numbers at all; this section's only remaining difference from
// the footer is showing every field on its own line instead of being
// subject to truncateWithHint's width-driven truncation.
func (m *Model) renderHelpSumDetail() []string {
	if m.sumCol < 0 {
		return nil
	}

	r := m.sumResult
	content := []string{"  column: " + m.columnName(m.sumCol)}
	if r.colType == sumColNumber || r.colType == sumColMixed {
		content = append(content,
			fmt.Sprintf("  %-6s %s", "sum", r.sumText()),
			fmt.Sprintf("  %-6s %s", "avg", sumFooterNumber(r.avg)),
			fmt.Sprintf("  %-6s %s", "min", r.minText()),
			fmt.Sprintf("  %-6s %s", "max", r.maxText()),
		)
	} else if r.topCount > 1 {
		// Same display-only kana composition the grid gets via
		// PrepareCell; topValue bypasses footerSampleWidth's cap on
		// purpose (full value) but still needs the renderer-width
		// workaround. Omitted entirely when topCount <= 1 (every value in
		// the column is distinct) — see sumStats' doc for why "most
		// frequent" isn't worth showing then.
		content = append(content, fmt.Sprintf("  %-6s %s ×%d", "top", layout.ComposeVoicedKana(layout.Inert(r.topValue)), r.topCount))
	}
	unique := strconv.Itoa(r.unique)
	if r.uncounted {
		unique = tooManyToCount
	}
	content = append(content,
		fmt.Sprintf("  %-6s %d", "n", r.nonNull),
		fmt.Sprintf("  %-6s %s", "unique", unique),
	)

	lines := layout.Wrap(strings.Join(content, "\n"), max(m.width, 1))
	heading := wrapStyled(helpSectionStyle, "Sum", max(m.width, 1))
	return append(append([]string{""}, heading...), lines...)
}

// SaveBehaviorLines describes, one keybinding-help line each for "v" and
// "w", how editing and saving behave — which hinges on whether a default
// save path is available: true for a real file (every edit autosaves
// there; "w" is mostly a manual fallback), false for piped stdin (no file
// to autosave to, so "w" prompts for a path). isWorkbook narrows the
// hasDefaultPath=true case further: an xlsx session never autosaves (see
// editorFinishedMsg's m.workbook == nil guard) since a workbook save
// rewrites the entire file rather than just the edited row, so "w" is
// required there rather than merely a fallback. It's exported so the
// CLI's own -h help text (cmd/csvless) can render the same, single-source
// wording instead of a hand-copied duplicate that could drift out of sync
// with what "H" actually shows inside the running viewer — the in-app
// help (renderHelp) always knows the real answer for the open session, so
// it just calls this with that; the CLI help doesn't (it's shown before
// any file is opened, so it doesn't yet know whether the eventual file
// will be xlsx), so it calls this with isWorkbook=false, describing the
// plain-file (CSV) case that's the common one for that generic listing.
func SaveBehaviorLines(hasDefaultPath, isWorkbook bool) (editLine, saveLine string) {
	switch {
	case hasDefaultPath && isWorkbook:
		return "v                edit cell in $EDITOR (w to save workbook)",
			"w                save workbook (no autosave)"
	case hasDefaultPath:
		return "v                edit cell in $EDITOR (autosaves on exit)",
			"w                save now (usually redundant)"
	default:
		return "v                edit cell in $EDITOR (in-memory until w)",
			"w                save (prompts for a path)"
	}
}

// HelpEntry is one keybinding-help line, split into its key label and
// description. Exported so cmd/csvless's own "-h" text can render the same
// entries HelpSections returns instead of a hand-copied duplicate that
// could drift out of sync with what "H" actually shows inside the running
// viewer — the two lists briefly did exactly that a few times while this
// keymap was being extended (a key added to one, forgotten in the other).
type HelpEntry struct{ Keys, Desc string }

// HelpSection groups related HelpEntry rows under a title (rendered bold
// via helpSectionStyle in the in-app "H" screen; cmd/csvless's plain-text
// "-h" prints the same title unstyled) — purely a presentation grouping of
// the same keybindings HelpSections always lists, not a change to what's
// bound.
type HelpSection struct {
	Title   string
	Entries []HelpEntry
}

// HelpSections returns the canonical, single-source-of-truth list of
// keybinding entries this project documents, in the same grouping both the
// in-app "H" help screen (renderHelp) and the CLI's own "-h" text
// (cmd/csvless's helpText) render from. editEntry/saveEntry are the two
// exceptions "v"/"w" to leaving every entry hardcoded here: their wording
// depends on runtime context SaveBehaviorLines resolves (whether a default
// save path exists, xlsx or not) — renderHelp asks it for the real answer
// for the open session, while cmd/csvless's "-h" runs before any file is
// opened and doesn't have one yet, so each caller supplies whatever pair
// fits its own situation rather than this function guessing.
func HelpSections(editEntry, saveEntry HelpEntry) []HelpSection {
	return []HelpSection{
		{"Movement", []HelpEntry{
			{"h / ←", "move left"},
			{"l / →", "move right"},
			{"j / ↓ / CR", "move down one line"},
			{"k / ↑", "move up one line"},
			{"f / C-f / SPACE", "page down"},
			{"b / C-b", "page up"},
			{"d / C-d", "half page down"},
			{"u / C-u", "half page up"},
			{"g / < / gg", "first row (bare \"g\" waits ~400ms for gg/gt/gT before firing)"},
			{"G / >", "last row"},
			{"<n>G", "jump to row n"},
			{"gt / gT / :n / :p", "next / previous sheet (xlsx) or file (several CSVs)"},
			{"0 / $", "first / last column"},
		}},
		{"Cells", []HelpEntry{
			{"V", "show full cell content, read-only (j/k/f/b/d/u/g/G scroll)"},
			editEntry,
			saveEntry,
			{"U", "undo to original (edits underlined)"},
			{"y", "copy current cell to clipboard"},
			{"p", "paste clipboard contents into current cell"},
		}},
		{"Search & Filter", []HelpEntry{
			{"/", "search forward"},
			{"?", "search backward"},
			{"n / N", "next / previous match"},
			{"&", "filter rows (Tab in the prompt for comparisons/regex)"},
		}},
		{"Sort & Sum", []HelpEntry{
			{"s", "sort by current column (asc ▲ -> desc ▼ -> off)"},
			{"S", "sum/avg/min/max (S again: off; H: full precision)"},
		}},
		{"Other", []HelpEntry{
			{"Esc / C-c", "stop a search, filter, sort or S"},
			{"C-z", "suspend; fg in the shell goes on (not on Windows)"},
			{"q", "quit"},
			{"H", "this help"},
		}},
	}
}

// renderHelpEntries renders entries with their key labels bolded and
// padded to keyWidth (computed globally across every section by
// renderHelp, not just this one, so descriptions line up in the same
// column screen-wide). layout.Width, not plain len(): key labels include
// arrow-key symbols (←/→/↑/↓), each a 3-byte UTF-8 rune that displays as a
// single column — len()'s byte count overstates their width, which used
// to under-pad every arrow-containing entry by 2 columns relative to
// plain-ASCII ones of the same displayed length, visibly misaligning the
// Movement section's "move"/"page" columns (real-terminal screenshot).
//
// A description too long for width goes on under itself. Where that would
// leave it less than minHelpDescWidth, it goes below its keys instead.
func renderHelpEntries(entries []HelpEntry, keyWidth, width int) []string {
	const minHelpDescWidth = 20
	indent := keyWidth + 2
	var lines []string
	for _, e := range entries {
		if width-indent < minHelpDescWidth {
			lines = append(lines, wrapStyled(helpKeyStyle, e.Keys, width)...)
			lines = append(lines, wrapWords(e.Desc, width)...)
			continue
		}
		start := helpKeyStyle.Render(e.Keys) + strings.Repeat(" ", indent-layout.Width(e.Keys))
		for _, l := range wrapWords(e.Desc, width-indent) {
			lines = append(lines, start+l)
			start = strings.Repeat(" ", indent)
		}
	}
	return lines
}

// helpSheetList lists every sheet gt/gT/<n>gt can reach (see
// visibleSheetsForTabs), one per line with the same 1-based numbering
// footerSheetTabs uses in the footer's own tab strip — added on request:
// the footer's own tab strip (shown while "g" is pending, which now waits
// indefinitely for a multi-sheet workbook rather than timing out — see
// keySeqTimeout's doc) only has one line to work with, so on a narrow
// terminal or a workbook with many sheets it windows down to whatever fits
// around the current sheet and never shows the rest. This list has no such
// width constraint: "H" scrolls, and each sheet gets its own line, wrapped
// where it is too long. Returns none for a plain CSV (m.workbook == nil)
// or a single-sheet workbook, matching every other sheet-switching
// affordance's same-condition no-op.
//
// The current sheet is marked with a leading "* " rather than
// footerSheetTabs' "[...]" bracketing — on request, since a marker at the
// very start of the line is easier to spot scanning down a one-per-line
// list than brackets you have to read both ends of; the footer's own
// single-line tab strip is a different context (inline among several
// names sharing the line, where the brackets bound just the one item) and
// keeps its own convention unchanged.
func (m *Model) helpSheetList() (heading string, sheets []string) {
	if m.sheets == nil {
		return "", nil
	}
	visNames, _, visCurrent := visibleSheetsForTabs(m.sheets, m.sheetNames, m.sheetIndex)
	if len(visNames) <= 1 {
		return "", nil
	}
	heading = "Sheets"
	if m.files != nil {
		heading = "Files"
	}
	for i, name := range visNames {
		marker := "  "
		if i == visCurrent {
			marker = "* "
		}
		sheets = append(sheets, marker+fmt.Sprintf("%d:%s", i+1, name))
	}
	return heading, sheets
}

// helpViewportHeight is how many lines of the help show at once: the last
// line of the screen says how to go back.
func (m *Model) helpViewportHeight() int { return max(m.height-1, 1) }

// renderHelp is the part of the help on screen, with a line of its own
// below it that says how to go back.
func (m *Model) renderHelp() string {
	lines := m.helpLines()
	height := m.helpViewportHeight()
	m.helpScroll = clamp(m.helpScroll, 0, max(len(lines)-height, 0))
	end := min(m.helpScroll+height, len(lines))
	view := strings.Join(lines[m.helpScroll:end], "\n") + strings.Repeat("\n", height-(end-m.helpScroll))
	if m.height == 1 {
		return view
	}
	position := fmt.Sprintf("line %d-%d/%d | ", m.helpScroll+1, end, len(lines))
	// Said here too: the help's own line about it scrolls away.
	if notice := cutOffLabel + " | "; m.inputCutOff() != "" && m.width >= len(notice+"q: back") {
		return view + "\n" + footerErrorStyle.Render(cutOffLabel) + hintStyle.Render(" | "+firstFitting(m.width-len(notice),
			position+"j/k scroll | q: back",
			"j/k scroll | q: back",
			"q: back"))
	}
	return view + "\n" + hintStyle.Render(firstFitting(m.width,
		position+"j/k/space/ctrl-b/g/G scroll | any other key: back",
		position+"j/k scroll | q: back",
		"j/k scroll | q: back",
		"q: back"))
}

// helpLines is the whole help.
func (m *Model) helpLines() []string {
	editLine, saveLine := SaveBehaviorLines(m.savePath != "", m.workbook != nil)
	// SaveBehaviorLines returns whole "key<spaces>description" strings
	// (shared verbatim with cmd/csvless's own -h text — see its doc), not
	// a key/desc pair, so its own hardcoded padding would otherwise leave
	// the Cells section's description column jagged against every other
	// entry's dynamically-computed keyWidth. The key is always exactly
	// "v"/"w" (a single rune), so it's safe to split it back off here
	// without touching SaveBehaviorLines' signature or cmd/csvless's use
	// of it.
	editEntry := HelpEntry{"v", strings.TrimSpace(editLine[1:])}
	saveEntry := HelpEntry{"w", strings.TrimSpace(saveLine[1:])}
	sections := HelpSections(editEntry, saveEntry)

	keyWidth := 0
	for _, s := range sections {
		for _, e := range s.Entries {
			keyWidth = max(keyWidth, layout.Width(e.Keys))
		}
	}

	width := max(m.width, 1)
	lines := append(wrapStyled(helpTitleStyle, "csvless keybindings (vi/less-style)", width), "")
	// The footer front-truncates the file name to footerNameWidth (see
	// footerSegments), so this is the one place the full path is reachable
	// in a running session without triggering a save — wrapped rather than left
	// to run off the right edge, since being complete is the entire reason
	// this line is here. Left unstyled: TestHelp_Wraps... pins this line's raw "file:" prefix
	// and plain width.
	lines = append(lines, layout.Wrap("file: "+layout.Inert(m.filename), max(m.width, 1))...)
	if notice := m.inputCutOff(); notice != "" {
		lines = append(lines, wrapStyled(footerErrorStyle, notice, width)...)
	}
	// The footer shows the delimiter as a terse "d:," (footerDelimiterLabel)
	// to save room; this is where it's spelled out for anyone wondering
	// what that was.
	lines = append(lines, wrapWords("delimiter: "+strconv.QuoteRune(m.file.Delimiter()), width)...)
	if heading, sheets := m.helpSheetList(); len(sheets) > 0 {
		lines = append(lines, "")
		lines = append(lines, wrapStyled(helpSectionStyle, heading, width)...)
		for _, sheet := range sheets {
			lines = append(lines, wrapWords(sheet, width)...)
		}
	}
	lines = append(lines, m.renderHelpSumDetail()...)

	for _, s := range sections {
		lines = append(lines, "")
		lines = append(lines, wrapStyled(helpSectionStyle, s.Title, width)...)
		lines = append(lines, renderHelpEntries(s.Entries, keyWidth, width)...)
	}

	lines = append(lines, "")
	lines = append(lines, wrapWords("footer: <file> [+] = unsaved edits, + after <rows> = still indexing", width)...)
	lines = append(lines, wrapWords("  right edge: <row>/<rows>:<col> <cell> Top/Bot/All/NN%", width)...)
	return lines
}

// firstFitting is the first of wordings that width has room for, or the
// last one cut to it.
func firstFitting(width int, wordings ...string) string {
	for _, w := range wordings {
		if layout.Width(w) <= width {
			return w
		}
	}
	return layout.Truncate(wordings[len(wordings)-1], width)
}

// wrapWords breaks s into lines of at most width cells at its spaces, and
// inside a word only where the word alone is wider.
func wrapWords(s string, width int) []string {
	var lines []string
	words := strings.Split(s, " ")
	line := words[0]
	for i := 0; ; i++ {
		if layout.Width(line) > width {
			cut := layout.Wrap(line, width)
			lines = append(lines, cut[:len(cut)-1]...)
			line = cut[len(cut)-1]
		}
		if i+1 == len(words) {
			return append(lines, line)
		}
		next := words[i+1]
		if joined := line + " " + next; layout.Width(joined) <= width || layout.Width(next) > width {
			line = joined
		} else {
			lines = append(lines, line)
			line = next
		}
	}
}

// wrapStyled is wrapWords with style on each line.
func wrapStyled(style lipgloss.Style, s string, width int) []string {
	lines := wrapWords(s, width)
	for i, l := range lines {
		lines[i] = style.Render(l)
	}
	return lines
}

// skippedNotice is the footer's notice of rows on screen that couldn't be
// read, the file having been cut short (see cutNotice), or that aren't
// valid CSV and are shown as written.
func (m *Model) skippedNotice() string {
	if notice := m.cutNotice(); notice != "" {
		return notice
	}
	if m.malformedRows > 0 {
		return fmt.Sprintf("misplaced quotes: %d rows on screen", m.malformedRows)
	}
	return ""
}
