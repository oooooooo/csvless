package csvindex

import "io"

// rowPiece is how much of a row RowWriter copies at a time.
const rowPiece = 1 << 20

// RowWriter returns a function that writes row i to w as RawRow gives it,
// its line ending included, for a save, which reads the rows in order. ok
// is false for a row that can't be read. It copies a piece of a long row
// at a time, as less writes its log, not all of a row of hundreds of MB;
// the pieces before a failure are written. One function is not to be
// called from two goroutines at once.
//
// f.mu is held for each copy, not for the write: Detach and Close may come
// between two pieces, so nothing of the mapping is kept from one to the
// next.
func (f *File) RowWriter() func(w io.Writer, i int) (ok bool, err error) {
	if f.Transcodes() {
		rows := f.RawRows()
		return func(w io.Writer, i int) (bool, error) {
			raw, terminator, ok := rows(i)
			if !ok {
				return false, nil
			}
			if _, err := w.Write(raw); err != nil {
				return true, err
			}
			_, err := w.Write(terminator)
			return true, err
		}
	}
	var buf []byte
	return func(w io.Writer, i int) (bool, error) {
		for p := (piece{row: i}); !p.last; {
			if buf, p = f.copyPiece(buf[:0], p); !p.ok {
				return false, nil
			}
			if _, err := w.Write(buf); err != nil {
				return true, err
			}
		}
		return true, nil
	}
}

// piece is a row being copied: copied up to from, of the bytes up to end.
type piece struct {
	row       int
	from, end int64
	ok, last  bool // ok once found, and as long as it can be read
}

// copyPiece appends the next piece of p's row to buf.
func (f *File) copyPiece(buf []byte, p piece) (_ []byte, next piece) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	failed := piece{}
	if f.closed || p.row < 0 || p.row >= f.rows.len() {
		return buf, failed
	}
	defer endGuard(f, guard(), &next, failed)
	if !p.ok {
		var err error
		if p.from, p.end, err = f.place(p.row); err != nil {
			return buf, failed
		}
		p.ok = true
	}
	// The byte after the row, read for its terminator, must be there too.
	rowEnd := min(p.end+1, int64(len(f.content)))
	if !f.readable(rowEnd) {
		return buf, failed
	}
	to := min(p.from+rowPiece, p.end)
	buf = append(buf, f.content[p.from:to]...)
	p.from, p.last = to, to == p.end
	if p.last {
		switch {
		case p.end >= int64(len(f.content)):
		case f.content[p.end] == '\r':
			buf = append(buf, crlf...)
		default: // '\n'
			buf = append(buf, lf...)
		}
		f.findCut(p.end)
	} else {
		f.findCut(to - 1)
	}
	// Looked for after the copy: a save must not write the zeros of a cut
	// made during it.
	if !f.readable(rowEnd) || p.last && !f.endsRow(p.end) {
		return buf, failed
	}
	return buf, p
}
