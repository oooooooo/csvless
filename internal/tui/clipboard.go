package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/clip"
)

// y and p ran the clipboard's helper (wl-copy, xclip, pbcopy, ...) inside
// Update with no time limit, so a helper that never returned held up the
// screen, and q and SIGTERM with it (issue #3). They now do as Neovim
// does, with a time limit added:
//
//   - y runs the helper in the background, as Neovim's copy does (a
//     detached job): what it copies is read when y is pressed, so nothing
//     after it needs to wait. Copies run one at a time, so the clipboard
//     ends up with the latest y.
//   - p waits for the helper, as Neovim's and Helix's paste do: the keys
//     after it see the pasted cell, in order, with nothing to arrange.
//     It waits no longer than pasteTimeout, and first for the copies
//     before it, so that y then p pastes what y copied.

// clipboardWrite and clipboardRead are y's and p's way to the clipboard,
// variables so that tests can stand in for it: CI runners have none.
var (
	clipboardWrite = clip.Write
	clipboardRead  = clip.Read
)

// clipboardTimeout is how long a copy runs in the background before it is
// given up on. A helper answers in milliseconds, or in some hundreds over
// a slow X11 forward.
var clipboardTimeout = 5 * time.Second

// pasteTimeout is how long p holds up the screen waiting for the
// clipboard, the copies before it included.
var pasteTimeout = 2 * time.Second

// clipboardQuitGrace is how long Close waits for the copies still to be
// made before it kills the helper: y then q at once must still copy.
var clipboardQuitGrace = time.Second

// clipboardKillWait bounds how long Close waits for the helpers it killed
// to be gone (see clip's waitDelay).
const clipboardKillWait = time.Second

// clipState is the clipboard's part of Model.
type clipState struct {
	// ctx ends at Close, which kills any helper still running. Made on
	// first use.
	ctx  context.Context
	stop context.CancelFunc

	// copying is the copy started and not yet taken in (by copyDone, or
	// by a p that waited for it); nil if none. copyNext is the latest y
	// made meanwhile, started once copying is taken in.
	copying  *copyJob
	copyNext *string
	// copied is the latest y's value if that ends in a line break (see
	// pastedValue), or "".
	copied string

	closed bool // Close has run
}

// copyJob is one copy. Whoever claims it runs it: its Cmd, as Bubble Tea
// runs it, or else a p or Close that cannot wait for that. Bubble Tea
// drops a Cmd that comes as the program ends, such as one in the Batch a
// formula's result brings.
type copyJob struct {
	value   string
	claimed atomic.Bool
	done    chan struct{} // closed once the copy has returned
	err     error         // the copy's outcome, set before done closes
}

// run makes the copy, once claimed.
func (j *copyJob) run(ctx context.Context, write func(context.Context, string) error) {
	defer close(j.done)
	j.err = write(ctx, j.value)
}

// clipboardWrittenMsg is a copy's outcome.
type clipboardWrittenMsg struct{ job *copyJob }

const copyingStatus = "copying to the clipboard…"

// pastedValue is what p makes of text, the clipboard's: a program's output
// ends in a line break that is no part of the value, so one is left out, as
// VisiData does. It stays in what y copied from a cell, which has it.
func (m *Model) pastedValue(text string) string {
	if m.clip.copied != "" && withLF(text) == withLF(m.clip.copied) {
		return text
	}
	if line, ok := strings.CutSuffix(text, "\n"); ok {
		return strings.TrimSuffix(line, "\r")
	}
	return text
}

// cancelCopies drops the copies of earlier y's still waiting, for a
// formula's result or behind the copy running: the latest y wins, a
// refused or failed one too, and one waiting would land after it.
func (m *Model) cancelCopies() {
	m.previewWaiting = slices.DeleteFunc(m.previewWaiting, func(a waitingAction) bool { return a.copy })
	m.clip.copyNext = nil
}

// clipCtx returns the context every helper runs under, ended by Close.
func (m *Model) clipCtx() context.Context {
	if m.clip.ctx == nil {
		m.clip.ctx, m.clip.stop = context.WithCancel(context.Background())
	}
	return m.clip.ctx
}

// startCopy puts value on the clipboard in the background, after the copy
// running now, if any.
func (m *Model) startCopy(value string) tea.Cmd {
	m.clip.copied = ""
	if strings.HasSuffix(value, "\n") {
		m.clip.copied = value
	}
	m.setStatus(statusNeutral, copyingStatus)
	if m.clip.copying != nil {
		m.clip.copyNext = &value
		return nil
	}
	job := &copyJob{value: value, done: make(chan struct{})}
	m.clip.copying = job
	base, write := m.clipCtx(), clipboardWrite
	return func() tea.Msg {
		if !job.claimed.CompareAndSwap(false, true) {
			return nil // a p or Close made it
		}
		ctx, cancel := context.WithTimeout(base, clipboardTimeout)
		defer cancel()
		job.run(ctx, write)
		return clipboardWrittenMsg{job: job}
	}
}

// copyDone takes a copy's outcome: it starts the y made meanwhile, if
// any, or says how the copy went.
func (m *Model) copyDone(msg clipboardWrittenMsg) tea.Cmd {
	if msg.job != m.clip.copying {
		return nil // a p waited for it and took it in
	}
	m.clip.copying = nil
	if next := m.clip.copyNext; next != nil {
		m.clip.copyNext = nil
		return m.startCopy(*next)
	}
	if msg.job.err != nil {
		// An error said since the y, such as a save's, stays: the copy's
		// comes seconds later and would hide it.
		if m.statusMsg == copyingStatus || m.statusKind != statusError {
			m.setStatus(statusError, "copy failed: %s", clipboardError(msg.job.err, clipboardTimeout))
		}
	} else if m.statusMsg == copyingStatus {
		// Something said since the y stays: a copy that went is not
		// worth hiding it for.
		m.setStatus(statusSuccess, "copied to clipboard")
	}
	return nil
}

// errFormulaCopyWaiting is p's error while a y waits for its formula's
// result (see copyCell): p cannot wait for it, the result comes through
// Update.
var errFormulaCopyWaiting = errors.New("the copy before it waits for its formula's result")

// copyFailedError is p's error when the copy before it failed: what p
// would read is what the clipboard held before that y. timeout is the
// copy's: its own, or p's when p made it.
type copyFailedError struct {
	err     error
	timeout time.Duration
}

func (e *copyFailedError) Error() string {
	return "the copy before it failed: " + clipboardError(e.err, e.timeout)
}

// readClipboard reads the clipboard for p, waiting no longer than
// pasteTimeout: first for the copy running now, then for the latest y
// made meanwhile, made here, then for the read itself. A y still waiting
// for its formula refuses p, as does the copy p waited for failing. A
// failure already told ("copy failed") does not: the user has seen it, and
// may have copied again elsewhere since (Neovim pastes then, too).
//
// What isn't UTF-8 text is errClipboardNotText, as in Helix: an image, or
// text in another encoding, would leave a cell no program reads.
func (m *Model) readClipboard() (string, error) {
	if slices.ContainsFunc(m.previewWaiting, func(a waitingAction) bool { return a.copy && a.sheetGen == m.sheetGen }) {
		return "", errFormulaCopyWaiting
	}
	ctx, cancel := context.WithTimeout(m.clipCtx(), pasteTimeout)
	defer cancel()
	if job := m.clip.copying; job != nil {
		timeout := clipboardTimeout
		if job.claimed.CompareAndSwap(false, true) {
			// Its Cmd has not run yet: p makes the copy, as it makes the
			// latest y below, and its failure is p's.
			job.run(ctx, clipboardWrite)
			timeout = pasteTimeout
		} else {
			select {
			case <-job.done:
			case <-ctx.Done():
				return "", &clip.TimeoutError{Helper: "the copy before it"}
			}
		}
		m.clip.copying = nil // a copyDone still to come has nothing to do
		if job.err != nil && m.clip.copyNext == nil {
			return "", &copyFailedError{job.err, timeout}
		}
	}
	if next := m.clip.copyNext; next != nil {
		m.clip.copyNext = nil
		if err := clipboardWrite(ctx, *next); err != nil {
			return "", &copyFailedError{err, pasteTimeout}
		}
	}
	text, err := clipboardRead(ctx)
	if err == nil && !utf8.ValidString(text) {
		return "", errClipboardNotText
	}
	return text, err
}

var errClipboardNotText = errors.New("the clipboard isn't UTF-8 text")

// clipboardError is err as a copy or paste failure tells it, the failure
// of one given timeout.
func clipboardError(err error, timeout time.Duration) string {
	if te := (*clip.TimeoutError)(nil); errors.As(err, &te) {
		return te.Helper + " gave no answer in " + timeout.String()
	}
	return err.Error()
}

// stopClipboard ends the clipboard's work as the program ends: it makes
// the copy Bubble Tea never ran, and the latest y after it, within
// clipboardQuitGrace, and then kills whatever helper still runs. Close
// calls it: a helper left running after csvless exits would go on forever
// if it hangs.
//
// quit ending meanwhile ends the wait at once, as a context ends
// net/http's Server.Shutdown: the helpers are killed, and stopClipboard
// returns. main ends quit on a signal that would end csvless; which
// signals, and whether csvless was started to ignore one, is main's to
// decide, not the Model's.
func (m *Model) stopClipboard(quit context.Context) {
	if m.clip.closed {
		return
	}
	m.clip.closed = true
	if m.clip.ctx == nil {
		return
	}
	deadline := time.Now().Add(clipboardQuitGrace)
	var running []chan struct{}
	// start makes job here, if its Cmd has not claimed it: Update no longer
	// runs to start it, or Bubble Tea dropped it.
	start := func(job *copyJob) {
		if job.claimed.CompareAndSwap(false, true) {
			ctx, cancel := context.WithDeadline(m.clip.ctx, deadline)
			go func() {
				defer cancel()
				job.run(ctx, clipboardWrite)
			}()
		}
		running = append(running, job.done)
	}
	if job := m.clip.copying; job != nil {
		start(job)
		waitClosed(job.done, deadline, quit.Done())
		if next := m.clip.copyNext; next != nil && quit.Err() == nil && isClosed(job.done) {
			nextJob := &copyJob{value: *next, done: make(chan struct{})}
			start(nextJob)
			waitClosed(nextJob.done, deadline, quit.Done())
		}
	}
	m.clip.stop()
	// The kill happens in exec's own goroutine once the context ends:
	// returning at once could exit csvless before it does.
	killWait := time.Now().Add(clipboardKillWait)
	for _, done := range running {
		waitClosed(done, killWait, nil)
	}
}

// waitClosed waits for done to close, until deadline or until quit
// closes.
func waitClosed(done <-chan struct{}, deadline time.Time, quit <-chan struct{}) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-quit:
	}
}

func isClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
