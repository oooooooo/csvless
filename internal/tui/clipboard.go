package tui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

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

// quitSignalsCaught is called once Close catches the quit signals, for a
// test to send one only then: before, it would end the test process.
var quitSignalsCaught = func() {}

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
	switch {
	case msg.job.err != nil && (m.statusMsg == copyingStatus || m.statusKind != statusError):
		// An error said since the y, such as a save's, stays: the copy's
		// comes seconds later and would hide it.
		m.setStatus(statusError, "copy failed: %s", clipboardError(msg.job.err, clipboardTimeout))
	case msg.job.err != nil:
	case m.statusMsg == copyingStatus:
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
func (m *Model) readClipboard() (string, error) {
	if slices.ContainsFunc(m.previewWaiting, func(a waitingAction) bool { return a.copy && a.sheetGen == m.sheetGen }) {
		return "", errFormulaCopyWaiting
	}
	ctx, cancel := context.WithTimeout(m.clipCtx(), pasteTimeout)
	defer cancel()
	if job := m.clip.copying; job != nil {
		if job.claimed.CompareAndSwap(false, true) {
			// Its Cmd has not run yet: p makes the copy, as it makes the
			// latest y below, and its failure is p's.
			job.run(ctx, clipboardWrite)
			m.clip.copying = nil
			if job.err != nil && m.clip.copyNext == nil {
				return "", &copyFailedError{job.err, pasteTimeout}
			}
		} else {
			select {
			case <-job.done:
			case <-ctx.Done():
				return "", &clip.TimeoutError{Helper: "the copy before it"}
			}
			m.clip.copying = nil // its copyDone, still to come, has nothing to do
			if job.err != nil && m.clip.copyNext == nil {
				return "", &copyFailedError{job.err, clipboardTimeout}
			}
		}
	}
	if next := m.clip.copyNext; next != nil {
		m.clip.copyNext = nil
		if err := clipboardWrite(ctx, *next); err != nil {
			return "", &copyFailedError{err, pasteTimeout}
		}
	}
	return clipboardRead(ctx)
}

// clipboardError is err as a copy or paste failure tells it, the failure
// of one given timeout.
func clipboardError(err error, timeout time.Duration) string {
	if te := (*clip.TimeoutError)(nil); errors.As(err, &te) {
		return te.Helper + " gave no answer in " + timeout.String()
	}
	return err.Error()
}

// quitSignals end the wait in stopClipboard at once.
var quitSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// stopClipboard ends the clipboard's work as the program ends: it makes
// the copy Bubble Tea never ran, and the latest y after it, within
// clipboardQuitGrace, and then kills whatever helper still runs. Close
// calls it: a helper left running after csvless exits would go on forever
// if it hangs.
//
// A signal that would end csvless meanwhile ends the wait at once: the
// helpers are killed, and stopClipboard returns for the program to end
// as it does after a q (Bubble Tea, too, takes SIGTERM as a quit).
// Sending the signal on instead ended the process before main's cleanup
// ran, leaving the temporary file of piped input behind.
func (m *Model) stopClipboard() {
	if m.clip.closed {
		return
	}
	m.clip.closed = true
	if m.clip.ctx == nil {
		return
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, quitSignals...)
	defer signal.Stop(sigs) // a signal after this ends csvless as it would have
	quitSignalsCaught()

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
	caught := false
	if job := m.clip.copying; job != nil {
		start(job)
		caught = waitClosed(job.done, deadline, sigs)
		if next := m.clip.copyNext; next != nil && !caught && isClosed(job.done) {
			start(&copyJob{value: *next, done: make(chan struct{})})
			waitClosed(running[len(running)-1], deadline, sigs)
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

// waitClosed waits until deadline for done to close; it reports whether a
// signal on sigs ended the wait first.
func waitClosed(done <-chan struct{}, deadline time.Time, sigs <-chan os.Signal) (caught bool) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-sigs:
		return true
	}
	return false
}

func isClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
