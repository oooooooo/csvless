// Package edits tracks in-memory changes to CSV cells and writes them back
// out. It never touches the source file directly: csvindex.File is an
// mmap'd, effectively read-only view, and a written cell can be a
// different byte length than the original, which would invalidate every
// later row's offset in the index. Keeping edits as a sparse overlay and
// only materializing them on an explicit save sidesteps that entirely.
package edits

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// Overlay is a sparse set of edited cells, keyed by data row (0-based,
// excluding the header) and column index. Edits are grouped by row so that
// applying a row's edits costs only that row's edits, not every edit.
type Overlay struct {
	rows map[int]map[int]string
	n    int
	rev  int
}

// New returns an empty Overlay.
func New() *Overlay {
	return &Overlay{rows: make(map[int]map[int]string)}
}

// Set records an edit to the cell at (row, col).
func (o *Overlay) Set(row, col int, value string) {
	r, ok := o.rows[row]
	if !ok {
		r = make(map[int]string)
		o.rows[row] = r
	}
	if _, ok := r[col]; !ok {
		o.n++
	}
	r[col] = value
	o.rev++
}

// Get returns the edited value at (row, col), if any.
func (o *Overlay) Get(row, col int) (string, bool) {
	v, ok := o.rows[row][col]
	return v, ok
}

// Has reports whether (row, col) carries an edit. It's Get without the value,
// for the render path, which only needs to know whether to mark the cell as
// modified and would otherwise pay for a string it never reads.
func (o *Overlay) Has(row, col int) bool {
	_, ok := o.rows[row][col]
	return ok
}

// Delete drops any edit recorded at (row, col), so the cell reverts to the
// source file's own value, and reports whether there was one to drop. It's
// what makes an edit undoable: because the overlay is a sparse layer over an
// untouched source (see the package doc), restoring the original value is
// just forgetting the overlay entry — nothing has to be remembered separately
// to restore from.
func (o *Overlay) Delete(row, col int) bool {
	r := o.rows[row]
	if _, ok := r[col]; !ok {
		return false
	}
	delete(r, col)
	if len(r) == 0 {
		delete(o.rows, row)
	}
	o.n--
	o.rev++
	return true
}

// Rev changes on every Set and on every Delete that removes an edit. A
// save records it from the Clone it writes, so when the save finishes the
// caller can tell whether edits were made in the meantime.
func (o *Overlay) Rev() int {
	return o.rev
}

// Clone returns an independent copy. A save runs in the background while
// the UI keeps editing, and Overlay is not safe for concurrent use, so the
// save writes a copy taken when it starts.
func (o *Overlay) Clone() *Overlay {
	c := &Overlay{rows: make(map[int]map[int]string, len(o.rows)), n: o.n, rev: o.rev}
	for row, r := range o.rows {
		c.rows[row] = maps.Clone(r)
	}
	return c
}

// Len returns the number of edited cells.
func (o *Overlay) Len() int {
	return o.n
}

// Each calls fn once per edited cell, in no particular order.
func (o *Overlay) Each(fn func(row, col int, value string)) {
	for row, r := range o.rows {
		for col, v := range r {
			fn(row, col, v)
		}
	}
}

// HasRow reports whether data row `row` has any edit.
func (o *Overlay) HasRow(row int) bool {
	_, ok := o.rows[row]
	return ok
}

// Changes counts the cells where o differs from base, the overlay a save
// last wrote: edits added or changed since, and edits removed since (U),
// which the file still holds. A nil base means nothing was saved yet.
func (o *Overlay) Changes(base *Overlay) int {
	if base == nil {
		return o.n
	}
	n := 0
	o.Each(func(row, col int, v string) {
		if b, ok := base.Get(row, col); !ok || b != v {
			n++
		}
	})
	base.Each(func(row, col int, _ string) {
		if !o.Has(row, col) {
			n++
		}
	})
	return n
}

// Width returns how many fields data row `row` needs to hold its edits:
// one past its rightmost edited column, or 0 if it has none. A ragged row
// can be shorter than the header, and its missing cells can still be
// edited.
func (o *Overlay) Width(row int) int {
	w := 0
	for col := range o.rows[row] {
		w = max(w, col+1)
	}
	return w
}

// Apply substitutes any edits recorded for data row `row` into fields and
// returns the result, extended with empty fields first if an edit lies
// past the row's end (see Width).
func (o *Overlay) Apply(row int, fields []string) []string {
	if w := o.Width(row); w > len(fields) {
		fields = append(fields, make([]string, w-len(fields))...)
	}
	for col, v := range o.rows[row] {
		fields[col] = v
	}
	return fields
}

// RawSource supplies, for a minimal-diff save, each row's original raw bytes
// (so whatever wasn't edited can be copied back verbatim) and how it splits
// into fields. It's the subset of *csvindex.File that WriteCSV depends on,
// as an interface so the write logic stays testable without a real file.
type RawSource interface {
	// RawRow returns file row i's raw record bytes (excluding its terminating
	// line break) and that terminator ("\r\n", "\n", or nil for a final row
	// with no trailing newline). ok is false if i is out of range.
	RawRow(i int) (raw, terminator []byte, ok bool)
	// RowStart returns file row i's fields as they are shown, each cut to
	// its first limit bytes, with an error that is csvindex.ErrMalformed
	// for a row that isn't valid CSV. A save needs only how many there are,
	// and only of a source that Transcodes: a UTF-8 row's bytes tell it.
	RowStart(i, limit int) ([]string, error)
	// Delimiter returns the field separator the source was read with.
	Delimiter() rune
	// Transcodes reports whether RawRow's bytes are not UTF-8 (Shift_JIS, UTF-16).
	Transcodes() bool
	// ReadBack returns s as EncodeField writes it and the source then
	// reads it back, which a look-alike can change ("〜" as "～").
	ReadBack(s string) string
	// EncodeField returns s in the source's encoding, or an error if s
	// can't be written in it. A save checks every edited value with it,
	// in a UTF-8 source too.
	EncodeField(s string) ([]byte, error)
	// RawFields splits a RawRow record into its fields' bytes, quotes and
	// all, and the separators' bytes between them, or returns nil fields
	// if it can't.
	RawFields(raw []byte) (fields, separators [][]byte)
}

// rawRowsSource is a RawSource that can give a RawRow for reading every
// row in order faster than RawRow itself (see csvindex.File.RawRows).
type rawRowsSource interface {
	RawRows() func(i int) (raw, terminator []byte, ok bool)
}

// rowWriterSource is a RawSource that can write a row without giving all of
// it at once (see csvindex.File.RowWriter).
type rowWriterSource interface {
	RowWriter() func(w io.Writer, i int) (ok bool, err error)
}

// CellError is a save failing on one cell: Row is its file row (0-based,
// the header included) and Col its column.
type CellError struct {
	Row, Col int
	Err      error
}

func (e *CellError) Error() string {
	return fmt.Sprintf("row %d, column %d: %v", e.Row+1, e.Col+1, e.Err)
}

func (e *CellError) Unwrap() error { return e.Err }

// delimiterSniffer is a RawSource that can tell which delimiter a file that
// starts with the given rows is detected with (see
// csvindex.File.SniffDelimiter).
type delimiterSniffer interface {
	SniffDelimiter(head []byte) rune
}

// WriteCSV writes headerRows header rows (file rows [0, headerRows), never
// edited) followed by dataRows data rows to w, in the source's original byte
// order. A row with no recorded edit is copied out verbatim from src.RawRow —
// preserving its exact quoting, spacing, and line ending — so a save touches
// only the cells actually changed and leaves everything else byte-identical
// (the whole point: a re-serialize-everything save reflows quotes and line
// endings on every row, turning one edit into a diff against the entire
// file). A row that has an edit keeps its other cells' bytes too, and its
// line terminator (see writeSpliced).
//
// The overlay is keyed by data-row index (0-based, excluding the header), so
// header rows are always written verbatim and data row i maps to overlay row
// i. w receives the source's own encoding, so a character with more than
// one Shift_JIS code, or bytes that decode to no character, stay as they
// were outside the edited cells. The caller writes any BOM (see
// csvindex.File.Preamble).
//
// An edited cell among the first rows is quoted for another delimiter in it
// too, if the file would be detected with that one without the quotes, as
// DuckDB quotes the '#' its own detection would take for a comment.
func WriteCSV(w io.Writer, src RawSource, headerRows, dataRows int, overlay *Overlay) error {
	rawRow := src.RawRow
	if rows, ok := src.(rawRowsSource); ok {
		rawRow = rows.RawRows()
	}
	editedRows := make(map[int]bool, overlay.Len())
	overlay.Each(func(row, _ int, _ string) { editedRows[row] = true })

	var sb strings.Builder

	writeRow := func(w io.Writer, fileRow int) (bool, error) {
		raw, term, ok := rawRow(fileRow)
		if !ok {
			return false, nil
		}
		if _, err := w.Write(raw); err != nil {
			return true, err
		}
		_, err := w.Write(term)
		return true, err
	}
	if rows, ok := src.(rowWriterSource); ok {
		writeRow = rows.RowWriter()
	}
	writeRows := func(w io.Writer, from, to int, quoteAll bool) error {
		bw := bufio.NewWriter(w)
		for fileRow := from; fileRow < to; fileRow++ {
			if dataRow := fileRow - headerRows; dataRow >= 0 && editedRows[dataRow] {
				if err := writeSpliced(bw, src, rawRow, fileRow, dataRow, overlay, quoteAll, &sb); err != nil {
					return err
				}
				continue
			}
			ok, err := writeRow(bw, fileRow)
			if !ok {
				return fmt.Errorf("row %d unavailable for save", fileRow)
			}
			if err != nil {
				return err
			}
		}
		return bw.Flush()
	}

	rows := headerRows + dataRows
	head := min(rows, csvindex.SniffLines)
	quoteAll := false
	if sniffer, ok := src.(delimiterSniffer); ok && hasOtherDelimiter(overlay, head-headerRows, src.Delimiter()) {
		detected := func(quoteAll bool) (rune, error) {
			// UTF-16 takes up to twice as many bytes as the text they are
			// looked at as.
			start := &limitedBuffer{limit: 2 * csvindex.SniffBytes}
			if err := writeRows(start, 0, head, quoteAll); err != nil && !errors.Is(err, errBufferFull) {
				return 0, err
			}
			return sniffer.SniffDelimiter(start.Bytes()), nil
		}
		d, err := detected(false)
		if err == nil && d != src.Delimiter() {
			d, err = detected(true)
			quoteAll = d == src.Delimiter()
		}
		if err != nil {
			return err
		}
	}
	if err := writeRows(w, 0, head, quoteAll); err != nil {
		return err
	}
	return writeRows(w, head, rows, false)
}

// hasOtherDelimiter reports whether an edit of the first rows data rows has
// a delimiter in it that a file can be detected with, other than delimiter.
func hasOtherDelimiter(overlay *Overlay, rows int, delimiter rune) bool {
	found := false
	overlay.Each(func(row, _ int, value string) {
		found = found || row < rows && mayReadAsDelimiter(value, delimiter)
	})
	return found
}

func mayReadAsDelimiter(value string, delimiter rune) bool {
	return strings.ContainsFunc(value, func(r rune) bool {
		return r != delimiter && csvindex.IsCandidateDelimiter(r)
	})
}

// errBufferFull is a write to a limitedBuffer that holds all it takes.
var errBufferFull = errors.New("buffer full")

// limitedBuffer keeps the first limit bytes written to it.
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.Len()
	if len(p) <= room {
		return b.Buffer.Write(p)
	}
	n, _ := b.Buffer.Write(p[:room])
	return n, errBufferFull
}

// ErrBytesNotKept is a save of an edited row that couldn't keep the
// original bytes of the cells, or the separators, the user didn't edit,
// refused rather than writing them anew.
var ErrBytesNotKept = errors.New("its original bytes can't be kept in the edited row")

// writeSpliced writes an edited row: each cell the user didn't edit, and
// each separator, as its original bytes, each edited cell quoted as
// serializeRecord would quote it and encoded with
// EncodeField, a separator for a new column as the row's last one (or the
// encoded delimiter in a row of one cell), and the row's own terminator.
// A row whose bytes can't be split as it decodes, or whose kept cells
// wouldn't read back as they were next to the new ones, fails the save
// with a *CellError naming the first kept cell (see ErrBytesNotKept), or
// the kept cell a new one after it would join (see JoinsSeparatorError
// and ErrQuoteNeverClosed); only
// a row with nothing to keep (an empty one, or one cell the user edited
// when the delimiter has no code) is written anew (see writeWhole). A
// cell EncodeField can't encode fails the save with a *CellError naming
// it, rather than writing something else.
func writeSpliced(bw *bufio.Writer, src RawSource, rawRow func(int) ([]byte, []byte, bool), fileRow, dataRow int, overlay *Overlay, quoteAll bool, sb *strings.Builder) error {
	raw, term, ok := rawRow(fileRow)
	if !ok {
		return fmt.Errorf("row %d unavailable for save", fileRow)
	}
	rawFields, separators := src.RawFields(raw)
	// The number of cells the row shows, and whether its pieces can't read
	// differently side by side, as those of a row of valid UTF-8 CSV
	// can't. Those of any other row are checked below. For UTF-8 both come
	// from raw: another program can write over the file between two reads.
	shown, safe := len(rawFields), false
	if src.Transcodes() {
		fields, err := src.RowStart(fileRow, 0)
		if err != nil && !errors.Is(err, csvindex.ErrMalformed) {
			return err
		}
		shown = len(fields)
	} else {
		valid, oneRow := csvindex.CheckFields(rawFields)
		if !oneRow {
			return fmt.Errorf("row %d: %w", fileRow+1, ErrRowChanged)
		}
		safe = valid
		if len(bytes.TrimSuffix(raw, []byte("\r"))) == 0 {
			shown = 0
		}
	}
	width := max(shown, overlay.Width(dataRow))
	if n := len(rawFields); width > shown && n > 0 {
		// The CR a row can end in isn't shown as part of its last cell (see
		// csvindex.File.Row), but would be with a new cell after it.
		cr, err := src.EncodeField("\r")
		if err != nil {
			return err
		}
		if len(raw)%len(cr) == 0 { // not cut inside a character of UTF-16
			raw = bytes.TrimSuffix(raw, cr)
			rawFields[n-1] = bytes.TrimSuffix(rawFields[n-1], cr)
		}
	}
	split := rawFields != nil && (len(rawFields) == shown || !src.Transcodes())
	// The delimiter is written only as a separator the row doesn't have:
	// a row of one cell given more, or a row written anew. Encoding it
	// otherwise would check a whole UTF-8 file for a non-ASCII delimiter
	// (see csvindex.File.EncodeField) for nothing.
	var delimiter []byte
	switch {
	case width == 1 || len(separators) > 0 && split:
	case safe:
		delimiter = []byte(string(src.Delimiter()))
	default:
		var err error
		if delimiter, err = encodedDelimiter(src); err != nil {
			return fmt.Errorf("the delimiter %w", err)
		}
	}
	if !split {
		if nothingToKeep := len(raw) == 0 || shown == 1 && overlay.Has(dataRow, 0); !nothingToKeep {
			return notKept(fileRow, width, dataRow, overlay)
		}
		return writeWhole(bw, src, fileRow, overlay.Apply(dataRow, make([]string, shown)), term, quoteAll, sb)
	}
	// Pieces of raw, so that a huge cell isn't copied again.
	var pieces [][]byte
	for col := range width {
		switch {
		case col == 0:
		case col-1 < len(separators):
			pieces = append(pieces, separators[col-1])
		default:
			pieces = append(pieces, newSeparator(separators, delimiter))
		}
		cell, edited := overlay.Get(dataRow, col)
		if !edited {
			if col < len(rawFields) {
				pieces = append(pieces, rawFields[col])
			}
			continue
		}
		quoted, err := serializeField(sb, src.ReadBack(cell), width, src.Delimiter(), needsQuotes(cell, fileRow, col, src.Delimiter(), quoteAll))
		if err != nil {
			return err
		}
		encoded, err := src.EncodeField(quoted)
		if err != nil {
			return &CellError{Row: fileRow, Col: col, Err: err}
		}
		pieces = append(pieces, encoded)
	}
	if safe {
		for _, piece := range append(pieces, term) {
			if _, err := bw.Write(piece); err != nil {
				return err
			}
		}
		return nil
	}
	row := bytes.Join(pieces, nil)
	// A kept cell's bytes can read differently next to new ones: a cell
	// ending in a lone Shift_JIS lead byte, followed by a new '|' (7C),
	// reads back as one character with it (83 7C is "ポ") and shifts every
	// column after it.
	if got, _ := src.RawFields(row); !keepsCells(got, rawFields, width, dataRow, overlay) {
		if col := len(rawFields) - 1; width > len(rawFields) && !overlay.Has(dataRow, col) &&
			joinsSeparator(src, rawFields[col], newSeparator(separators, delimiter)) {
			if csvindex.QuoteNeverClosed(rawFields[col]) {
				return &CellError{Row: fileRow, Col: col, Err: ErrQuoteNeverClosed}
			}
			return &CellError{Row: fileRow, Col: col, Err: &JoinsSeparatorError{Separator: string(src.Delimiter())}}
		}
		return notKept(fileRow, width, dataRow, overlay)
	}
	if _, err := bw.Write(row); err != nil {
		return err
	}
	_, err := bw.Write(term)
	return err
}

// ErrRowChanged is a row the user edited that another program has since
// written over with a line break outside quotes: it is two rows now, and
// the edit has no place in them.
var ErrRowChanged = errors.New("another program changed the row in the file")

// ErrQuoteNeverClosed is a cell the user didn't edit that opens a quote
// and never closes it, with a new cell to be written after it: the new
// cell would be read as part of it.
var ErrQuoteNeverClosed = errors.New("its quote is never closed: a cell after it would be read as part of it")

// JoinsSeparatorError is a cell the user didn't edit whose last byte
// reads back as one character with the new separator a save would put
// after it (a Shift_JIS lead byte 82 before '|', 7C), shifting every
// column after it. The save is refused, as vim refuses to write bytes its
// encoding can't keep, rather than changing the cell.
type JoinsSeparatorError struct {
	Separator string // the separator as the user knows it, e.g. "|"
}

func (e *JoinsSeparatorError) Error() string {
	return fmt.Sprintf("its last byte reads as one character with the new %q after it", e.Separator)
}

// encodedDelimiter is src's delimiter in its encoding, or an error if it
// has no code there, or no code of its own.
func encodedDelimiter(src RawSource) ([]byte, error) {
	d := string(src.Delimiter())
	encoded, err := src.EncodeField(d)
	if err == nil && src.ReadBack(d) != d {
		// Written as its look-alike, a new separator would read back as
		// that, not as the delimiter.
		err = fmt.Errorf("%q has no code of its own: it reads back as %q", d, src.ReadBack(d))
	}
	return encoded, err
}

// newSeparator is the bytes of a separator for a column a row didn't
// have: the same as the row's last separator, or the encoded delimiter in
// a row of one cell.
func newSeparator(separators [][]byte, delimiter []byte) []byte {
	if len(separators) > 0 {
		return separators[len(separators)-1]
	}
	return delimiter
}

// joinsSeparator reports whether cell, followed by sep, no longer reads
// as cell and an empty field after it.
func joinsSeparator(src RawSource, cell, sep []byte) bool {
	got, _ := src.RawFields(append(append([]byte(nil), cell...), sep...))
	return len(got) != 2 || !bytes.Equal(got[0], cell)
}

// notKept is the save of fileRow failing because the original bytes of
// what the user didn't edit can't be kept: a *CellError naming the first
// column dataRow doesn't edit, or, if the user edited every cell, an
// error naming the row, whose separators are what can't be kept.
func notKept(fileRow, width, dataRow int, overlay *Overlay) error {
	for col := range width {
		if !overlay.Has(dataRow, col) {
			return &CellError{Row: fileRow, Col: col, Err: ErrBytesNotKept}
		}
	}
	return fmt.Errorf("row %d: %w", fileRow+1, ErrBytesNotKept)
}

// keepsCells reports whether got, a spliced row split again, has width
// fields and every cell not edited in overlay's dataRow as want has it.
func keepsCells(got, want [][]byte, width, dataRow int, overlay *Overlay) bool {
	if len(got) != width {
		return false
	}
	for col := range width {
		if overlay.Has(dataRow, col) {
			continue
		}
		var w []byte
		if col < len(want) {
			w = want[col]
		}
		if !bytes.Equal(got[col], w) {
			return false
		}
	}
	return true
}

// checkEncodable is a *CellError naming the first of fileRow's fields
// that check selects and EncodeField refuses, or nil.
func checkEncodable(src RawSource, fileRow int, fields []string, check func(col int) bool) error {
	for col, cell := range fields {
		if !check(col) {
			continue
		}
		if _, err := src.EncodeField(cell); err != nil {
			return &CellError{Row: fileRow, Col: col, Err: err}
		}
	}
	return nil
}

// writeWhole writes fields as one re-serialized record in the source's
// encoding, and term: how an edited row is written when it has no
// original bytes to keep. A cell EncodeField can't encode fails the save
// with a *CellError naming it.
func writeWhole(bw *bufio.Writer, src RawSource, fileRow int, fields []string, term []byte, quoteAll bool, sb *strings.Builder) error {
	if err := checkEncodable(src, fileRow, fields, func(int) bool { return true }); err != nil {
		return err
	}
	quoted := make([]string, len(fields))
	for i, f := range fields {
		var err error
		if quoted[i], err = serializeField(sb, src.ReadBack(f), len(fields), src.Delimiter(), needsQuotes(f, fileRow, i, src.Delimiter(), quoteAll)); err != nil {
			return err
		}
	}
	encoded, err := src.EncodeField(strings.Join(quoted, string(src.Delimiter())))
	if err != nil {
		return err
	}
	if _, err := bw.Write(encoded); err != nil {
		return err
	}
	_, err = bw.Write(term)
	return err
}

// serializeRecord renders one CSV record with encoding/csv (so an edited
// field is quoted exactly as the rest of the codebase quotes, and a
// delimiter it can't write is refused) into sb, minus the trailing record
// terminator csv.Writer appends; a record of one empty field comes out as
// `""`. WriteCSV re-attaches the row's own original terminator instead,
// so an edited row keeps the file's LF-vs-CRLF convention rather than
// being forced to LF. Stripping a single trailing "\n" is safe:
// csv.Writer's record terminator is always the very last byte, and any
// "\n" inside a quoted field sits before the field's closing quote, not at
// the record's end.
func serializeRecord(sb *strings.Builder, fields []string, delimiter rune) (string, error) {
	sb.Reset()
	cw := csv.NewWriter(sb)
	cw.Comma = delimiter
	if err := cw.Write(fields); err != nil {
		return "", err
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return "", err
	}
	if len(fields) == 1 && fields[0] == "" {
		// encoding/csv writes one empty field as an empty line, which its
		// Reader skips; with the terminator cut off, the last row of a
		// file with no line ending would be no bytes at all. Python's
		// and Rust's csv quote it.
		return `""`, nil
	}
	return strings.TrimSuffix(sb.String(), "\n"), nil
}

// serializeField renders cell, one field of a record of fieldCount
// fields, quoted as serializeRecord quotes it there: alone, an empty cell
// is `""`; in a wider record a second, empty field stands in for the
// rest, so an empty cell stays unquoted, and the delimiter it leaves
// after cell is cut off. quote quotes a cell encoding/csv wouldn't (see
// needsQuotes).
func serializeField(sb *strings.Builder, cell string, fieldCount int, delimiter rune, quote bool) (string, error) {
	quoted, err := serializeCell(sb, cell, fieldCount, delimiter)
	if err == nil && quote && !strings.HasPrefix(quoted, `"`) {
		quoted = `"` + quoted + `"` // without a quote in it, or it would have them
	}
	return quoted, err
}

// needsQuotes reports whether cell, to be written at fileRow and col, would
// read as something else without quotes around it that encoding/csv doesn't
// put there: as the file's byte order mark, which a U+FEFF at its very
// start is taken for (PapaParse quotes one too), or, with quoteAll, as
// cells separated by another delimiter.
func needsQuotes(cell string, fileRow, col int, delimiter rune, quoteAll bool) bool {
	return fileRow == 0 && col == 0 && strings.HasPrefix(cell, "\ufeff") ||
		quoteAll && mayReadAsDelimiter(cell, delimiter)
}

func serializeCell(sb *strings.Builder, cell string, fieldCount int, delimiter rune) (string, error) {
	if fieldCount == 1 {
		return serializeRecord(sb, []string{cell}, delimiter)
	}
	quoted, err := serializeRecord(sb, []string{cell, ""}, delimiter)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(quoted, string(delimiter)), nil
}
