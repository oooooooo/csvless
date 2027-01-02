// Command csvless views a CSV file the way less views text: it shows the
// beginning immediately and keeps indexing the rest in the background, so
// opening a huge file never means waiting for it to fully load first.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/fileset"
	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/tui"
	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// version is overwritten at build time via
// -ldflags "-X main.version=vX.Y.Z" (see .github/workflows/release.yml).
// Left as "dev" for local `go build`/`go run`.
var version = "dev"

func main() {
	// Made before anything else, as crush makes its own: a signal ends ctx
	// from here on, while stdin is buffered or a workbook opens too, and
	// csvless ends by it once run's deferred cleanup is done.
	ctx, stop := notifyContext(context.Background(), terminationSignals...)
	err := run(ctx)
	sig := caughtSignal(ctx)
	stop()
	if sig != nil {
		terminate(sig) // a signal is not a failure worth printing
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "csvless:", errorMessage(err))
		os.Exit(1)
	}
}

// controlEscaper writes to w with control characters escaped, keeping
// line breaks and tabs (see layout.EscapeControls). The flag package
// prints a mistyped flag name as it was given, which could hold terminal
// commands.
type controlEscaper struct{ w io.Writer }

func (e controlEscaper) Write(p []byte) (int, error) {
	if _, err := io.WriteString(e.w, layout.EscapeControls(string(p), "\n\t")); err != nil {
		return 0, err
	}
	return len(p), nil
}

// openingNotice is the line printed while a workbook loads, with the file
// name quoted: a name can hold anything but "/" and NUL, terminal
// commands included.
func openingNotice(path string) string {
	return fmt.Sprintf("opening %q...", path)
}

// errorMessage is what main prints for err, with control characters
// escaped: errors quote file names, which can hold terminal commands. A
// path that isn't a regular file (a FIFO, a device) can't be mapped, but
// csvless reads the same CSV bytes from a pipe, so the message says how;
// a directory gets no hint, and neither does an .xlsx/.xlsm path, since
// piped input is always read as CSV and would show the zip bytes as text.
func errorMessage(err error) string {
	return layout.EscapeControls(errorText(err), "")
}

func errorText(err error) string {
	var pathErr *fs.PathError
	if errors.Is(err, csvindex.ErrNotRegular) && !errors.Is(err, csvindex.ErrIsDirectory) && errors.As(err, &pathErr) {
		path := pathErr.Path
		if isXLSX(path) {
			return fmt.Sprintf("%v (.xlsx/.xlsm files can't be read from a pipe; pass a regular file)", err)
		}
		if strings.HasPrefix(path, "-") {
			path = "./" + path // so cat doesn't take it for an option
		}
		return fmt.Sprintf("%v (to read it, pipe it in: cat %s | csvless)", err, shellQuote(path))
	}
	return err.Error()
}

// shellQuote returns s as a single shell word for a command line the user
// can copy, quoting it only when it holds anything beyond plain path
// characters.
func shellQuote(s string) string {
	if layout.EscapeControls(s, "") != s {
		// Control characters (which errorMessage would escape inside plain
		// quotes, naming a different file) go in $'...', where the shell
		// turns escapes back into the original bytes. Each byte of such a
		// character is written as \xNN: \uNNNN depends on the locale (bash
		// under LC_ALL=C does not decode it, and zsh refuses it).
		var b strings.Builder
		b.WriteString("$'")
		for i := 0; i < len(s); {
			r, size := utf8.DecodeRuneInString(s[i:])
			switch {
			case r == '\\' || r == '\'':
				b.WriteByte('\\')
				b.WriteRune(r)
			case layout.EscapeControls(s[i:i+size], "") != s[i:i+size]:
				for _, c := range []byte(s[i : i+size]) {
					fmt.Fprintf(&b, `\x%02x`, c)
				}
			default:
				b.WriteString(s[i : i+size])
			}
			i += size
		}
		b.WriteString("'")
		return b.String()
	}
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./+,:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func run(ctx context.Context) error {
	flag.Usage = func() { printHelp(os.Stderr) }
	color := flag.Bool("color", true, "color columns")
	border := flag.Bool("border", false, "draw box-drawing borders around the grid")
	header := flag.Bool("header", false, "true: first row is header; false: data (default: auto)")
	delimiter := flag.String("d", "", "delimiter (empty: auto; \";\" or \"tab\" ok)")
	encoding := flag.String("encoding", "auto", "encoding: auto, utf8, sjis")
	caseInsensitive := flag.Bool("i", false, "case-insensitive search")
	sheet := flag.String("sheet", "", "xlsx sheet name or 1-based index")
	showVersion := boolFlagAlias("version", "v", "print version")
	showHelp := boolFlagAlias("help", "h", "show this help")
	flag.CommandLine.SetOutput(controlEscaper{os.Stderr})
	flag.Parse()

	if *showHelp {
		printHelp(os.Stdout)
		return nil
	}
	if *showVersion {
		fmt.Println("csvless " + versionString())
		return nil
	}

	opts, err := parseOptions(*delimiter, *encoding)
	if err != nil {
		return err
	}
	// headerSet is true only when -header was passed explicitly; noHeader
	// (the internal "treat row 0 as data" sense every downstream function
	// still uses) is derived by inverting *header, but only meaningfully
	// so when headerSet is true — resolveHeader ignores noHeader's value
	// entirely whenever headerSet is false and auto-detects instead, so
	// noHeader is left at its zero value (false) in that case rather than
	// computed from *header's own otherwise-unused default.
	headerSet := flagWasSet("header")
	noHeader := headerSet && !*header

	args, err := expandWildcards(flag.Args())
	if err != nil {
		return err
	}
	paths, err := selectPaths(args, *sheet)
	if err != nil {
		return err
	}
	piped := !term.IsTerminal(os.Stdout.Fd())
	if len(paths) > 1 && !piped {
		return runFiles(ctx, paths, *color, *border, noHeader, headerSet, *caseInsensitive, opts)
	}
	if len(paths) == 1 {
		path := paths[0]
		if isXLSX(path) {
			if *delimiter != "" || *encoding != "auto" {
				// Neither has anything to mean for xlsx: there's no
				// delimiter to guess and no encoding to sniff, since
				// every cell excelize hands back is already structured,
				// UTF-8 data. Erroring rather than silently ignoring
				// matches how a wrong -d/-encoding guess is never
				// silent for a real CSV either (see AGENTS.md).
				return errors.New("-d and -encoding don't apply to .xlsx/.xlsm files")
			}
			if !piped {
				return runXLSXFile(ctx, path, *sheet, *color, *border, noHeader, headerSet, *caseInsensitive)
			}
		} else {
			if *sheet != "" {
				return errors.New("-sheet only applies to .xlsx/.xlsm files")
			}
			if !piped {
				return runFile(ctx, path, *color, *border, noHeader, headerSet, *caseInsensitive, opts)
			}
		}
	}
	if len(paths) > 0 {
		return untilSignal(ctx, func() error { return writeOut(os.Stdout, paths) })
	}
	if stdinIsTerminal() {
		// No file argument and nothing piped in: there's no CSV to show, so
		// there's nothing useful the viewer could do besides sit there. Help
		// is more useful here than an error, since this is also exactly
		// what happens if the command is typed with no arguments at all out
		// of not knowing the syntax yet.
		printHelp(os.Stdout)
		return nil
	}
	if *sheet != "" {
		return errors.New("-sheet only applies to .xlsx/.xlsm files, not to piped input")
	}
	if err := checkStdinOptions(opts); err != nil {
		return err
	}
	if piped {
		return untilSignal(ctx, func() error { return copyInput(os.Stdout, os.Stdin) })
	}
	return runStdin(ctx, *color, *border, noHeader, headerSet, *caseInsensitive, opts)
}

// untilSignal runs f, and doesn't wait for it any more once a signal ends
// ctx: f may be waiting for its input, or for its output to be read. main
// then ends csvless by the signal.
func untilSignal(ctx context.Context, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}

// writeOut writes the files at paths to w as they are, one after the other:
// what less and ov do when their output is no terminal (csvless a.csv |
// head). A workbook isn't text, so it is refused.
func writeOut(w io.Writer, paths []string) error {
	for _, path := range paths {
		if err := copyFile(w, path); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(w io.Writer, path string) error {
	f, _, err := csvindex.OpenRegular(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if isXLSX(path) {
		return fmt.Errorf("%s: .xlsx/.xlsm files can only be shown on a terminal", path)
	}
	return copyInput(w, f)
}

// copyInput copies the rest of in to w. Of a file it copies no more than
// is there now: w may be adding to that very file. A size of 0 says
// nothing: Linux gives it for the files in /proc.
func copyInput(w io.Writer, in *os.File) error {
	from := io.Reader(in)
	if info, err := in.Stat(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		at, err := in.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		from = io.LimitReader(in, info.Size()-at)
	}
	_, err := io.Copy(w, from)
	return err
}

// checkStdinOptions rejects flags piped input can't honor. Piped input is
// always read as UTF-8 (see csvindex.OpenGrowing for why), so -encoding=sjis
// would otherwise be ignored without a word and the text shown garbled.
func checkStdinOptions(opts csvindex.Options) error {
	if opts.Encoding == csvindex.EncodingShiftJIS {
		return errors.New("-encoding=sjis doesn't apply to piped input, which is read as UTF-8; open the file by name instead")
	}
	return nil
}

// selectPaths checks the file arguments and returns the files to open.
// A single argument is returned as is: its own open path reports a
// missing file, and -sheet is checked against its type there. With
// several, every file must exist (a typo is better reported now than on
// switching to it), none may be a workbook (its sheets and the CSV files
// would share one row of tabs with two different ways of saving), and
// -sheet has no single workbook to apply to. A file named more than once,
// by any spelling or symlink, is kept only where it first appears: two
// tabs over one file would each save over the other's edits.
func selectPaths(args []string, sheetSpec string) ([]string, error) {
	if len(args) <= 1 {
		return args, nil
	}
	if sheetSpec != "" {
		return nil, errors.New("-sheet only applies to a single .xlsx/.xlsm file")
	}
	var paths []string
	var seen []os.FileInfo
	for _, path := range args {
		if isXLSX(path) {
			return nil, fmt.Errorf("%s: .xlsx/.xlsm files can only be opened on their own", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		// Files after the first open only when switched to; a FIFO there
		// would block that open, so refuse it now (csvindex.Open checks
		// again on the file it opens).
		if !info.Mode().IsRegular() {
			return nil, &fs.PathError{Op: "open", Path: path, Err: csvindex.NotRegular(info.Mode())}
		}
		if slices.ContainsFunc(seen, func(s os.FileInfo) bool { return os.SameFile(s, info) }) {
			continue
		}
		seen = append(seen, info)
		paths = append(paths, path)
	}
	return paths, nil
}

// boolFlagAlias registers the same *bool under name and alias. Go's flag
// package has no built-in alias, so PrintDefaults will list both names.
func boolFlagAlias(name, alias, usage string) *bool {
	p := flag.Bool(name, false, usage)
	flag.BoolVar(p, alias, false, usage)
	return p
}

// flagWasSet reports whether name was explicitly passed on the command
// line, as opposed to sitting at its zero-value default. flag.Visit only
// calls back for flags that were actually set, unlike flag.VisitAll —
// exactly the distinction resolveHeader needs between "-header wasn't
// given, so auto-detect" and "-header was given (with any value),
// respect it outright".
func flagWasSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

// parseOptions turns the -d/-encoding flag values into csvindex.Options.
// delimiter's empty string means auto-detect (Options.Delimiter left at
// its zero value); "tab" is accepted as a friendlier alias for a literal
// tab character, since typing an actual tab on a command line is awkward.
// Anything else must be exactly one rune, matching what -d is documented
// to accept.
func parseOptions(delimiter, encoding string) (csvindex.Options, error) {
	var opts csvindex.Options

	switch delimiter {
	case "":
		// leave opts.Delimiter at 0: auto-detect
	case "tab", "\t":
		opts.Delimiter = '\t'
	default:
		runes := []rune(delimiter)
		if len(runes) != 1 {
			return opts, fmt.Errorf("-d must be a single character (or \"tab\"), got %q", delimiter)
		}
		// What encoding/csv can't split at: a file opened with it could
		// show nothing. An invalid byte comes out of []rune as U+FFFD.
		if strings.ContainsRune("\"\r\n\x00\ufffd", runes[0]) {
			return opts, fmt.Errorf("-d can't be a quote, a line break, NUL or an invalid character, got %q", delimiter)
		}
		opts.Delimiter = runes[0]
	}

	switch encoding {
	case "auto":
		opts.Encoding = csvindex.EncodingAuto
	case "utf8":
		opts.Encoding = csvindex.EncodingUTF8
	case "sjis":
		opts.Encoding = csvindex.EncodingShiftJIS
	default:
		return opts, fmt.Errorf("-encoding must be auto, utf8, or sjis, got %q", encoding)
	}

	return opts, nil
}

// helpText is shown before any file is opened (-h, or no file/stdin at
// all), so unlike the in-app "H" help it can't yet know whether a default
// save path will end up available. The keybinding list itself comes from
// tui.HelpSections — the same single source of truth "H" renders from
// inside the running viewer — so the two can never independently drift
// out of sync the way they briefly did a few times while this keymap was
// being extended (a key documented in one, forgotten in the other). Only
// the "v"/"w" entries passed in are generic placeholders rather than
// tui.SaveBehaviorLines' fuller wording: that more detailed,
// context-dependent answer is already spelled out below in the "When
// opening a file"/"When reading from stdin" blocks, and repeating it
// inline in the Keys list would just be the same information twice.
func helpText() string {
	fileEdit, fileSave := tui.SaveBehaviorLines(true, false)
	stdinEdit, stdinSave := tui.SaveBehaviorLines(false, false)

	sections := tui.HelpSections(
		tui.HelpEntry{Keys: "v", Desc: "edit cell in $EDITOR"},
		tui.HelpEntry{Keys: "w", Desc: "save now"},
	)
	keyWidth := 0
	for _, s := range sections {
		for _, e := range s.Entries {
			keyWidth = max(keyWidth, layout.Width(e.Keys))
		}
	}
	var keys strings.Builder
	for _, s := range sections {
		fmt.Fprintf(&keys, "\n%s:\n", s.Title)
		for _, e := range s.Entries {
			// Padded by display cells, not with %-*s, which counts runes:
			// the arrows in "h / ←" are 2 cells each under
			// RUNEWIDTH_EASTASIAN=1.
			pad := strings.Repeat(" ", keyWidth-layout.Width(e.Keys))
			fmt.Fprintf(&keys, "  %s%s  %s\n", e.Keys, pad, e.Desc)
		}
	}

	return fmt.Sprintf(`csvless

Usage:
  csvless [flags] <file.csv>
  csvless [flags] <file.csv> <file.csv>...  (gt/gT or :n/:p switch files)
  csvless [flags] <file.xlsx>
  cat file.csv | csvless [flags]

Keys (vi/less-style):%s
When opening a file (csvless file.csv):
  %s
  %s

When reading from stdin (cat file.csv | csvless):
  %s
  %s

Flags:
`, keys.String(), fileEdit, fileSave, stdinEdit, stdinSave)
}

func printHelp(w io.Writer) {
	_, _ = io.WriteString(w, helpText())
	old := flag.CommandLine.Output()
	flag.CommandLine.SetOutput(w)
	flag.PrintDefaults()
	flag.CommandLine.SetOutput(old)
}

// versionString resolves the version to print for -v/-version. The release
// workflow injects a real tag via -ldflags -X, but a plain `go build` or
// `go run` leaves version at its "dev" default; in that case fall back to
// runtime/debug build info, which `go install pkg@vX.Y.Z` populates with the
// requested module version, and a local checkout populates with the git
// commit (plus "-dirty" if there are uncommitted changes) via vcs settings.
func versionString() string {
	if version != "dev" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	var revision string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if revision == "" {
		return version
	}
	if len(revision) > 7 {
		revision = revision[:7]
	}
	if dirty {
		revision += "-dirty"
	}
	return revision
}

// stdinIsTerminal reports whether stdin is an interactive terminal rather
// than piped/redirected data. Without this check, running csvless with no
// file argument and no piped input would fall into runStdin regardless: its
// io.Copy(tmp, os.Stdin) goroutine and bubbletea's own keyboard reader would
// then both try to read from the same terminal fd, racing over every
// keystroke (including 'q') instead of bubbletea ever seeing it, so the
// program would appear to hang accepting no input.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// isXLSX reports whether path names an .xlsx or .xlsm file by its
// extension (case-insensitively, matching how Windows/Excel itself treats
// extensions). .xlsm (a macro-enabled workbook) is the identical OOXML zip
// format under a different extension — excelize opens it exactly the same
// way, macros and all, since csvless never executes anything in the file —
// so it gets the same xlsxindex path as .xlsx rather than falling through
// to being misread as CSV. There's no sniffing the actual bytes the way
// csvindex auto-detects delimiter/encoding: an xlsx/xlsm is a zip archive,
// trivially distinguishable from a CSV by its magic bytes alone, but a
// file argument's extension is the only signal available before either
// code path has opened anything, and every other csvless entry point
// already keys off the extension the same way (go install, shell
// completion, etc. all assume it). The old binary .xls format is
// deliberately not included: excelize itself can't read it, so accepting
// the extension here would just move the failure to a more confusing spot.
func isXLSX(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".xlsx" || ext == ".xlsm"
}

// runXLSXFile opens path as an xlsx workbook (see xlsxindex.Open) and
// starts the viewer on the sheet sheetSpec selects — "" for the first
// sheet, otherwise a sheet name (matched exactly) or a 1-based index.
// Unlike runFile, opening isn't effectively instant regardless of size:
// see xlsxindex.Open's doc for why the first sheet's full parse happens
// synchronously here, and Open's own error already carries the file path.
// A one-line "opening..." notice goes to stderr first so that wait isn't
// silent — this runs before the TUI's alt-screen takes over the terminal,
// so it lands in ordinary scrollback and then just falls out of view once
// the alt-screen does start, with nothing to clean up either way. No size
// threshold decides whether to print it: a file's byte size doesn't
// reliably predict how expensive its first sheet is to parse, so this
// always prints rather than guessing wrong in either direction.
func runXLSXFile(ctx context.Context, path, sheetSpec string, colorColumns, border, noHeader, headerSet, caseInsensitive bool) error {
	fmt.Fprintln(os.Stderr, openingNotice(path))
	wb, err := xlsxindex.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = wb.Close() }()

	index, err := resolveSheet(wb, sheetSpec)
	if err != nil {
		return err
	}

	// Detection always samples sheet 0, regardless of which sheet -sheet
	// ultimately selects: sheet 0 is the only one xlsxindex.Open
	// guarantees is already loaded (see its doc), and headerRows is one
	// Model-wide setting shared by every sheet in the workbook (see
	// applySheet, which never touches it on a sheet switch), so there's
	// no per-sheet answer to detect in the first place.
	first, _, _ := wb.Sheet(0)
	noHeader = resolveHeader(first, noHeader, headerSet)

	return runProgram(ctx, tui.NewWorkbook(path, wb, index, colorColumns, border, noHeader, caseInsensitive))
}

// resolveSheet turns -sheet's raw value into a sheet index: "" selects the
// first *visible* sheet (falling back to index 0 outright if every sheet
// in the workbook is somehow hidden — see the loop below — rather than
// erroring out over a workbook that does, after all, have sheets), since
// defaulting onto a sheet Excel itself hides from a normal user would be
// surprising. A sheet named explicitly, below, is never subject to this —
// naming one directly is an unambiguous request for it, hidden or not.
// Anything that exactly matches a sheet name wins over treating it as a
// number, since a sheet could itself be named "2" and a name match is
// unambiguous where a numeric one might not be; otherwise it's parsed as a
// 1-based index (matching how a spreadsheet numbers sheets for a human,
// not 0-based like csvless's own internal indexing).
func resolveSheet(wb *xlsxindex.Workbook, spec string) (int, error) {
	if spec == "" {
		for i := range wb.Len() {
			if wb.Visible(i) {
				return i, nil
			}
		}
		return 0, nil
	}
	if i, ok := wb.IndexOf(spec); ok {
		return i, nil
	}
	n, err := strconv.Atoi(spec)
	if err != nil || n < 1 || n > wb.Len() {
		return 0, fmt.Errorf("-sheet %q: no such sheet (have %v)", spec, wb.Names())
	}
	return n - 1, nil
}

// headerDetectSampleRows caps how many rows resolveHeader samples: row 0
// (the header candidate) plus up to this many data rows to compare it
// against. Kept small since these rows are read individually via
// file.RowStart, and the file's own synchronous quick scan may not have found
// more yet: a few hundred, or as few as 2 if they are megabytes long.
const headerDetectSampleRows = 21

// headerDetectCellBytes caps how much of each cell sampleRows reads. The
// guess compares the cells' lengths, so it is far more than any cell but
// one that would hold up the first screen.
const headerDetectCellBytes = 1 << 20

// resolveHeader decides whether file's row 0 should be treated as a
// header. headerSet is true when the user passed -header explicitly (with
// any value) — an explicit call always wins outright and skips detection
// entirely, the same relationship -d/-encoding already have with their own
// auto-detection. Left unset, csvindex.DetectHeader guesses from whatever's
// already been decoded (sampleRows never reads beyond file.RowCount(), so
// this triggers no I/O of its own beyond what Open already did).
func resolveHeader(file *csvindex.File, noHeader, headerSet bool) bool {
	if headerSet {
		return noHeader
	}
	return !csvindex.DetectHeader(sampleRows(file, headerDetectSampleRows))
}

// sampleRows returns the start of the cells of file's first n rows, for
// DetectHeader. A row that isn't valid CSV is left out: a cell can be text
// among numbers only because of its quotes. Row 0 is what is judged, so it
// stays, and only the columns of its malformed cells are left out, of
// every row. Without it, row 1 would be judged in its place.
func sampleRows(file *csvindex.File, n int) [][]string {
	if total := file.RowCount(); n > total {
		n = total
	}
	rows := make([][]string, 0, n)
	var leftOut []int
	for i := 0; i < n; i++ {
		row, err := file.RowStart(i, headerDetectCellBytes)
		var malformed *csvindex.MalformedError
		if i == 0 && errors.As(err, &malformed) {
			leftOut, err = malformed.Cols, nil
		}
		if err != nil {
			if i == 0 {
				return nil
			}
			continue
		}
		rows = append(rows, withoutColumns(row, leftOut))
	}
	return rows
}

// withoutColumns is row without the columns cols, in increasing order.
func withoutColumns(row []string, cols []int) []string {
	kept := row[:0]
	for col, field := range row {
		if len(cols) > 0 && cols[0] == col {
			cols = cols[1:]
			continue
		}
		kept = append(kept, field)
	}
	return kept
}

// runProgram runs a fully-constructed model to completion — the one tail
// every run* variant shares, kept in one place so a future program-level
// option (a tea.ProgramOption, say) can't be added to one entry path and
// forgotten in the others.
//
// ctx ends on a termination signal (see main). The program then ends as
// crush's does: Bubble Tea sees ctx end, restores the terminal and returns
// (after $EDITOR exits, if it runs), and Close, also given ctx, does not
// wait for copies still to be made. A signal before the program starts
// keeps it from starting.
//
// Bubble Tea's own SIGINT and SIGTERM handler is off: it got the signal
// too, and could end Run before ctx kept the signal, and csvless then
// exited 0 (SIGTERM) or 1 (SIGINT) instead of by the signal.
//
// Edits not saved yet when a signal or a failure ends it, rather than the
// user's answer, are kept in files of their own, as nano's are in
// <name>.save and vim's in its swap file.
func runProgram(ctx context.Context, model *tui.Model) (err error) {
	defer func() {
		model.Close(ctx)
		for _, note := range model.EndNotes() {
			fmt.Fprintln(os.Stderr, "csvless:", layout.EscapeControls(note, ""))
		}
		if err != nil || ctx.Err() != nil {
			for _, note := range model.KeepUnsaved() {
				fmt.Fprintln(os.Stderr, "csvless:", layout.EscapeControls(note, ""))
			}
		}
		for _, path := range model.KeptEdits() {
			fmt.Fprintln(os.Stderr, "csvless: the text of an edit not made is in", layout.EscapeControls(path, ""))
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	readKeysFromConsole()
	model.OnEditor(lendTerminal)
	_, err = newProgram(model, tea.WithContext(ctx), tea.WithoutSignalHandler()).Run()
	return err
}

// newProgram builds the program and switches its renderer to lay cells out
// at grapheme width (ansi.GraphemeWidth), the width layout.Width pads cells
// to and the width terminals draw a VS16 emoji such as "☘️" at (2 cells).
// Bubble Tea otherwise uses ansi.WcWidth, which counts that emoji as 1 and a
// family emoji, of 2 cells, as 6, so the renderer takes a full row with the
// family for one too long and leaves its end out. Bubble Tea has no option for the width
// method; it switches only when the terminal reports Unicode core mode
// (2027), so that report is sent as if the terminal had made it. The switch
// also turns mode 2027 on, which tells a terminal that supports it to
// measure the same way.
func newProgram(model tea.Model, opts ...tea.ProgramOption) *tea.Program {
	p := tea.NewProgram(model, opts...)
	go p.Send(tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet})
	return p
}

// runFile opens path directly: mmap makes this effectively instant
// regardless of file size (see AGENTS.md's parsing strategy), so there's no
// need for any loading UI here, unlike runStdin.
func runFile(ctx context.Context, path string, colorColumns, border, noHeader, headerSet, caseInsensitive bool, opts csvindex.Options) error {
	file, err := csvindex.Open(path, opts)
	if err != nil {
		return err // already names path
	}
	defer func() { _ = file.Close() }()

	return runProgram(ctx, fileModel(path, file, colorColumns, border, noHeader, headerSet, caseInsensitive))
}

// fileModel is the viewer on file, opened from path.
func fileModel(path string, file *csvindex.File, colorColumns, border, noHeader, headerSet, caseInsensitive bool) *tui.Model {
	guess := func(file *csvindex.File) bool { return resolveHeader(file, noHeader, headerSet) }
	m := tui.New(path, path, file, colorColumns, border, guess(file), caseInsensitive)
	m.OnReopen(guess)
	return m
}

// runFiles opens several CSV files as the sheets of one session (see
// fileset). -d/-encoding apply to every file; -header, when given, too,
// otherwise each file's header is detected on its own.
func runFiles(ctx context.Context, paths []string, colorColumns, border, noHeader, headerSet, caseInsensitive bool, opts csvindex.Options) error {
	set, err := fileset.Open(paths, opts, func(file *csvindex.File) bool {
		return resolveHeader(file, noHeader, headerSet)
	})
	if err != nil {
		return err // already names the file (see csvindex.Open)
	}
	defer func() { _ = set.Close() }()

	return runProgram(ctx, tui.NewFiles(set, colorColumns, border, caseInsensitive))
}

// runStdin handles `cat f.csv | csvless`: mmap needs a real, seekable file,
// not a pipe, so stdin has to land on disk before it can be mapped at all.
// A naive implementation would block until the whole stream (a multi-GB
// CSV can take several seconds) is copied before opening anything. Instead
// the copy runs in its own goroutine while csvindex.OpenGrowing maps and
// indexes the temp file incrementally as bytes land, so the viewer starts
// showing rows almost immediately — the same trick csvlens uses for piped
// input (tail the growing file rather than waiting for EOF first).
func runStdin(ctx context.Context, colorColumns, border, noHeader, headerSet, caseInsensitive bool, opts csvindex.Options) error {
	tmp, err := os.CreateTemp("", "csvless-stdin-*.csv")
	if err != nil {
		return fmt.Errorf("buffering stdin: %w", err)
	}
	tmpPath := tmp.Name()
	src, err := os.Open(tmpPath)
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("buffering stdin: %w", err)
	}
	// The open files outlive the name, as tmpfile(3)'s does, and as the
	// clipboard helper's stderr file (see clip): nothing is left behind
	// however csvless ends, a signal before the UI or a crash included.
	// Windows cannot remove an open file: there it goes when this returns.
	if os.Remove(tmpPath) != nil {
		defer func() { _ = os.Remove(tmpPath) }()
	}
	// tmp is closed here only, before the remove above, which Windows
	// refuses while it is open: the copy below may still wait for stdin.
	// A second Close, from the copy, could return before the first had
	// closed the handle, and the remove would fail.
	defer func() { _ = tmp.Close() }()

	piped := os.Stdin // runProgram may put the console in its place
	writerDone := make(chan struct{})
	var copyErr error
	go func() {
		defer close(writerDone)
		_, copyErr = io.Copy(tmp, piped)
	}()

	opts.InputErr = func() error { return copyErr } // read once writerDone is closed
	file, err := csvindex.OpenGrowingFile(ctx, src, writerDone, opts)
	if errors.Is(err, csvindex.ErrPipedUTF16) || errors.Is(err, csvindex.ErrUTF32) {
		return err // about the input, not the temp file
	} else if err != nil {
		return fmt.Errorf("open %s: %w", tmpPath, err)
	}
	defer func() { _ = file.Close() }()

	// Detection only ever sees whatever's landed in the temp file by the
	// time OpenGrowing's own quick scan returns (see sampleRows/
	// resolveHeader) — the same "don't wait for more" tradeoff
	// OpenGrowing's delimiter detection already makes for piped input.
	noHeader = resolveHeader(file, noHeader, headerSet)

	// stdin has no sensible default save path (the backing file is a
	// throwaway temp file, and silently overwriting it would be
	// surprising), so savePath is left empty, requiring "w" to prompt for
	// one explicitly.
	runErr := runProgram(ctx, tui.New("(stdin)", "", file, colorColumns, border, noHeader, caseInsensitive))

	// Only report a stdin read/copy error if the copy goroutine has
	// actually finished (observable race-free via the channel close
	// synchronizing with copyErr's assignment): quitting the viewer before
	// a large stdin stream has fully arrived isn't itself an error.
	select {
	case <-writerDone:
		if copyErr != nil {
			return fmt.Errorf("buffering stdin: %w", copyErr)
		}
	default:
	}
	return runErr
}
