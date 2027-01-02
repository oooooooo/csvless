package tui

import (
	"errors"
	"fmt"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
	"github.com/oooooooo/csvless/internal/keymap"
	"github.com/oooooooo/csvless/internal/layout"
)

// cutShortMsg says a file the model watches was found cut short by
// another program (see csvindex.File.CutShort). Which file doesn't
// matter: noticeCut looks at the one on screen.
type cutShortMsg struct{}

// waitCutShort waits for a file the model watches (see watchCut) to be
// found cut short. Init starts it, and the cutShortMsg it returns starts
// it again; it is never batched with another command, which tests run
// one at a time.
func (m *Model) waitCutShort() tea.Cmd {
	cuts := m.cuts
	return func() tea.Msg {
		<-cuts
		return cutShortMsg{}
	}
}

// watchCut forwards f's cut, once it is found, to m.cuts, once per file:
// a goroutine waits on each file the model has shown, so a file cut short
// while another is on screen still wakes the model. A file with nothing
// to reopen (piped input, an xlsx sheet) is not watched.
func (m *Model) watchCut(f *csvindex.File) {
	cut := f.CutShort()
	if cut == nil || m.cutWatched[f] {
		return
	}
	m.cutWatched[f] = true
	cuts := m.cuts
	go func() {
		<-cut
		select {
		case cuts <- struct{}{}:
		default: // one waiting is enough: noticeCut looks at the file on screen
		}
	}()
}

// isCut reports whether f was found cut short, or written over so that
// some of its rows can't be found (see csvindex.ErrMoved): the user is
// asked and told of both the same way.
func isCut(f *csvindex.File) bool {
	select {
	case <-f.CutShort():
		return true
	default:
		return false
	}
}

// noticeCut asks whether to reopen the file on screen once it is found cut
// short, unless that was answered already, or once nothing else holds the
// keys: an open prompt, $EDITOR, the tab strip. Update and handleKey call
// it after every message, so a question that waited is asked as soon as
// it can be, and a file is watched from when it is first shown. A
// question left open when another file lands on screen (a "gt" that was
// still opening it) goes: its "y" would reopen that file instead; it is
// asked again on the way back.
func (m *Model) noticeCut() {
	f := m.file
	m.watchCut(f)
	asked := isCut(f) && !m.cutAnswered[f]
	switch {
	case m.mode == modeConfirmReopen && !asked:
		m.mode = modeNormal
	case asked && !m.quitBlocked():
		m.mode = modeConfirmReopen
	}
}

// reopenQuestion is the footer's question about the file on screen, cut
// short, laid out as the save questions are (see questionFooter): the
// path is shortened, never the keys.
func (m *Model) reopenQuestion() string {
	keys := "y: reopen, n: keep this view, q: quit"
	short := "y: reopen, n: keep, q: quit"
	if n := m.overlay.Changes(m.saved[m.sheetIndex]); n > 0 {
		keys = fmt.Sprintf("y: reopen (drops %d unsaved edit(s)), n: keep this view, q: quit", n)
		short = fmt.Sprintf("y: reopen, dropping %d edit(s), n: keep, q: quit", n)
	}
	shown := layout.Inert(m.filename)
	file := layout.Inert(filepath.Base(m.filename))
	reason := "cut short by another program"
	if errors.Is(m.file.LostRows(), csvindex.ErrMoved) {
		reason = "changed by another program"
	}
	return questionFooter(reason, shown, file, keys, short, m.width, m.footerLines())
}

// handleConfirmReopenKey answers reopenQuestion: "y" reopens the file,
// "n" (or esc) keeps the view, and "q" quits as "q" does, asking about
// unsaved edits first. Other keys leave the question open: an answer
// typed by mistake can't be taken back.
func (m *Model) handleConfirmReopenKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		return m, m.reopen()
	case "n", "N", "esc":
		m.cutAnswered[m.file] = true
		m.mode = modeNormal
	case "q", "Q":
		m.cutAnswered[m.file] = true
		m.mode = modeNormal
		return m, m.dispatchAction(keymap.Quit, "")
	}
	return m, nil
}

// OnReopen has noHeader decide again, for the one file New was given once
// it is reopened, whether its row 0 is data rather than a header: the file
// may hold something else by then. Several files are asked for theirs (see
// fileset.Set.Reopen).
func (m *Model) OnReopen(noHeader func(*csvindex.File) bool) { m.noHeader = noHeader }

// reopen opens the file on screen again, as it is now, in a fresh view,
// dropping its unsaved edits, as vim's :e! does. A save still running
// waits: it would land over what the reopened file shows. If the file
// can't be opened, the view and the edits stay.
func (m *Model) reopen() tea.Cmd {
	if m.savesPending() > 0 {
		m.setStatus(statusNeutral, "saving; answer again when done")
		return nil
	}
	old, owner := m.file, m.sheetIndex
	var file *csvindex.File
	var err error
	if m.files != nil {
		file, err = m.files.Reopen(owner)
	} else {
		file, err = old.Reopen()
	}
	m.mode = modeNormal
	if err != nil {
		m.cutAnswered[old] = true
		m.setStatus(statusError, "reopen failed: %v", err)
		return nil
	}
	if m.files == nil {
		_ = old.Close()
	}
	m.installFile(owner, file)
	if m.files == nil && m.noHeader != nil {
		m.headerRows = 1
		if m.noHeader(file) {
			m.headerRows = 0
		}
	}
	// The old file is never shown again; kept as a key, it would stay
	// reachable for as long as the session runs.
	delete(m.cutWatched, old)
	delete(m.cutAnswered, old)
	m.overlay = edits.New()
	m.dirty = false
	delete(m.saved, owner)
	delete(m.mustSave, owner)
	delete(m.autosaveDue, owner)
	if key := m.ownKey(owner); key != "" {
		delete(m.conflicts, key)
		delete(m.refused, key)
		delete(m.failed, key)
	}
	m.resetView()
	m.setStatus(statusNeutral, "reopened %s", m.filename)
	if !m.polling && !m.indexingDone {
		m.polling = true
		return pollIndex()
	}
	return nil
}

// cutNotice is the footer's notice that the file on screen was cut short,
// with the rows on screen it couldn't read; "" if it wasn't. It names the
// file by its name only: the footer shows its path already, and the
// notice must fit beside it.
func (m *Model) cutNotice() string {
	if !isCut(m.file) {
		return ""
	}
	name := layout.Inert(filepath.Base(m.filename))
	notice := name + " was cut short"
	if errors.Is(m.file.LostRows(), csvindex.ErrMoved) {
		notice = name + " was changed"
	}
	if m.skippedRows > 0 {
		notice += fmt.Sprintf(": %d rows not shown", m.skippedRows)
	}
	return notice
}
