// Package fileset presents several CSV files given on the command line as
// the sheets of one session, so the viewer's xlsx sheet navigation (gt/gT,
// :n/:p, the tab strip, H's list) moves between them unchanged.
//
// Only the first file is opened up front. The rest are opened the first
// time they are asked for: every csvindex.File indexes itself in the
// background, so opening a long argument list eagerly would run that many
// indexers at once for files the reader may never look at.
package fileset

import (
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// errClosed is what Sheet reports for a file asked for after Close.
var errClosed = errors.New("file set closed")

type state int

const (
	notStarted state = iota
	opening
	done
)

// Set is a fixed list of CSV files, each opened at most once.
type Set struct {
	paths    []string
	opts     csvindex.Options
	noHeader func(*csvindex.File) bool

	mu       sync.Mutex
	state    []state
	files    []*csvindex.File
	errs     []error
	noHeads  []bool
	closed   bool
	inFlight sync.WaitGroup
}

// Open opens paths[0] right away and returns its error, if any, so a
// command line whose first file is unusable fails before the viewer
// starts. noHeader decides, for each file once it is open, whether its
// row 0 is data rather than a header; it is called with that file only.
func Open(paths []string, opts csvindex.Options, noHeader func(*csvindex.File) bool) (*Set, error) {
	s := &Set{
		paths:    paths,
		opts:     opts,
		noHeader: noHeader,
		state:    make([]state, len(paths)),
		files:    make([]*csvindex.File, len(paths)),
		errs:     make([]error, len(paths)),
		noHeads:  make([]bool, len(paths)),
	}
	file, noHead, err := s.open(0)
	if err != nil {
		return nil, err
	}
	s.state[0], s.files[0], s.noHeads[0] = done, file, noHead
	return s, nil
}

func (s *Set) open(i int) (*csvindex.File, bool, error) {
	file, err := csvindex.Open(s.paths[i], s.opts)
	if err != nil {
		return nil, false, err
	}
	return file, s.noHeader(file), nil
}

// Sheet returns file i without blocking. The first call for a file starts
// opening it in the background and reports ready=false; once opened (or
// failed) it reports ready=true with the file or the error.
func (s *Set) Sheet(i int) (file *csvindex.File, ready bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.state[i] {
	case done:
		return s.files[i], true, s.errs[i]
	case opening:
		return nil, false, nil
	}
	if s.closed {
		return nil, true, errClosed
	}
	s.state[i] = opening
	s.inFlight.Add(1)
	go func() {
		defer s.inFlight.Done()
		file, noHead, err := s.open(i)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.state[i], s.files[i], s.noHeads[i], s.errs[i] = done, file, noHead, err
	}()
	return nil, false, nil
}

// Asked reports whether Sheet was ever asked for file i: it is open, or on
// its way.
func (s *Set) Asked(i int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[i] != notStarted
}

// Reopen opens file i again, as it is now, and puts it in place of the
// one open, which it closes; on an error the open one stays. Its header
// is detected again, unless noHeader was fixed by -header. File i must
// have been reported ready by Sheet.
func (s *Set) Reopen(i int) (*csvindex.File, error) {
	file, noHead, err := s.open(i)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	old := s.files[i]
	s.files[i], s.noHeads[i], s.errs[i] = file, noHead, nil
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return file, nil
}

// Detach detaches every file open now that is of (see
// csvindex.File.Detach).
func (s *Set) Detach(of os.FileInfo) error {
	s.mu.Lock()
	files := slices.Clone(s.files)
	s.mu.Unlock()
	for _, f := range files {
		if f == nil {
			continue
		}
		if err := f.Detach(of); err != nil {
			return err
		}
	}
	return nil
}

// Visible is always true: unlike an xlsx sheet, no file on the command
// line is hidden from gt/gT.
func (s *Set) Visible(int) bool { return true }

// Names returns the paths as given on the command line, used as tab names.
func (s *Set) Names() []string { return s.paths }

// Path returns file i's path, where its edits are saved.
func (s *Set) Path(i int) string { return s.paths[i] }

// NoHeader reports whether file i's row 0 is data. Only meaningful once
// Sheet(i) has reported the file ready.
func (s *Set) NoHeader(i int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noHeads[i]
}

// Close waits for any open still in flight, then closes every file that
// was opened. Later Sheet calls report an error instead of opening more.
func (s *Set) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.inFlight.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	var firstErr error
	for _, f := range s.files {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
