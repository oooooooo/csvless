package csvindex

import "bytes"

// edgeBytes is how much of each end of the file Open keeps a copy of, to
// tell whether another program has written other rows over it since.
const edgeBytes = 16 << 10

// edges are copies of the first and last bytes of a file as it was opened.
type edges struct{ first, last []byte }

func edgesOf(data []byte) edges {
	n := min(len(data), edgeBytes)
	return edges{bytes.Clone(data[:n]), bytes.Clone(data[len(data)-n:])}
}

// Moved reports whether another program has written over the file in place
// since Open, by its first and last bytes: anything put in or taken out
// moves the last ones. f then reads pieces of the rows there are now, and is
// marked as for ErrMoved. A save asks before and after it reads the rows,
// and looks at their line endings as well (see endsRow). Rows added at the
// end change none of these bytes. What isn't found is values changed in the
// middle of a large file with every line ending where it was: those are read,
// on the screen and by a save, as they are now.
func (f *File) Moved() (moved bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed || f.data == nil || f.edges.first == nil || f.Transcodes() {
		return false
	}
	defer endGuard(f, guard(), &moved, true)
	if !bytes.Equal(f.data[:len(f.edges.first)], f.edges.first) ||
		!bytes.Equal(f.data[len(f.data)-len(f.edges.last):], f.edges.last) {
		f.findCutBefore(int64(len(f.content)))
		f.markMoved()
		return true
	}
	return false
}

// endsRow reports whether the line ending the index found after a row that
// ends at end is there, and marks f moved if it isn't. Callers hold f.mu,
// and call it under guard.
func (f *File) endsRow(end int64) bool {
	n := int64(len(f.content))
	if end >= n || f.content[end] == '\n' || f.content[end] == '\r' && end+1 < n && f.content[end+1] == '\n' {
		return true
	}
	f.markMoved()
	return false
}
