package csvindex

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"sync"
)

// ErrMalformed is a row that isn't valid CSV: a quote inside a field that
// doesn't start with one, something after a field's closing quote, or a
// quote never closed. Row returns it along with the row's fields as they
// are shown: split where a quote opens only at the start of a field, as
// the index splits records, a quoted field decoded and any other field
// as its bytes — so that a save can keep every byte the user didn't edit.
// The error is a *MalformedError, which names the malformed fields.
var ErrMalformed = errors.New("quotes out of place")

// MalformedError is ErrMalformed for one row. Cols are the indexes of its
// fields that aren't valid CSV, in increasing order: a save writes an
// edited field as valid CSV, so the row is valid once each of them is
// edited.
type MalformedError struct {
	Cols []int
	err  error
}

func (e *MalformedError) Error() string        { return ErrMalformed.Error() + ": " + e.err.Error() }
func (e *MalformedError) Unwrap() error        { return e.err }
func (e *MalformedError) Is(target error) bool { return target == ErrMalformed }

// fieldsReaderPool recycles the bytes.Reader + bufio.Reader pair behind
// Fields' csv.Reader. csv.NewReader unconditionally buffers its input, so
// a naive reader-per-call costs a fresh 4KB bufio buffer for every row —
// and Fields is called row-by-row across whole files (WriteCSV, search
// confirmation, the filter/sum workers), from multiple worker goroutines
// at once, which is why this is a Pool rather than a per-File field.
//
// Only the buffering layer is pooled; the csv.Reader itself is rebuilt
// per call. Reusing it would carry its internal line counter across
// calls, silently shifting the line numbers in *csv.ParseError — which
// reach users verbatim through the save-failure message. Rebuilding is
// nearly free: bufio.NewReader (inside csv.NewReader) returns an existing
// *bufio.Reader of sufficient size as-is instead of wrapping it again, so
// the pooled buffer is what the csv.Reader ends up reading through.
var fieldsReaderPool = sync.Pool{
	New: func() any {
		br := new(bytes.Reader)
		return &fieldsReader{br: br, bufr: bufio.NewReaderSize(br, 4096)}
	},
}

type fieldsReader struct {
	br   *bytes.Reader
	bufr *bufio.Reader
}

// Fields decodes the fields of a single CSV record given its byte span
// within data, split on delimiter (',' unless overridden by -d or
// DetectDelimiter). It re-parses only the bytes for that one record (a
// cheap, allocation-light operation against an mmap'd slice), never the
// whole file, so random access to any row stays O(row size) regardless of
// file size.
func Fields(data []byte, row Row, delimiter rune) ([]string, error) {
	return fieldsOf(rowSpan(data, row, delimiterBytes(delimiter)), delimiter)
}

// fieldsOf is Fields of a record's bytes, span: what encoding/csv decodes,
// or for a record it refuses, shownFields and ErrMalformed. encoding/csv
// gets span with its last CR, which it drops itself: given
// withoutLastCR(span), it would drop another one.
func fieldsOf(span []byte, delimiter rune) ([]string, error) {
	shown := withoutLastCR(span)
	if len(shown) == 0 {
		return []string{}, nil
	}

	fr := fieldsReaderPool.Get().(*fieldsReader)
	fr.br.Reset(span)
	fr.bufr.Reset(fr.br)
	r := csv.NewReader(fr.bufr)
	r.Comma = delimiter
	r.FieldsPerRecord = -1
	record, err := r.Read()
	fieldsReaderPool.Put(fr)
	if parseErr := (*csv.ParseError)(nil); errors.As(err, &parseErr) {
		fields, cols := shownFields(shown, delimiter)
		return fields, &MalformedError{Cols: cols, err: err}
	}
	return record, err
}

// fieldStartsOf is fieldsOf with each field cut to its first limit bytes,
// for the grid, which draws only the start of a cell. As less reads a
// chopped line, it copies only what is drawn; the rest of a field is only
// looked through, for where the next one starts and whether it is valid
// CSV.
func fieldStartsOf(span []byte, delimiter rune, limit int) ([]string, error) {
	span = withoutLastCR(span)
	if len(span) == 0 {
		return []string{}, nil
	}
	// A delimiter encoding/csv refuses ('"') is refused here as well.
	if _, err := fieldsOf([]byte("a"), delimiter); err != nil {
		return nil, err
	}

	var buf []byte
	var ends, malformed []int
	recordFields(span, delimiterBytes(delimiter), func(field []byte, quoted bool) bool {
		if quoted {
			buf = append(buf, quotedFieldStart(field, limit)...)
		} else {
			if bytes.IndexByte(field, '"') >= 0 {
				malformed = append(malformed, len(ends))
			}
			buf = append(buf, field[:min(limit, len(field))]...)
		}
		ends = append(ends, len(buf))
		return true
	})

	// One string shared by the fields, as encoding/csv makes them.
	all := string(buf)
	fields := make([]string, len(ends))
	start := 0
	for i, end := range ends {
		fields[i] = all[start:end]
		start = end
	}
	if malformed != nil {
		return fields, &MalformedError{Cols: malformed, err: csv.ErrQuote}
	}
	return fields, nil
}

// cellOf is the whole value of field col of fieldStartsOf(span), "" if
// span has fewer fields.
func cellOf(span []byte, col int, delimiter rune) (value string) {
	return decodedCellOf(span, col, delimiter, decodeQuotedFieldBytes)
}

// cellAsWrittenOf is cellOf with a CRLF left as it is.
func cellAsWrittenOf(span []byte, col int, delimiter rune) (value string) {
	return decodedCellOf(span, col, delimiter, func(raw []byte) []byte {
		return replacePairs(raw[1:len(raw)-1], `""`, '"')
	})
}

func decodedCellOf(span []byte, col int, delimiter rune, unquote func(raw []byte) []byte) (value string) {
	span = withoutLastCR(span)
	if col < 0 || len(span) == 0 {
		return ""
	}
	n := 0
	recordFields(span, delimiterBytes(delimiter), func(field []byte, quoted bool) bool {
		if n < col {
			n++
			return true
		}
		if quoted {
			field = unquote(field)
		}
		value = string(field)
		return false
	})
	return value
}

// recordFields calls yield with the bytes of each field of span, not
// empty and without its last CR, and whether it is one quoted section (see
// fieldEnd), until yield returns false.
//
// A record as indexed has no line break outside a quoted section. One is
// there once another program has moved the file's rows by writing over
// it: the record ends at it, as encoding/csv ends it, so that a cell
// doesn't run into the next row.
func recordFields(span, delimiter []byte, yield func(field []byte, quoted bool) bool) {
	for i := 0; ; {
		end, quoted := fieldEnd(span, i, delimiter)
		field := span[i:end]
		last := end >= len(span)
		if !quoted {
			from := 0 // the end of the quoted section the field starts with
			if len(field) > 0 && field[0] == '"' {
				if from = closingQuote(field, 0) + 1; from == 0 {
					from = len(field) // never closed
				}
			}
			if n := bytes.IndexByte(field[from:], '\n'); n >= 0 {
				field, last = withoutLastCR(field[:from+n]), true
				quoted = from > 0 && len(field) == from
			}
		}
		if !yield(field, quoted) || last {
			return
		}
		i = end + len(delimiter)
	}
}

// withoutLastCR is span, a record's bytes, without the CR it ends in, if
// any: the last row of a file with no final LF, or a row ending in CR CR
// LF. encoding/csv drops that one CR, so no cell shows it, and
// everything else that reads a row's fields must not see it either.
func withoutLastCR(span []byte) []byte {
	if n := len(span); n > 0 && span[n-1] == '\r' {
		return span[:n-1]
	}
	return span
}

// shownFields is the fields of span, a record that isn't valid CSV, as
// they are shown, and the indexes of the malformed ones: split as
// File.RawFields splits a UTF-8 record, a field that is one quoted
// section decoded as encoding/csv decodes it, any other field as its
// bytes. A field with no quote is valid; one with a quote is valid only
// as one quoted section.
func shownFields(span []byte, delimiter rune) (fields []string, malformed []int) {
	raw, _ := splitUTF8Fields(span, delimiterBytes(delimiter))
	fields = make([]string, len(raw))
	for i, field := range raw {
		switch {
		case len(field) > 0 && field[0] == '"' && closingQuote(field, 0) == len(field)-1:
			field = decodeQuotedFieldBytes(field)
		case bytes.IndexByte(field, '"') >= 0:
			malformed = append(malformed, i)
		}
		fields[i] = string(field)
	}
	return fields, malformed
}

// splitFields splits raw, a record, into its fields' bytes, quotes
// included, and the separators between them: a separator is any of
// delimiters outside a quoted section, and a quoted section opens only
// where a field starts. step(i) is the length of the character at raw[i];
// a delimiter is looked for only where a character starts.
func splitFields(raw []byte, delimiters [][]byte, step func(int) int) (fields, separators [][]byte) {
	start, inQuote := 0, false
	for i := 0; i < len(raw); {
		switch c := raw[i]; {
		case inQuote && c == '"' && i+1 < len(raw) && raw[i+1] == '"':
			i += 2
			continue
		case c == '"' && (inQuote || i == start):
			inQuote = !inQuote
		case !inQuote:
			if n := delimiterAt(raw[i:], delimiters); n > 0 {
				fields = append(fields, raw[start:i])
				separators = append(separators, raw[i:i+n])
				start = i + n
				i = start
				continue
			}
		}
		i += step(i)
	}
	return append(fields, raw[start:]), separators
}

// splitUTF8Fields is splitFields of a UTF-8 record. It looks for the next
// quote or delimiter with fieldEnd rather than a byte at a time, which
// for a cell of hundreds of MB took seconds.
func splitUTF8Fields(raw, delimiter []byte) (fields, separators [][]byte) {
	for i := 0; ; {
		end, _ := fieldEnd(raw, i, delimiter)
		fields = append(fields, raw[i:end])
		if end == len(raw) {
			return fields, separators
		}
		i = end + len(delimiter)
		separators = append(separators, raw[end:i])
	}
}

// Field decodes only column col of row, without allocating or decoding
// any of its other columns. It exists because Fields decodes every column
// of every row just to look at one of them: extracting a sort key from a
// wide, multi-million-row file this way makes the key extraction pass, not
// the sort itself, the dominant cost by far. Field walks the same RFC 4180
// quoting rules Fields (via encoding/csv) does — a field starting with a
// quote runs to its matching closing quote, a doubled quote ("") inside
// meaning a literal quote, everything else (commas, newlines) literal —
// but every field except col is skipped by index arithmetic alone, with no
// allocation.
//
// A row encoding/csv refuses gets the value the grid shows (see
// ErrMalformed): a field that is one quoted section decoded, any other
// field as its bytes, so sorting and searching see the cell as shown.
//
// ok is false if row has fewer than col+1 fields.
func Field(data []byte, row Row, col int, delimiter rune) (value string, ok bool) {
	b, ok := FieldBytes(data, row, col, delimiter)
	if !ok {
		return "", false
	}
	return string(b), true
}

// FieldBytes is Field's zero-copy sibling: same column lookup, same
// leniency, but an unquoted field (the common case) comes back as a
// direct sub-slice of data instead of a fresh string() copy, and a quoted
// field with no escaped quote inside comes back as a sub-slice of its
// quotes' interior for the same reason — only a quoted field containing a
// doubled quote ("") pays for an allocation, to unescape it.
//
// The returned slice aliases data. Callers that need it to outlive data
// changing underneath them (e.g. across a growing mmap, or past a
// mutation) must copy it themselves; callers that only compare, search,
// or hash it before data could change (the intended use — a search or
// filter scan testing each field against a pattern) can use it as-is.
func FieldBytes(data []byte, row Row, col int, delimiter rune) (value []byte, ok bool) {
	d := delimiterBytes(delimiter)
	return fieldBytesOf(rowSpan(data, row, d), col, d)
}

// fieldBytesOf is FieldBytes of a record's bytes, span, with delimiter
// as its bytes in span's encoding (delimiterBytes).
func fieldBytesOf(span []byte, col int, delimiter []byte) (value []byte, ok bool) {
	span = withoutLastCR(span)
	if col < 0 || len(span) == 0 {
		return nil, false
	}

	i := 0
	for field := 0; ; field++ {
		end, quoted := fieldEnd(span, i, delimiter)
		if field == col {
			if quoted {
				return decodeQuotedFieldBytes(span[i:end]), true
			}
			return span[i:end], true
		}
		if end >= len(span) {
			return nil, false
		}
		i = end + len(delimiter)
	}
}

// FieldsFunc calls yield with the zero-copy bytes of every field of row,
// in column order, stopping early if yield returns false. It exists for a
// search or filter scan that wants to test each field against a pattern
// without Fields' cost: Fields decodes every column into a fresh []string
// (encoding/csv.Reader's own buffering plus one allocation per field)
// even when the scan only needs to know whether any field matches and
// stops at the first hit. FieldsFunc walks the same lenient, RFC-4180-ish
// rules Field/FieldBytes do (see Field's doc), materializing a
// field's bytes (an allocation, only for a quoted field with an escaped
// quote inside) exactly once per field actually visited, and none past
// wherever yield returns false.
//
// Like FieldBytes, each value given to yield aliases data and is only
// valid until yield returns.
func FieldsFunc(data []byte, row Row, delimiter rune, yield func(col int, value []byte) bool) {
	d := delimiterBytes(delimiter)
	fieldsFuncOf(rowSpan(data, row, d), d, yield)
}

// fieldsFuncOf is FieldsFunc of a record's bytes, span, with delimiter
// as its bytes in span's encoding (delimiterBytes).
func fieldsFuncOf(span []byte, delimiter []byte, yield func(col int, value []byte) bool) {
	span = withoutLastCR(span)
	if len(span) == 0 {
		return
	}

	i := 0
	for col := 0; ; col++ {
		end, quoted := fieldEnd(span, i, delimiter)
		value := span[i:end]
		if quoted {
			value = decodeQuotedFieldBytes(value)
		}
		if !yield(col, value) {
			return
		}
		if end >= len(span) {
			return
		}
		i = end + len(delimiter)
	}
}

// fieldEnd returns the index into span of the delimiter ending the field
// starting at i, or len(span) if it's the record's last field, and
// whether the field is one quoted section: a quote at i, its closing
// quote (a doubled quote "" inside is a quote, not the end), and the
// delimiter or the record's end right after it. A field with a quote
// never closed, or with text after its closing quote, isn't, and ends at
// the next delimiter after its closing quote, if it has one.
//
// delimiter is the character's whole encoding (delimiterBytes), so one of
// more than one byte ("、" is E3 80 81) splits a record where
// encoding/csv, and so the grid, splits it: encoding/csv looks for a
// delimiter it accepts with bytes.IndexRune, which matches those same
// bytes.
func fieldEnd(span []byte, i int, delimiter []byte) (end int, quoted bool) {
	from := i
	if i < len(span) && span[i] == '"' {
		closing := closingQuote(span, i)
		if closing < 0 {
			return len(span), false
		}
		from = closing + 1
		if from == len(span) || bytes.HasPrefix(span[from:], delimiter) {
			return from, true
		}
	}
	// A one-byte delimiter (the common case) is looked for with IndexByte
	// directly: a sort or search comes here for every field of every row,
	// and going through bytes.Index made a lookup in a wide row of short
	// fields a few percent slower.
	var j int
	if len(delimiter) == 1 {
		j = bytes.IndexByte(span[from:], delimiter[0])
	} else {
		j = bytes.Index(span[from:], delimiter)
	}
	if j >= 0 {
		return from + j, false
	}
	return len(span), false
}

// QuoteNeverClosed reports whether field, a field's bytes as
// File.RawFields gives them, opens a quote and never closes it.
func QuoteNeverClosed(field []byte) bool {
	return len(field) > 0 && field[0] == '"' && closingQuote(field, 0) < 0
}

// CheckFields reports whether fields, those of a UTF-8 record as
// File.RawFields gives them, are valid CSV, and whether they are of one
// record: a line break outside a quoted section ends a record, so there
// is one only once another program has written over the file.
func CheckFields(fields [][]byte) (valid, oneRecord bool) {
	valid = true
	for i, field := range fields {
		if i == len(fields)-1 {
			field = withoutLastCR(field)
		}
		from := 0 // the end of the quoted section the field starts with
		if len(field) > 0 && field[0] == '"' {
			if from = closingQuote(field, 0) + 1; from == 0 {
				valid = false // never closed: the rest is quoted
				continue
			}
		}
		rest := field[from:]
		if bytes.IndexByte(rest, '\n') >= 0 {
			return false, false
		}
		if from > 0 && len(rest) > 0 || bytes.IndexByte(rest, '"') >= 0 {
			valid = false
		}
	}
	return valid, true
}

// closingQuote returns the index into span of the quote closing the
// quoted section that opens at i (span[i] == '"'), a doubled quote ("")
// inside being a quote, not its end; -1 if it is never closed.
func closingQuote(span []byte, i int) int {
	for j := i + 1; j < len(span); j++ {
		k := bytes.IndexByte(span[j:], '"')
		if k < 0 {
			return -1
		}
		j += k
		if j+1 < len(span) && span[j+1] == '"' {
			j++
			continue
		}
		return j
	}
	return -1
}

// decodeQuotedFieldBytes unwraps a quoted field's surrounding quotes and
// unescapes any doubled quotes within, and turns a CRLF into LF, as
// encoding/csv does inside quotes too, so the field reads as the grid
// shows it. raw must be one quoted section, its opening and closing
// quote included, as fieldEnd reports it.
//
// The common case (no escaped quote or CR inside) returns a sub-slice of
// raw itself rather than a copy: only those force an allocation.
func decodeQuotedFieldBytes(raw []byte) []byte {
	return unescape(raw[1 : len(raw)-1])
}

// unescape is decodeQuotedFieldBytes of what is between the quotes.
func unescape(inner []byte) []byte {
	return replacePairs(replacePairs(inner, `""`, '"'), "\r\n", '\n')
}

// replacePairs is s with each pair of bytes made into the one byte with:
// s itself if it has none. Unlike bytes.ReplaceAll, which counts the pairs
// and then looks for that many, it goes through s once: s can be a mapped
// file that another program is writing over, and a pair gone after it was
// counted made ReplaceAll panic.
func replacePairs(s []byte, pair string, with byte) []byte {
	i := bytes.Index(s, []byte(pair))
	if i < 0 {
		return s
	}
	out := make([]byte, 0, len(s))
	for ; i >= 0; i = bytes.Index(s, []byte(pair)) {
		out = append(append(out, s[:i]...), with)
		s = s[i+len(pair):]
	}
	return append(out, s...)
}

// quotedFieldStart is the first limit bytes of decodeQuotedFieldBytes(raw).
// Decoding turns two bytes into one at most (a doubled quote, a CRLF), so
// twice limit bytes are enough; one of a pair cut in two there is past the
// limit.
func quotedFieldStart(raw []byte, limit int) []byte {
	inner := raw[1 : len(raw)-1]
	start := unescape(inner[:min(2*limit, len(inner))])
	return start[:min(limit, len(start))]
}
