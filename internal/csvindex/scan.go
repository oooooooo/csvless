// Package csvindex builds a byte-offset index of CSV records so a large
// file (e.g. mapped via mmap) can be paged and jumped to at random without
// ever holding the whole file as parsed records in memory.
package csvindex

import (
	"bytes"
	"fmt"
)

// Row is the byte span of one CSV record within the source data, including
// any newlines embedded in quoted fields (but excluding the record's
// terminating line break), packed into a single uint64 rather than a
// {int64, int32} struct: on a 64-bit build the struct form pads out to 16
// bytes (Length's 4 bytes plus 4 of alignment padding after it), and
// File.rows can run into the millions of entries for a genuinely large
// CSV — a real difference in how much of the row index fits in cache
// during a full-file scan or search. rowLengthBits low bits hold the
// record's length; the rest holds its starting offset.
//
// Row is still computed eagerly at scan time, exactly as the {Offset,
// Length} struct form was — this is a tighter encoding of the same two
// numbers, not a lazy derivation from a neighboring row's offset. A lazy
// "Length[i] = Offset[i+1] - Offset[i]" scheme was considered and
// rejected: File.rows is published incrementally while a large file is
// still being indexed (see indexFully/growAndIndex), so the row that's
// currently last in a partial index doesn't yet have a next offset to
// derive from, and falling back to the file's current mmap'd length
// instead would make that row's span balloon to include every byte not
// yet scanned into a later row — silently corrupting whatever's on
// screen while a big file is still loading.
type Row uint64

const (
	// rowLengthBits is how many of Row's 64 bits hold the record's length,
	// leaving the rest for its starting offset. 24 bits (16 MiB) covers
	// almost every real CSV row; a longer one stores a marker instead (see
	// newRow) and its exact end is kept apart. The remaining 40 bits
	// (~1 TiB of offset) covers any file actually practical to mmap today.
	rowLengthBits = 24
	rowLengthMask = uint64(1)<<rowLengthBits - 1

	maxRowLength = int64(rowLengthMask)
	maxRowOffset = int64(1)<<(64-rowLengthBits) - 1
)

// newRow packs offset and length into a Row. A length at or past
// maxRowLength is stored as maxRowLength, a marker meaning "at least this
// long" (see long): a 16 MiB cell is valid CSV, and the indexer panicked
// on it. Whoever indexes the row keeps its exact end (File.longEnds), or
// rowSpan finds it again. An offset past maxRowOffset still panics rather
// than wrapping silently: a wrapped Offset would misdirect every read of
// that row and, since rows are stored in increasing offset order, of
// every row after it.
func newRow(offset, length int64) Row {
	// As unsigned, a negative offset is past maxRowOffset too.
	if uint64(offset) > uint64(maxRowOffset) || length < 0 {
		badRow(offset, length)
	}
	return Row(uint64(offset)<<rowLengthBits | uint64(min(length, maxRowLength)))
}

// badRow panics for newRow, kept out of it so newRow, called for every
// row scanned, stays small enough to inline.
func badRow(offset, length int64) {
	if length < 0 {
		panic(fmt.Sprintf("csvindex: negative row length %d", length))
	}
	panic(fmt.Sprintf("csvindex: row offset %d exceeds the packed Row encoding's %d-bit limit (%d)", offset, 64-rowLengthBits, maxRowOffset))
}

// Offset is the row's starting byte offset within the source data.
func (r Row) Offset() int64 { return int64(uint64(r) >> rowLengthBits) }

// Length is the row's byte length within the source data, or, for a long
// row, maxRowLength: a lower bound.
func (r Row) Length() int64 { return int64(uint64(r) & rowLengthMask) }

// long reports whether r's length is the marker newRow stores for a row
// at least maxRowLength long, whose exact end Length can't give.
func (r Row) long() bool { return r.Length() == maxRowLength }

// rowSpan is row's bytes within data, split on delimiter. A long row's
// end is found by scanning it again, as scanFrom found it: the line
// ending of its first record, or the end of data. File keeps the end
// instead (see File.span), so this costs a pass over the row only for
// Scan's rows.
func rowSpan(data []byte, row Row, delimiter []byte) []byte {
	start := row.Offset()
	if !row.long() {
		return data[start : start+row.Length()]
	}
	end := len(data)
	scanFrom(data[start:], delimiter, scanState{}, func(Row) bool { return false }, func(_ Row, recordEnd int) {
		end = int(start) + recordEnd
	})
	return data[start:end]
}

// stopCheckInterval is how many rows File's background indexing goroutines
// scan between polls of f.stop, so Close can cut a huge scan short without
// the scan paying a channel check on every single row.
const stopCheckInterval = 1000

// scanSampleRows caps how many rows Scan samples up front to estimate an
// average row length for preallocating the full result. Scan has no
// caller-supplied sample to reuse the way indexFully reuses Open's quick
// pass (see estimateRowCount), so it takes its own small one here; capping
// it bounds the sample pass's cost to a fixed fraction of a huge file
// rather than a growing one.
const scanSampleRows = 500

// Scan walks data (e.g. an mmap'd file's bytes), split on commas, and
// returns the byte span of every CSV record. It is quote-aware per RFC
// 4180: a newline inside a quoted field does not end the record, and a
// doubled quote ("") inside a quoted field does not end the quoted
// section. A quote opens a quoted field only where a field starts.
//
// It scans data twice: once, bounded to scanSampleRows, to estimate an
// average row length and preallocate rows' backing array, then once more in
// full into that preallocation. This mirrors indexFully's own
// sample-then-rescan-from-scratch approach (see its doc for why resuming
// mid-scan from the sample, rather than rescanning, isn't worth the extra
// bookkeeping) rather than resuming scanFrom from the sample pass's cutoff
// state: this file's scan/scanFrom already guarantee a full rescan is a
// cheap linear pass over bytes still resident from the first one, and the
// sample is capped small enough that rescanning the bytes it covered is
// noise next to the reallocations it lets the full pass skip.
func Scan(data []byte) []Row {
	sampled, sampledEnd := 0, 0
	comma := []byte{','}
	// noteLong, called before visit for a long row, gives its end.
	scan(data, comma, func(r Row) bool {
		sampled++
		if !r.long() {
			sampledEnd = int(r.Offset() + r.Length())
		}
		return sampled < scanSampleRows
	}, func(_ Row, end int) { sampledEnd = end })

	rows := make([]Row, 0, estimateRowCount(len(data), sampled, sampledEnd))
	scan(data, comma, func(r Row) bool {
		rows = append(rows, r)
		return true
	}, nil)
	return rows
}

// scanState is a quote-aware scanner's progress: everything needed to
// resume scanning correctly once more bytes have been appended to data,
// without rescanning bytes already visited and without losing track of a
// quoted (possibly multi-line) field that might span the boundary between
// two calls. The zero value starts a scan from the beginning.
//
// This is what makes incremental indexing of a growing file (see File's
// growAndIndex, used for piped stdin) both correct and cheap: a naive
// approach would have to either rescan the whole file from scratch on every
// growth tick (fine for a one-off full scan of a file already resident in
// page cache, but quadratic over the course of ingesting a multi-GB stream
// in small increments) or resume scanning blind to whether the previous
// chunk left off inside a quote (silently corrupting any CSV with a
// multi-line quoted field that happens to straddle a growth boundary).
type scanState struct {
	pos         int // next byte to examine
	recordStart int // start of the record currently being scanned (not yet terminated)
	inQuote     bool
}

// scanFrom resumes scanning data, split on delimiter (the UTF-8 bytes of
// one character), from state (the zero value scans from the start),
// calling visit for every complete record found from state.pos
// onward (see emit for noteLong, given each long record's end), and
// returns the updated state. data must be prefix-stable: bytes
// already visited on a previous call must never change, only be appended
// to past that call's len(data) — exactly what a file being written
// append-only (e.g. a temp file being filled by a concurrent stdin copy)
// guarantees.
//
// Unlike scan, scanFrom never flushes a final record that hasn't been
// terminated by a newline: for a still-growing file that just means "wait
// for more data," not "this is the whole record." Callers that know
// they've reached true EOF should flush data[state.recordStart:] as one
// last record themselves once scanFrom returns, if that span is non-empty.
// scanFrom's quote handling deliberately duplicates, rather than shares,
// the quote rules that row.go's fieldsFuncOf and File.RawFields also
// implement — a quote opens a quoted field only where a field starts, as
// in CPython's csv module and Rust's csv-core, and "" inside one is a
// quote:
// the two operate at different granularities (record boundaries across a
// possibly-growing multi-GB byte stream here, one field within one
// already-delimited record there), so a shared abstraction would have to
// carry both the resumable scanState machinery and the per-field
// index-arithmetic — more surface to get wrong than the rule being
// duplicated, which is small, frozen by the RFC, and pinned by both
// files' tests.
func scanFrom(data []byte, delimiter []byte, state scanState, visit func(Row) bool, noteLong func(r Row, end int)) scanState {
	inQuote := state.inQuote
	recordStart := state.recordStart

	i := state.pos
	// newline is the first '\n' at or after i, or len(data) if there is
	// none. It is kept while i stays before it, so a line with quotes
	// inside its fields is searched for its end once, not once a quote.
	newline := -1
	for i < len(data) {
		if inQuote {
			j := bytes.IndexByte(data[i:], '"')
			if j < 0 {
				i = len(data)
				break
			}
			i += j
			if i+1 == len(data) {
				// A quote at the end of data so far may be the first of
				// an escaped pair: decide once the next byte comes.
				break
			}
			if data[i+1] == '"' {
				i += 2
				continue
			}
			inQuote = false
			i++
			continue
		}

		if newline < i {
			newline = len(data)
			if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
				newline = i + n
			}
		}
		if q := bytes.IndexByte(data[i:newline], '"'); q >= 0 {
			i += q
			inQuote = fieldStartsAt(data, recordStart, i, delimiter)
			i++
			continue
		}
		if newline == len(data) {
			i = len(data)
			break
		}
		i = newline

		end := i
		if end > recordStart && data[end-1] == '\r' {
			end--
		}
		// emit, written out: the call, which the compiler won't inline,
		// slowed indexing a million short rows by 4%.
		r := newRow(int64(recordStart), int64(end-recordStart))
		if r.long() && noteLong != nil {
			noteLong(r, end)
		}
		if !visit(r) {
			return scanState{pos: i, recordStart: recordStart, inQuote: inQuote}
		}
		recordStart = i + 1
		i++
	}

	return scanState{pos: i, recordStart: recordStart, inQuote: inQuote}
}

// fieldStartsAt reports whether data[i], in the record starting at
// recordStart, is the first byte of a field: the record's first, or the
// first after delimiter.
func fieldStartsAt(data []byte, recordStart, i int, delimiter []byte) bool {
	return i == recordStart || i-len(delimiter) >= recordStart && bytes.Equal(data[i-len(delimiter):i], delimiter)
}

// scan is the shared quote-aware state machine for a one-shot scan of a
// complete, static data slice. It calls visit once for every CSV record
// found, in order, including a final record not terminated by a trailing
// newline (and noteLong as emit does), and never buffers the result
// itself so callers (Scan, and
// File's one-shot indexing of an already-complete file) can decide how to
// store or publish rows as they're discovered. visit returns false to stop
// scanning early; because visit is only ever called once a full record
// boundary has been found (i.e. not while inside a quoted field), stopping
// early never leaves the scan mid-record.
func scan(data []byte, delimiter []byte, visit func(Row) bool, noteLong func(r Row, end int)) {
	if len(data) == 0 {
		return
	}

	// scanFrom must not be trusted to have run to the true end of data just
	// because it returned: visit may have stopped it early (e.g. Open's
	// synchronous quick pass, which only wants the first initialRowTarget
	// rows). The trailing partial-record flush below is only correct once
	// data has genuinely been exhausted, so early stops need to suppress
	// it explicitly rather than relying on scanState's position alone.
	stopped := false
	st := scanFrom(data, delimiter, scanState{}, func(r Row) bool {
		ok := visit(r)
		if !ok {
			stopped = true
		}
		return ok
	}, noteLong)
	if !stopped {
		flushTail(data, st, visit, noteLong)
	}
}

// flushTail emits the record st left pending at the end of data, one with
// no line ending after it, once no more bytes will come.
func flushTail(data []byte, st scanState, visit func(Row) bool, noteLong func(r Row, end int)) {
	if st.recordStart < len(data) {
		emit(st.recordStart, len(data), visit, noteLong)
	}
}

// emit gives the record data[start:end] to scan's callbacks, as scanFrom
// does inline: noteLong, if non-nil, with its end when it is long, and
// then visit, whose result it returns. noteLong comes first so that visit
// can rely on the end already being kept (File publishes the row in
// visit; rowSpan and Scan read the end noteLong gave).
func emit(start, end int, visit func(Row) bool, noteLong func(r Row, end int)) bool {
	r := newRow(int64(start), int64(end-start))
	if r.long() && noteLong != nil {
		noteLong(r, end)
	}
	return visit(r)
}
