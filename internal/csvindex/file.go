package csvindex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// utf8BOM is the byte-order mark some tools (notably Excel) prepend to
// UTF-8 CSV exports. It isn't part of any field's data, so it's stripped
// before scanning; left in place, the first header field's bytes would
// start with it and its value (and any code comparing against it) would be
// silently wrong.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// trimBOM is data without its leading BOM, if any, and whether it had one.
func trimBOM(data []byte) (content []byte, hadBOM bool) {
	content = bytes.TrimPrefix(data, utf8BOM)
	return content, len(content) != len(data)
}

// mayBecomeBOM reports whether data is a BOM or the start of one: all of
// it, not just its first bytes, so that more bytes may still make it a
// BOM, or follow one.
func mayBecomeBOM(data []byte) bool { return bytes.HasPrefix(utf8BOM, data) }

// ErrNotRegular is what Open returns for a path that isn't a regular file:
// a FIFO, a directory, a device. Their size reads as 0, so mapping them
// showed an empty file, and a FIFO nobody writes to blocked the open.
// Piping such input in (cat PATH | csvless) works instead.
var ErrNotRegular = errors.New("not a regular file")

// ErrIsDirectory is the ErrNotRegular a directory gets (errors.Is matches
// both), so a message can tell it apart: unlike a FIFO, piping it in
// doesn't work either.
var ErrIsDirectory error = isDirectoryError{}

type isDirectoryError struct{}

func (isDirectoryError) Error() string        { return "is a directory" }
func (isDirectoryError) Is(target error) bool { return target == ErrNotRegular }

// NotRegular returns the error for opening (or saving to) something whose
// mode isn't a regular file: ErrIsDirectory for a directory, ErrNotRegular
// otherwise.
func NotRegular(mode fs.FileMode) error {
	if mode.IsDir() {
		return ErrIsDirectory
	}
	return ErrNotRegular
}

// initialRowTarget is how many rows Open indexes synchronously before
// returning, so the first screen can be rendered immediately without
// waiting for the rest of a large file to be scanned.
const initialRowTarget = 500

// initialPieces is after how many pieces (see scanPieces) Open returns
// with fewer rows, once it has initialRowsAtLeast: gigabytes without a line
// break among the first rows kept the first screen blank (#62). It is far
// more than the first rows of an ordinary file take, 16 MiB.
const initialPieces = 16

// initialRowsAtLeast is the fewest rows DetectHeader can tell a header
// from.
const initialRowsAtLeast = 2

// Options configures how Open/OpenGrowing parse a file, beyond csvless's
// defaults (comma-delimited, UTF-8). The zero value auto-detects both.
type Options struct {
	// Delimiter is the field separator. 0 (the zero value) auto-detects
	// via DetectDelimiter, sniffed from the file's leading bytes.
	Delimiter rune
	// Encoding selects the source character encoding. EncodingAuto (the
	// zero value) auto-detects (see its doc). OpenGrowing (piped stdin)
	// ignores this and always treats input as UTF-8 — see its doc for why.
	Encoding Encoding
	// MaxRows is how many rows the index keeps every one's place of, 8
	// bytes each; of a file with more it keeps some (see rowIndex). 0 is
	// defaultMaxRows. It is a multiple of 4. A test lowers it.
	MaxRows int
	// InputErr says, once OpenGrowing's writerDone is closed, why the
	// input stopped before its end, or nil if it didn't. See InputError.
	InputErr func() error
}

// File is a memory-mapped CSV file with a progressively built row index:
// the beginning is indexed synchronously in Open for instant display, and
// the rest is indexed in a background goroutine so callers never have to
// wait for a large file to be fully read before showing something.
type File struct {
	osFile    *os.File    // nil for OpenBytes, an empty file, and once mapped where !keepsMappedOpen
	opened    os.FileInfo // osFile as Open found it; nil for OpenBytes/OpenGrowing (see OpenedInfo)
	data      mapping     // nil for an empty file; the raw mapping, kept for Unmap
	content   []byte      // decoded to UTF-8, with any leading BOM stripped; what rows are indexed against
	detached  bool        // data maps a copy of the file, or nothing (see Detach)
	copyPath  string      // that copy, if Close must remove it
	delimiter rune        // resolved once (Options.Delimiter, or DetectDelimiter's guess) and frozen for the file's lifetime

	// hadBOM and encoding record how the source was framed, so a save can
	// round-trip it (see Preamble, RawRow and EncodeField). Open sets both
	// before the indexing goroutine starts. OpenGrowing's goroutine sets
	// hadBOM under f.mu once piped input shows whether it starts with a
	// BOM, so Preamble reads it under the lock; encoding never changes
	// after Open and is read without it.
	hadBOM   bool
	encoding Encoding

	// sniffed is a file Open detected the encoding of, from its first
	// bytes, so a save checks all of it before writing a non-ASCII value
	// (see EncodeField). otherBytesRow caches that check: the file row of
	// its first byte that isn't in the encoding, or -1. notSJISAt is where
	// in content that is for a Shift_JIS file, or -1.
	sniffed        bool
	otherBytesOnce sync.Once
	otherBytesRow  int
	notSJISAt      int64

	// maybeUTF16 is the UTF-16 the file may be in though it was taken for
	// UTF-8 or Shift_JIS, or EncodingAuto. EncodeField refuses every value
	// then. Set before Open or OpenGrowing returns.
	maybeUTF16 Encoding

	// sjisExceptions are a Shift_JIS file's characters that content, its
	// decoding, doesn't encode back to (see findSJISExceptions), so RawRow
	// can give a row's original bytes without reading the file again: the
	// file may have been cut short since, and reading the mapping past its
	// end kills the process (SIGBUS). A file with more of them than
	// sjisExceptionLimit has sjisRaw, a copy of its bytes, and
	// sjisCheckpoints into it instead. sjisExact is false if the walk read
	// the file differently from the decoder, and RawRow then gives no row.
	sjisExceptions  []sjisException
	sjisExact       bool
	sjisRaw         []byte
	sjisCheckpoints []sjisCheckpoint

	mu       rowLock
	rows     rowIndex
	indexed  bool
	closed   bool  // guards against Row reading data after Close has unmapped it
	indexErr error // first fatal background-indexing failure; see IndexErr

	// stop and wg let Close cut short a still-running background index and
	// wait for it to actually exit before unmapping data. Without this, a
	// quick quit on a huge file could unmap memory the indexing goroutine
	// is still reading.
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	// path and opts are what Open was given, for Reopen; path is "" for
	// OpenBytes and OpenGrowing.
	path string
	opts Options
	// cut is closed once a read finds the file cut short (see markCut), or
	// rows moved, which moved then says (see markMoved);
	// nil for a File Reopen can't open again. cutLimit is how much of
	// content the file still holds then, plus 1; 0 until a cut is found.
	cut      chan struct{}
	cutOnce  sync.Once
	cutLimit atomic.Int64
	moved    atomic.Bool
	edges    edges // see Moved; none for a File that isn't one of its own

	groups groupCache // of a thinned index
}

// Open memory-maps path and indexes enough of the beginning synchronously
// to render a first screen, then continues indexing the rest of the file in
// a background goroutine. Callers observe indexing progress by polling
// RowCount and Indexed (how the TUI's footer works — see tui's
// indexPollInterval for why polling beats a callback there).
//
// If opts requests (or auto-detection settles on) a non-UTF-8 encoding,
// the whole file is transcoded to UTF-8 synchronously, here, before Open
// returns — unlike the delimiter, which scan/scanFrom never need to know
// (they only ever look for quotes and newlines), a wrong assumption about
// encoding could corrupt row-boundary detection itself, since RFC 4180's
// quote/comma/newline bytes are only safe to scan for directly against
// genuinely UTF-8 (or plain ASCII) bytes. This means Open's usual
// "instant first screen regardless of file size" guarantee doesn't hold
// for a non-UTF-8 file specifically — a real, unavoidable tradeoff, but
// one that only affects that comparatively rare case; the common
// already-UTF-8 path (resolveEncoding's fast path) pays nothing extra.
func Open(path string, opts Options) (*File, error) {
	osFile, info, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}

	f := &File{opened: info, path: path, opts: opts, delimiter: opts.Delimiter, cut: make(chan struct{}), rows: newRowIndex(opts)}

	if info.Size() == 0 {
		_ = osFile.Close()
		f.indexed = true
		return f, nil
	}

	data, err := mapFile(osFile)
	if err != nil {
		_ = osFile.Close()
		return nil, fmt.Errorf("mmap %s: %w", path, err)
	}
	f.data = data
	if keepsMappedOpen {
		f.osFile = osFile
	} else {
		_ = osFile.Close()
	}
	if err := f.load(opts); err != nil {
		_ = data.Unmap()
		if f.osFile != nil {
			_ = f.osFile.Close()
		}
		return nil, fmt.Errorf("%s %s: %w", err.op, path, err.err)
	}
	return f, nil
}

// loadError is a failure of load, and the step it failed in.
type loadError struct {
	op  string
	err error
}

// load is the rest of Open, once path is mapped: it reads the mapping to
// decode it, and indexes its beginning before starting the indexer. A
// file cut short meanwhile fails it with ErrCutShort.
func (f *File) load(opts Options) (failed *loadError) {
	defer endGuard(f, guard(), &failed, &loadError{"read", ErrCutShort})
	enc, bom, err := detectUTF16(f.data, opts.Encoding)
	if err != nil {
		return &loadError{"open", err}
	}
	if enc != EncodingAuto {
		f.hadBOM = bom != nil
		f.content, f.encoding = decodeUTF16(f.data[len(bom):], enc), enc
		f.startIndexing(opts.Delimiter)
		return nil
	}
	f.edges = edgesOf(f.data)
	raw, hadBOM := trimBOM(f.data)
	f.hadBOM = hadBOM
	want := opts.Encoding
	if want == EncodingAuto && hadBOM {
		want = EncodingUTF8 // it says so
	}
	f.setMaybeUTF16(raw, want)
	content, resolved, err := resolveEncoding(raw, want)
	if err != nil {
		return &loadError{"decode", err}
	}
	f.content = content
	f.encoding = resolved
	f.sniffed = opts.Encoding == EncodingAuto
	if resolved == EncodingShiftJIS {
		w := findSJISExceptions(raw, len(content), sjisExceptionLimit(len(raw)))
		f.sjisExact, f.notSJISAt = w.ok, w.notSJIS
		if w.overflow {
			f.sjisRaw, f.sjisCheckpoints = bytes.Clone(raw), w.checkpoints
		} else {
			f.sjisExceptions = w.exceptions
		}
	}

	f.startIndexing(opts.Delimiter)
	return nil
}

// OpenRegular opens path for reading and checks, on the opened file
// itself, that it is a regular file, returning ErrNotRegular otherwise.
// Checking what was opened rather than stat'ing the path first means a
// path swapped for a FIFO in between can't slip through, and opening
// without blocking means a FIFO nobody writes to can't hang the open.
func OpenRegular(path string) (*os.File, os.FileInfo, error) {
	osFile, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := osFile.Stat()
	if err != nil {
		_ = osFile.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = osFile.Close()
		return nil, nil, &fs.PathError{Op: "open", Path: path, Err: NotRegular(info.Mode())}
	}
	return osFile, info, nil
}

// OpenedInfo is the file as Open found it: which file it was, its size
// and modification time. A save compares the path against it to tell
// whether something else has changed the file since. nil for a File not
// opened from a path the user named (OpenBytes, OpenGrowing).
func (f *File) OpenedInfo() os.FileInfo { return f.opened }

// OpenBytes builds a File directly from already-decoded UTF-8 content, with
// no disk file or mmap behind it — content is simply held in memory for the
// File's lifetime. It exists for sources that never start out as a file on
// disk in the first place; currently internal/xlsxindex, which serializes a
// parsed xlsx sheet into an equivalent in-memory CSV byte buffer and hands
// it here rather than duplicating Open's quote-aware scanning, row
// indexing, and background-indexing logic for a second data shape. content
// must already be valid UTF-8 — callers control how it's produced, so
// unlike Open there's no BOM to strip and no encoding to sniff or
// transcode.
//
// opts.Delimiter is honored the same way Open honors it (0 auto-detects via
// DetectDelimiter, then frozen for the File's lifetime); opts.Encoding is
// ignored, since content is UTF-8 by contract. Close on the returned File
// is still required (it stops the background indexing goroutine) even
// though there's no underlying fd or mapping to release.
func OpenBytes(content []byte, opts Options) (*File, error) {
	f := &File{content: content, rows: newRowIndex(opts)}
	if len(content) == 0 {
		f.indexed = true
		return f, nil
	}
	f.startIndexing(opts.Delimiter)
	return f, nil
}

// startIndexing resolves f's delimiter (delimiter, or DetectDelimiter's
// guess if it's 0) against f.content, synchronously indexes enough of the
// beginning for an instant first screen, and spawns the background
// goroutine that indexes the rest. The shared tail of Open (after mmap'ing
// and decoding a real file) and OpenBytes (whose content is already
// in-memory) — the two differ only in how f.content itself is obtained.
func (f *File) startIndexing(delimiter rune) {
	f.delimiter = delimiter
	if f.delimiter == 0 {
		f.delimiter = rune(DetectDelimiter(f.content))
	}

	quick := f.rows
	pieces := 0
	scan(f.content, delimiterBytes(f.delimiter), func(r Row) bool {
		quick.add(r)
		return quick.len() < initialRowTarget
	}, quick.noteEnd, func() bool {
		pieces++
		return pieces <= initialPieces || quick.len() < initialRowsAtLeast
	})
	f.rows = quick

	f.stop = make(chan struct{})
	f.wg.Go(f.indexFully)
}

// growPollInterval controls how often OpenGrowing checks whether the
// backing file has grown (e.g. because a concurrent goroutine is still
// copying piped stdin into it), and re-maps and incrementally indexes any
// new bytes. It matches tui's own indexPollInterval, since polling faster
// than the UI itself refreshes wouldn't make new rows visibly appear any
// sooner.
const growPollInterval = 100 * time.Millisecond

// endedInputWait is how long OpenGrowing waits for rows once the input has
// ended. Reading them takes milliseconds, except where a row goes on for
// gigabytes: the viewer then starts without it.
const endedInputWait = time.Second

// rowsPublished is called by the background index each time it has published rows,
// with how many. Tests set it, to hold the index there.
var rowsPublished = func(int) {}

// OpenGrowing opens path the same way Open does, except path may still be
// growing — e.g. a temp file a concurrent goroutine is still filling by
// copying piped stdin into it, which can't be mmap'd all at once up front
// the way a complete, static file can. Instead of mapping once at whatever
// size happens to exist at the moment of the call, it polls for growth,
// re-mapping and incrementally indexing new bytes as they land, until
// writerDone is closed (signaling no more data is coming). This lets `cat
// huge.csv | csvless` start showing rows as soon as the first few have
// arrived on disk, rather than waiting for the whole stream to be buffered
// first — the same tradeoff a naive Open-after-full-copy would force.
//
// OpenGrowing blocks until the first row (ordinarily the header) is
// available, so callers have at least a header to show on the very first
// render — mirroring how Open's synchronous quick pass guarantees the same
// for a static file. Once writerDone has fired, no more input will come,
// and it waits for the two rows header detection needs, or for the end of
// the index of a file with fewer, but no longer than endedInputWait.
//
// opts.Delimiter is honored the same way Open honors it (auto-detected
// from the first mapped bytes if left 0, then frozen for the file's
// lifetime). opts.Encoding is not: growing input is always treated as
// UTF-8, regardless of what's requested, because neither auto-detection
// nor a Shift_JIS transcode can safely run incrementally here. Detecting
// UTF-8-vs-not needs to see a meaningful amount of content to be reliable,
// and re-running a full-buffer transcode from scratch on every growth tick
// would reintroduce exactly the quadratic rescanning cost scanState exists
// to avoid; worse, a tick landing between a multi-byte character's lead
// and trail bytes would transcode that dangling byte differently than the
// next tick once the rest of it arrives, breaking scanFrom's prefix-
// stability contract (bytes already visited must never change). Piped
// Shift_JIS input isn't a supported combination for v1 as a result, and
// input that starts as UTF-16 is refused with ErrPipedUTF16.
func OpenGrowing(path string, writerDone <-chan struct{}, opts Options) (*File, error) {
	osFile, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return OpenGrowingFile(context.Background(), osFile, writerDone, opts)
}

// OpenGrowingFile is OpenGrowing on osFile, open already, which the File
// takes over: it only ever reads, stats and maps the open file, so the
// file's name may be gone (piped input's temp file is removed as soon as
// it is open, as tmpfile(3) does). Its wait for the first row ends when
// ctx does, with ctx's error: input that never comes must not keep a
// signal from ending csvless.
func OpenGrowingFile(ctx context.Context, osFile *os.File, writerDone <-chan struct{}, opts Options) (*File, error) {
	f := &File{osFile: osFile, opts: opts, delimiter: opts.Delimiter, rows: newRowIndex(opts)}
	f.stop = make(chan struct{})
	indexEnded := make(chan struct{})
	f.wg.Go(func() {
		defer close(indexEnded)
		f.growAndIndex(writerDone, opts.InputErr)
	})

	var waitedEnough <-chan time.Time // nil until the input has ended
	for {
		if waitedEnough == nil {
			select {
			case <-writerDone:
				waitedEnough = time.After(endedInputWait)
			default:
			}
		}
		if n := f.RowCount(); n >= initialRowsAtLeast || n > 0 && waitedEnough == nil {
			return f.refuseUTF16(opts.Encoding)
		}
		select {
		case <-indexEnded:
			return f.refuseUTF16(opts.Encoding)
		case <-waitedEnough:
			return f.refuseUTF16(opts.Encoding)
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(growPollInterval / 10):
		}
	}
}

// growAndIndex is OpenGrowing's background goroutine: it polls path's size,
// and whenever it's grown, re-mmaps (mapFile always maps a file's current
// size, so calling it again after growth naturally yields a larger mapping
// starting from the same offset 0) and resumes the quote-aware scan from
// exactly where the previous pass left off, via scanState — never
// rescanning bytes already indexed, and never losing track of a quoted
// field that happens to straddle a growth boundary.
//
// Superseding the previous (smaller) mapping is safe to do concurrently
// with Row's reads because both go through f.mu: Row holds a read lock for
// its whole decode, so the write lock taken here to swap in the new
// mapping waits for any in-flight read to finish first, and any read that
// starts afterward only ever sees the new mapping — never the one about to
// be unmapped.
// detectDelimiter is DetectDelimiter, for growAndIndex; a test swaps it to
// cut the file short at that point.
var detectDelimiter = DetectDelimiter

func (f *File) growAndIndex(writerDone <-chan struct{}, inputErr func() error) {
	// The file is csvless's own copy of stdin, but another program can
	// still cut it short; the rows found before stay.
	cut := false
	defer func() {
		if cut {
			f.setIndexErr(ErrCutShort)
		}
	}()
	defer endGuard(f, guard(), &cut, true)

	var mappedSize int64
	var st scanState
	rows := f.rows

	// remapAndScan reports cancelled=true if f.stop fired mid-scan, checked
	// every stopCheckInterval rows exactly like indexFully does. Without
	// this, the writerDone branch below — which can be reached with the
	// entire piped stream already sitting on disk if it all arrived before
	// the first growPollInterval tick — would scan the whole thing in one
	// uninterruptible pass, and Close (which waits on f.wg) would block for
	// however long that takes instead of returning as soon as the user
	// quits.
	//
	// final is whether writerDone has fired, so no more bytes will come.
	remapAndScan := func(final bool) (cancelled bool, err error) {
		info, err := f.osFile.Stat()
		if err != nil {
			return false, err
		}
		if info.Size() <= mappedSize {
			return false, nil
		}

		newData, err := mapFile(f.osFile)
		if err != nil {
			return false, err
		}
		// Bytes that may yet become a BOM wait for the rest of it, as
		// Python's utf-8-sig decoder and x/text's BOMOverride wait, and a
		// BOM waits for bytes after it: the scan state's offsets count
		// from after the BOM, and the delimiter is detected once, from
		// the first content mapped. The mapping is dropped unscanned and
		// mappedSize left alone, so the next poll maps the file again.
		if !final && mayBecomeBOM(newData) {
			_ = newData.Unmap()
			return false, nil
		}
		newContent, hadBOM := trimBOM(newData)
		// Detected before f.mu is taken: it reads the mapping, and a
		// fault there would unwind with the lock held. f.delimiter is
		// written only here, so reading it unlocked is safe.
		delimiter := f.delimiter
		if delimiter == 0 {
			delimiter = rune(detectDelimiter(newContent))
		}

		more := func() bool {
			cancelled = f.stopping()
			return !cancelled
		}
		// publish shows readers the rows found so far, and first of all
		// the mapping they are in.
		published := false
		publish := func() {
			var old mapping
			f.mu.Lock()
			if !published {
				old, published = f.data, true
				f.data = newData
				f.content = newContent
				f.hadBOM = hadBOM
				// Resolved once, from whatever's landed by the first
				// successful map, then frozen for the rest of the file's
				// lifetime — parsing itself only ever depends on the
				// delimiter's value, not on having sniffed the complete
				// file first. Written under the same lock as the rest of
				// this swap so Row/FieldAt's own locked reads see it.
				f.delimiter = delimiter
			}
			f.rows = rows
			f.mu.Unlock()
			if old != nil {
				_ = old.Unmap()
			}
			rowsPublished(rows.len())
		}
		// As Open and indexFully do: the first screen's rows as soon as
		// they are found, then the progress.
		st = scanPieces(newContent, delimiterBytes(delimiter), st, func(r Row) bool {
			rows.add(r)
			if n := rows.len(); n == initialRowTarget || n%stopCheckInterval == 0 {
				publish()
				return more()
			}
			return true
		}, rows.noteEnd, more)
		publish()
		mappedSize = int64(len(newData))
		return cancelled, nil
	}

	ticker := time.NewTicker(growPollInterval)
	defer ticker.Stop()

	// Run once immediately rather than waiting for the first tick, so the
	// header (and OpenGrowing's caller, which blocks on it) doesn't pay an
	// extra up-to-growPollInterval delay for no reason.
	if cancelled, err := remapAndScan(false); err != nil || cancelled {
		f.setIndexErr(err)
		return
	}

	for {
		select {
		case <-f.stop:
			return
		case <-writerDone:
			if cancelled, err := remapAndScan(true); err != nil || cancelled {
				// On error, still flush what's already been scanned and
				// mark the file indexed below: everything mapped so far
				// remains valid and readable, so partial-but-usable data
				// beats an index that reports "in progress" forever. The
				// error is recorded so the UI can say rows may be missing.
				if cancelled {
					return
				}
				f.setIndexErr(err)
			}
			f.mu.Lock()
			// Unlocked by a defer: flushTail reads the mapping, and a
			// fault there unwinds past this line.
			defer f.mu.Unlock()
			flushTail(f.content, st, func(r Row) bool {
				f.rows.add(r)
				return true
			}, f.rows.noteEnd)
			f.rows.trim()
			// With indexed, under the same lock: the UI stops looking for
			// an error once it has seen that.
			if inputErr != nil && f.indexErr == nil {
				if err := inputErr(); err != nil {
					f.indexErr = &InputError{err}
				}
			}
			f.indexed = true
			f.mu.Split(f.rows.len())
			return
		case <-ticker.C:
			if cancelled, err := remapAndScan(false); err != nil || cancelled {
				f.setIndexErr(err)
				return
			}
		}
	}
}

// InputError is the IndexErr of input that stopped before its end, such as
// when the disk its copy is written to filled up. What came is indexed.
type InputError struct{ Err error }

// Error leaves out the copy's file name, which the user never gave.
func (e *InputError) Error() string {
	err := e.Err
	var path *fs.PathError
	if errors.As(err, &path) {
		err = path.Err
	}
	return "input cut off: " + err.Error()
}

func (e *InputError) Unwrap() error { return e.Err }

// setIndexErr records err as the file's background-indexing failure; a nil
// err (the cancelled-not-failed paths pass one) is ignored, as is any
// error after the first — the first failure is the one that explains what
// happened, and later ones are usually its consequences.
func (f *File) setIndexErr(err error) {
	if err == nil {
		return
	}
	f.mu.Lock()
	if f.indexErr == nil {
		f.indexErr = err
	}
	f.mu.Unlock()
}

// IndexErr reports the first fatal error the background indexing hit, or
// nil. Background indexing has no caller to return an error to — Open has
// long since returned by the time growth polling can fail — so without
// this the UI's only signal was Indexed() staying false forever, which is
// indistinguishable from a large file legitimately still being scanned.
func (f *File) IndexErr() error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.indexErr
}

// indexFully rescans the whole file from the start and replaces the
// (partial) index built by Open with the complete one. Rescanning is
// simpler and safer than trying to resume mid-file from Open's quick pass
// (which may stop inside an arbitrary quoted, multi-line field boundary
// tracking), and is cheap since it's a single linear byte scan over data
// already resident from the first pass.
//
// It periodically checks f.stop so Close can cut it short on a huge file
// instead of blocking a quit until the whole file has been scanned.
//
// It also periodically publishes its progress into f.rows (every
// stopCheckInterval rows, piggybacking on the same cadence as the stop
// check) rather than only assigning the complete result once scanning
// finishes. Without this, RowCount/Indexed — and everything the TUI derives
// from them (the footer's row count, and how far j/space/G can move the
// cursor) — stayed frozen at Open's initial quick-scan count for the
// entire background scan, however long that took, then jumped to the full
// count all at once: on a real multi-GB file (this project's own gbizinfo
// sample data, several million rows) that's multiple seconds of the viewer
// looking stuck with zero feedback, capped well short of the file's actual
// size, before "catching up" in one jump. growAndIndex (the piped-stdin
// path) already published incrementally on every poll tick; this brings
// the plain-file-open path in line with it.
//
// A large file is scanned on all CPUs (see scanAhead); only this goroutine
// adds and publishes rows.
//
// indexingStarts runs as indexFully starts; a test swaps it to cut the
// file short at that point.
var indexingStarts = func() {}

func (f *File) indexFully() {
	indexingStarts()
	// Rows are added to full without the lock while readers hold the copies
	// of it published in f.rows (see rowIndex).
	full := rowIndex{maxRows: f.rows.maxRows}
	cancelled, cut := false, false
	// The rows found before a cut are kept, Open's if this scan had
	// found fewer: their bytes were read before it, and readable sorts
	// out which of them are still in the file.
	defer func() {
		if cut {
			f.mu.Lock()
			if full.len() > f.rows.len() {
				f.rows = full
			}
			f.mu.Unlock()
			f.setIndexErr(ErrCutShort)
		}
	}()
	defer endGuard(f, guard(), &cut, true)
	more := func() bool {
		cancelled = f.stopping()
		return !cancelled
	}
	scanAll(f.content, delimiterBytes(f.delimiter), func(r Row) bool {
		full.add(r)
		if full.len()%stopCheckInterval == 0 {
			f.mu.Lock()
			f.rows = full
			f.mu.Unlock()
			rowsPublished(full.len())
			return more()
		}
		return true
	}, full.noteEnd, more)
	if cancelled {
		return
	}

	full.trim()
	f.mu.Lock()
	f.rows = full
	f.indexed = true
	f.mu.Split(f.rows.len())
	f.mu.Unlock()
}

// stopping reports whether Close has asked the indexer to stop.
func (f *File) stopping() bool {
	select {
	case <-f.stop:
		return true
	default:
		return false
	}
}

// span is row i's bytes within f.content. The error is ErrCutShort if the
// file was cut short before their end (see readable and findCut), or
// ErrMoved. Callers hold f.mu, and call it and read the bytes under guard.
func (f *File) span(i int) ([]byte, error) {
	start, end, err := f.place(i)
	if err != nil {
		return nil, err
	}
	if f.readable(end) {
		f.findCut(end)
	}
	if !f.readable(end) {
		return nil, ErrCutShort
	}
	return f.content[start:end], nil
}

// place is where row i starts and ends in f.content, with span's errors.
// Callers hold f.mu, and call it under guard.
func (f *File) place(i int) (start, end int64, err error) {
	if !f.rows.thinned() {
		r := f.rows.at(i)
		return r.Offset(), f.rows.end(r), nil
	}
	return f.thinnedPlace(i)
}

// RowCount returns the number of rows discovered so far. It grows until
// Indexed reports true, after which it is the exact total row count.
func (f *File) RowCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.rows.len()
}

// Indexed reports whether the entire file has been scanned.
func (f *File) Indexed() bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.indexed
}

// HasRow reports whether row i can be read: it was found, and the file
// wasn't cut short before its end. It reads the row's last byte at most.
func (f *File) HasRow(i int) (ok bool) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	if f.closed || i < 0 || i >= f.rows.len() {
		return false
	}
	defer endGuard(f, guard(), &ok, false)
	_, err := f.span(i)
	return err == nil
}

// Row decodes and returns the fields of row i. Only that row's bytes are
// re-parsed, so this stays cheap regardless of file size.
func (f *File) Row(i int) (fields []string, err error) {
	return readRow(f, i, func(span []byte) ([]string, error) { return fieldsOf(span, f.delimiter) })
}

// RowStart is Row with each field cut to its first limit bytes: what the
// grid draws of a row, without copying a cell of hundreds of MB to draw
// its first few characters. The cut may fall inside a character.
func (f *File) RowStart(i, limit int) (fields []string, err error) {
	return readRow(f, i, func(span []byte) ([]string, error) { return fieldStartsOf(span, f.delimiter, limit) })
}

// Cell is the whole value of the cell in column col of row i, as RowStart
// starts it, and "" if the row has fewer columns. The error is of a row
// that can't be read: one out of range, or cut short.
func (f *File) Cell(i, col int) (value string, err error) {
	return readRow(f, i, func(span []byte) (string, error) { return cellOf(span, col, f.delimiter), nil })
}

// CellAsWritten is Cell with the line breaks inside quotes as the file has
// them, where Cell has an LF for a CRLF: what an edit of the cell starts
// from, so that it changes no other.
func (f *File) CellAsWritten(i, col int) (value string, err error) {
	return readRow(f, i, func(span []byte) (string, error) { return cellAsWrittenOf(span, col, f.delimiter), nil })
}

// readRow decodes row i of f from its bytes.
func readRow[T any](f *File, i int, decode func(span []byte) (T, error)) (row T, err error) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	var none T
	if f.closed {
		return none, errors.New("file is closed")
	}
	if i < 0 || i >= f.rows.len() {
		return none, fmt.Errorf("row %d out of range (have %d)", i, f.rows.len())
	}
	defer endGuard(f, guard(), &err, ErrCutShort)
	span, err := f.span(i)
	if err != nil {
		return none, err
	}
	return decode(span)
}

// FieldAt decodes only column col of row i, without decoding the row's
// other columns — see Field's doc for why that matters. It's what makes
// extracting a sort key from every row of a large, wide file practical.
func (f *File) FieldAt(i, col int) (value string, ok bool) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	if f.closed || i < 0 || i >= f.rows.len() {
		return "", false
	}
	defer endGuard(f, guard(), &ok, false)
	span, err := f.span(i)
	if err != nil {
		return "", false
	}
	b, ok := fieldBytesOf(span, col, delimiterBytes(f.delimiter))
	return string(b), ok
}

// delimiterBytes is delimiter as the bytes of the content the index is
// built on: UTF-8, a Shift_JIS or UTF-16 file's content included.
func delimiterBytes(delimiter rune) []byte {
	return []byte(string(delimiter))
}

// Delimiter returns the field separator this file was opened with (either
// Options.Delimiter, or DetectDelimiter's guess if that was left 0) — the
// separator a save should round-trip with, e.g. via edits.WriteCSV.
func (f *File) Delimiter() rune {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.delimiter == 0 {
		return ',' // no row yet to detect it from: as DetectDelimiter answers for no data
	}
	return f.delimiter
}

// crlf and lf are the two line terminators RawRow reports; kept as package
// vars so RawRow can return one without allocating per call.
var (
	crlf = []byte("\r\n")
	lf   = []byte("\n")
)

// RawRow returns a copy of row i's raw record bytes (exactly as they appear
// in the source, quotes and all, excluding the terminating line break) and
// the line terminator that followed the record in the source: "\r\n", "\n",
// or nil for a final row with no trailing newline. It's what lets a save
// write an unmodified row back byte-for-byte instead of re-serializing it —
// preserving the original quoting, spacing, and line endings that a
// round-trip through encoding/csv would otherwise normalize away.
//
// For a Shift_JIS file raw is the record's original Shift_JIS: content
// encoded back, with the characters that don't encode back as they were
// (see sjisExceptions) restored, or the record's bytes in the copy Open
// kept, so the file is never read again. For a UTF-16 file it is content
// encoded back, which gives every byte as it was (see decodeUTF16).
//
// raw is copied (not a sub-slice of the mmap'd content) so it stays valid
// after the lock is released, since a save reads rows one at a time across
// many separate calls rather than under one held lock. terminator is one of
// the shared package slices and must not be mutated by the caller.
func (f *File) RawRow(i int) (raw, terminator []byte, ok bool) {
	return f.rawRow(i, nil)
}

// rawRow is RawRow, finding a row of a file Open kept a copy of from
// *last if it is nearer than the checkpoint before the row, and moving
// *last to the row's end.
func (f *File) rawRow(i int, last *sjisCheckpoint) (raw, terminator []byte, ok bool) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	if f.closed || i < 0 || i >= f.rows.len() {
		return nil, nil, false
	}
	defer endGuard(f, guard(), &ok, false)
	start, end, err := f.place(i)
	if err != nil {
		return nil, nil, false
	}
	// The byte after the row, read for its terminator, must be there too.
	if !f.readable(min(end+1, int64(len(f.content)))) {
		return nil, nil, false
	}
	span := f.content[start:end]
	switch {
	case !f.Transcodes():
		raw = append([]byte(nil), span...)
	case f.inUTF16():
		if raw, ok = encodeUTF16(span, f.encoding); !ok {
			return nil, nil, false
		}
	case !f.sjisExact:
		return nil, nil, false
	case f.sjisRaw != nil:
		from := sjisRawOffset(f.sjisRaw, f.sjisCheckpoints, start, last)
		if from < 0 {
			return nil, nil, false
		}
		to := sjisRawOffset(f.sjisRaw, f.sjisCheckpoints, end, &sjisCheckpoint{at: start, raw: int64(from)})
		if to < from {
			return nil, nil, false
		}
		if last != nil {
			*last = sjisCheckpoint{at: end, raw: int64(to)}
		}
		raw = bytes.Clone(f.sjisRaw[from:to])
	default:
		if raw, err = encodeSJISSpan(span, start, f.sjisExceptions); err != nil {
			return nil, nil, false
		}
	}
	switch {
	case int(end) >= len(f.content):
		terminator = nil
	case f.content[end] == '\r':
		terminator = crlf
	default: // f.content[end] == '\n'
		terminator = lf
	}
	if f.inUTF16() {
		terminator, _ = encodeUTF16(terminator, f.encoding)
	}
	// Looked for after the copy: a save must not write the zeros of a cut
	// made during it.
	f.findCut(end)
	if !f.readable(min(end+1, int64(len(f.content)))) || !f.endsRow(end) {
		return nil, nil, false
	}
	return raw, terminator, true
}

// RawRows returns a RawRow that remembers where the last row it gave
// ends and finds a row after it from there, for a save, which reads the
// rows in order. RawRow alone finds each row of a file Open kept a copy
// of from the checkpoint before it, which for short rows is hundreds of
// rows back. The place is the returned function's own, so two saves
// don't move each other's; one function is not to be called from two
// goroutines at once.
func (f *File) RawRows() func(i int) (raw, terminator []byte, ok bool) {
	var last sjisCheckpoint
	return func(i int) ([]byte, []byte, bool) { return f.rawRow(i, &last) }
}

// Preamble returns the bytes a save must emit before the first row to
// reproduce the source's framing — the BOM if the source had one, else nil.
// The returned slice is shared and must only be written, not mutated.
func (f *File) Preamble() []byte {
	f.mu.RLock()
	defer f.mu.RUnlock()
	switch {
	case !f.hadBOM:
		return nil
	case f.encoding == EncodingUTF16LE:
		return utf16LEBOM
	case f.encoding == EncodingUTF16BE:
		return utf16BEBOM
	default:
		return utf8BOM
	}
}

// Transcodes reports whether RawRow's bytes are in an encoding other than
// the UTF-8 the rest of File speaks (Shift_JIS, UTF-16), so that a save
// writes an edited row's new values through EncodeField and keeps the rest
// of the row's bytes (see RawFields) instead of writing UTF-8. content is
// then the file's decoding, on the heap, not the mapping.
func (f *File) Transcodes() bool { return f.encoding == EncodingShiftJIS || f.inUTF16() }

func (f *File) inUTF16() bool {
	return f.encoding == EncodingUTF16LE || f.encoding == EncodingUTF16BE
}

// ReadBack is s as a save writes it and the file then reads it back: s
// itself, but in Shift_JIS a character with no code of its own is written
// as the look-alike Windows writes it as ("〜" as "～", see
// cp932LookAlikes). A save quotes an edited value by what it reads back
// as, so that one written as the delimiter's code is quoted.
func (f *File) ReadBack(s string) string {
	if f.encoding == EncodingShiftJIS {
		return shiftJISReadBack(s)
	}
	return s
}

// EncodeField is s in the file's encoding: s itself for UTF-8; for
// Shift_JIS, as Windows writes it (see shiftJISField), or an
// *UnencodableError for a character Shift_JIS has no code for; for
// UTF-16, in that, or an error if s isn't text. A
// non-ASCII s for a file detected as UTF-8 or Shift_JIS that has bytes
// that aren't is an *OtherBytesError instead, and any s for one that may
// be UTF-16 a *MaybeUTF16Error.
func (f *File) EncodeField(s string) ([]byte, error) {
	if f.maybeUTF16 != EncodingAuto {
		return nil, &MaybeUTF16Error{From: f.maybeUTF16}
	}
	if f.inUTF16() {
		return utf16Field(s, f.encoding)
	}
	if f.sniffed && !isASCII(s) {
		if row := f.firstOtherBytesRow(); row >= 0 {
			name := "UTF-8"
			if f.encoding == EncodingShiftJIS {
				name = "Shift_JIS"
			}
			return nil, &OtherBytesError{Row: row, Encoding: name}
		}
	}
	if f.encoding == EncodingShiftJIS {
		return shiftJISField(s)
	}
	return []byte(s), nil
}

// firstOtherBytesRow is the file row of the first byte that isn't in the
// file's encoding, or -1, checked over the whole file on the first call
// only. The row is right only once every row is indexed, which a save,
// the only caller, waits for. A closed file counts as having none: its
// save fails on its rows.
func (f *File) firstOtherBytesRow() int {
	f.otherBytesOnce.Do(func() {
		f.mu.RLock()
		defer f.mu.RUnlock()
		f.otherBytesRow = -1
		if f.closed {
			return
		}
		at := f.notSJISAt
		if f.encoding != EncodingShiftJIS {
			at = int64(f.contentNotUTF8())
		}
		if at >= 0 {
			f.otherBytesRow = f.rowHolding(at)
		}
	})
	return f.otherBytesRow
}

// contentNotUTF8 is firstNotUTF8 of f.content, with f.mu held; -1 if the
// file is found cut short: its save fails on the rows past the cut
// instead.
func (f *File) contentNotUTF8() (at int) {
	defer endGuard(f, guard(), &at, -1)
	return firstNotUTF8(f.content)
}

// RawFields splits raw, a record as RawRow returns it, into its fields'
// bytes, quotes included, by the rules FieldsFunc splits decoded content
// by. For Shift_JIS it steps over whole characters and looks for the
// delimiter only where one starts, so a delimiter such as '|' that is
// also the second byte of a character ("ポ" is 83 7C) doesn't split one,
// and a two-byte one ("、" 81 41) is found as that character, at any of
// its codes ("ⅰ" is FA 40 and EE EF). nil if the delimiter has no code in
// the file's encoding.
func (f *File) RawFields(raw []byte) (fields, separators [][]byte) {
	if !f.Transcodes() {
		return splitUTF8Fields(raw, delimiterBytes(f.Delimiter()))
	}
	if f.inUTF16() {
		return splitUTF16Fields(raw, delimiterBytes(f.Delimiter()), f.encoding)
	}
	delimiters := sjisCodes(f.Delimiter())
	if len(delimiters) == 0 {
		return nil, nil
	}
	return splitFields(raw, delimiters, func(i int) int { return sjisCharLen(raw, i) })
}

// delimiterAt is the length of the one of delimiters b starts with, or 0.
func delimiterAt(b []byte, delimiters [][]byte) int {
	for _, d := range delimiters {
		if bytes.HasPrefix(b, d) {
			return len(d)
		}
	}
	return 0
}

// RawContains reports whether row i's raw, undecoded bytes can hold a field
// that contains substr, without paying for a CSV decode at all — no
// allocation, no quote-aware state machine, just a substring search
// directly against the mmap'd bytes. It exists as a cheap pre-filter for a text search that (unlike a
// sort key, which lives in one known column) can match any column: without
// it, finding one rare match means fully decoding every row along the way
// with Row, and a real CSV in the wild can have single rows hundreds of KB
// long, making that decode the dominant cost of the scan rather than the
// search itself.
//
// A true isn't quite guaranteed to mean a field that, once decoded,
// contains substr (substr could straddle a field boundary, or its pieces
// could be apart from each other, see rawContains) — callers must still
// confirm with a real decode (Row) before treating this as a match. It
// only ever produces false positives, never false negatives, so no
// genuine match is ever skipped: a quote or a line break in substr, which
// the file can spell as "" or CRLF, is where it is cut into pieces,
// looked for one after the other.
func (f *File) RawContains(i int, substr []byte) (found bool) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	if f.closed || i < 0 || i >= f.rows.len() {
		return false
	}
	defer endGuard(f, guard(), &found, false)
	span, err := f.span(i)
	if err != nil {
		return false
	}
	return rawContains(span, substr)
}

// rawContains is RawContains of a record's bytes, span: whether span holds
// the pieces of substr that decoding a field leaves as they are, one after
// the other, so that a query of many pieces reads span once. Decoding
// drops only the second of two quotes and the CR before an LF inside a
// field (see decodeQuotedFieldBytes), so substr is cut after each quote
// and at each LF. A field is never longer than its bytes in the file.
func rawContains(span, substr []byte) bool {
	if len(substr) > len(span) {
		return false
	}
	start := 0
	for i, c := range substr {
		end := i
		switch c {
		case '"':
			end++
		case '\n':
		default:
			continue
		}
		at := bytes.Index(span, substr[start:end])
		if at < 0 {
			return false
		}
		span = span[at+end-start:]
		start = i + 1
	}
	return bytes.Contains(span, substr[start:])
}

// FieldsFunc calls yield with the zero-copy bytes of every field of row i,
// in column order, stopping early if yield returns false — see the
// package-level FieldsFunc's doc for why this exists (a search or filter
// scan testing each field against a pattern) instead of Row, which
// allocates a fresh []string of every column whether the scan needs all
// of them or not. It reports whether i was in range; false (and no calls
// to yield at all) mirrors Row's err != nil, so callers that already
// treat "row out of range" as "no match" can drop it exactly the same
// way they drop that error today.
//
// Every value yield receives aliases f.content directly, which is only
// safe because the whole walk runs under f.mu's read lock — the same
// lock Close's unmap waits out. yield must not retain that slice past its
// own call.
func (f *File) FieldsFunc(i int, yield func(col int, value []byte) bool) (ok bool) {
	mu := f.mu.row(i)
	mu.RLock()
	defer mu.RUnlock()
	if f.closed || i < 0 || i >= f.rows.len() {
		return false
	}
	defer endGuard(f, guard(), &ok, false)
	span, err := f.span(i)
	if err != nil {
		return false
	}
	fieldsFuncOf(span, delimiterBytes(f.delimiter), yield)
	return true
}

// Close signals any in-flight background indexing to stop, waits for it to
// actually exit, then unmaps and closes the underlying file. Waiting for
// indexFully is required for safety: unmapping while it's still reading
// data would be a use-after-unmap access.
//
// Unmapping itself happens under f.mu's write lock, which Row also takes
// (as a read lock) for the whole time it's decoding a row. Callers besides
// indexFully can still have a Row call in flight when Close runs — e.g. a
// sort's key-extraction pass, which reads rows from its own goroutine via a
// bubbletea Cmd that isn't tracked by f.wg — so without this lock, Close
// could unmap the file out from under a concurrent Read, segfaulting rather
// than erroring. Taking the write lock here blocks Close until any such
// read finishes, and the closed flag set under the same lock makes any Row
// call that arrives after Close return a plain error instead of touching
// the now-unmapped memory.
func (f *File) Close() error {
	f.stopOnce.Do(func() {
		if f.stop != nil {
			close(f.stop)
		}
	})
	f.wg.Wait()

	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true

	var err error
	if f.data != nil {
		err = f.data.Unmap()
	}
	if f.osFile != nil {
		if cerr := f.osFile.Close(); err == nil {
			err = cerr
		}
	}
	if f.copyPath != "" {
		err = errors.Join(err, os.Remove(f.copyPath))
		f.copyPath = ""
	}
	return err
}
