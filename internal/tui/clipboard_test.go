package tui

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/clip"
)

// pressClipboardKey presses k, y or p, and for a y runs the copy it
// starts in the background. It returns the Cmd that follows: a paste's
// autosave.
func pressClipboardKey(t *testing.T, m *Model, k string) tea.Cmd {
	t.Helper()
	_, cmd := m.handleKey(key(k))
	if k == "p" {
		return cmd
	}
	return runClipboardCmd(t, m, cmd)
}

// runClipboardCmd runs cmd, a copy or a batch of them, as Bubble Tea
// would, and returns the Cmds their outcomes give.
func runClipboardCmd(t *testing.T, m *Model, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		var next []tea.Cmd
		for _, c := range msg {
			next = append(next, runClipboardCmd(t, m, c))
		}
		return tea.Batch(next...)
	case clipboardWrittenMsg:
		_, next := m.Update(msg)
		return next
	case nil:
		return nil
	default:
		t.Fatalf("not a copy: %T", msg)
		return nil
	}
}

// hangClipboard makes the clipboard a helper that never answers, as an
// xclip with no X server to talk to can: a call returns only when its
// context ends, with the error clip gives then. calls gets each call's
// context error.
func hangClipboard(t *testing.T) (calls chan error) {
	t.Helper()
	calls = make(chan error, 8)
	hang := func(ctx context.Context) error {
		<-ctx.Done()
		calls <- ctx.Err()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &clip.TimeoutError{Helper: "xclip"}
		}
		return ctx.Err()
	}
	oldW, oldR := clipboardWrite, clipboardRead
	clipboardWrite = func(ctx context.Context, _ string) error { return hang(ctx) }
	clipboardRead = func(ctx context.Context) (string, error) { return "", hang(ctx) }
	t.Cleanup(func() { clipboardWrite, clipboardRead = oldW, oldR })
	return calls
}

// setForTest sets *p to v until the test ends.
func setForTest[T any](t *testing.T, p *T, v T) {
	t.Helper()
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// closeForTest closes m with nothing to cut its wait short, for
// t.Cleanup.
func (m *Model) closeForTest() { m.Close(context.Background()) }

// shortClipboardTimeouts sets clipboardTimeout and pasteTimeout to d for
// the test.
func shortClipboardTimeouts(t *testing.T, d time.Duration) {
	t.Helper()
	setForTest(t, &clipboardTimeout, d)
	setForTest(t, &pasteTimeout, d)
}

// boardClipboard makes the clipboard one string, held here, with each
// helper call taking delay.
func boardClipboard(t *testing.T, delay time.Duration) (board *atomic.Value) {
	t.Helper()
	board = new(atomic.Value)
	board.Store("BEFORE")
	oldW, oldR := clipboardWrite, clipboardRead
	clipboardWrite = func(ctx context.Context, text string) error {
		select {
		case <-time.After(delay):
			board.Store(text)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	clipboardRead = func(ctx context.Context) (string, error) {
		select {
		case <-time.After(delay):
			return board.Load().(string), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	t.Cleanup(func() { clipboardWrite, clipboardRead = oldW, oldR })
	return board
}

// TestClipboard_AHungHelperLeavesQuitWorking is issue #3: y and p ran the
// helper inside Update with no time limit, so one that never answered
// held up the screen, and q with it. y now returns at once, with the
// helper in the background; p gives up after pasteTimeout. q quits after
// either.
func TestClipboard_AHungHelperLeavesQuitWorking(t *testing.T) {
	shortClipboardTimeouts(t, 50*time.Millisecond)
	setForTest(t, &clipboardQuitGrace, 0)
	for _, k := range []string{"y", "p"} {
		t.Run(k, func(t *testing.T) {
			hangClipboard(t)
			m := newTestModel(t, "a,b\n1,2\n")
			done := make(chan tea.Cmd, 1)
			go func() {
				_, cmd := m.Update(key(k))
				done <- cmd
			}()
			var job tea.Cmd
			select {
			case job = <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("%s held up Update", k)
			}
			if job != nil {
				go job() // the copy hangs in the background, as Bubble Tea runs it
			}
			if _, cmd := m.Update(key("q")); !isQuit(cmd) {
				t.Errorf("q after %s: %v, want quit", k, cmd)
			}
			m.Close(context.Background())
		})
	}
}

// TestClipboard_AHungHelperIsGivenUpOn: once the timeout passes, the copy
// or paste fails and says which helper gave no answer.
func TestClipboard_AHungHelperIsGivenUpOn(t *testing.T) {
	shortClipboardTimeouts(t, 50*time.Millisecond)
	for _, tc := range []struct{ key, status string }{
		{"y", "copy failed: xclip gave no answer in 50ms"},
		{"p", "paste failed: xclip gave no answer in 50ms"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			calls := hangClipboard(t)
			m := newTestModel(t, "a,b\n1,2\n")
			start := time.Now()
			pressClipboardKey(t, m, tc.key)
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("gave up after %v", took)
			}
			if err := <-calls; !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the helper's context ended with %v", err)
			}
			if m.statusMsg != tc.status || m.statusKind != statusError {
				t.Errorf("status %q (%v), want %q", m.statusMsg, m.statusKind, tc.status)
			}
			if got, _ := m.cellValue(0, 0); got != "1" || m.dirty {
				t.Errorf("A2 = %q, dirty %v; want it as it was", got, m.dirty)
			}
		})
	}
}

// TestClipboard_CloseKillsAHungCopy: the copy still hanging when the
// program ends is stopped by Close, after clipboardQuitGrace, not left
// running after csvless exits.
func TestClipboard_CloseKillsAHungCopy(t *testing.T) {
	setForTest(t, &clipboardQuitGrace, 50*time.Millisecond)
	calls := hangClipboard(t)
	m := newTestModel(t, "a,b\n1,2\n")
	_, job := m.Update(key("y"))
	go job()
	// The Cmd claims the copy first, as Bubble Tea runs it at once: Close
	// claiming it instead makes it under its own deadline (see
	// TestClipboard_CloseMakesACopyBubbleTeaNeverRan).
	for !m.clip.copying.claimed.Load() {
		runtime.Gosched()
	}
	start := time.Now()
	m.Close(context.Background())
	// Gone by the time Close returns: csvless exits right after.
	select {
	case err := <-calls:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the helper's context ended with %v, want canceled", err)
		}
	default:
		t.Fatal("Close returned with the helper still running")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("Close took %v", took)
	}
}

// TestClipboard_CloseLetsACopyFinish: y then q at once must still copy,
// so Close waits for a copy that answers within clipboardQuitGrace.
func TestClipboard_CloseLetsACopyFinish(t *testing.T) {
	board := boardClipboard(t, 100*time.Millisecond)
	m := newTestModel(t, "a,b\n1,2\n")
	_, job := m.Update(key("y"))
	go job()
	m.Close(context.Background())
	if got := board.Load(); got != "1" {
		t.Errorf("copied %q, want 1", got)
	}
}

// TestClipboard_CopiesRunOneAtATime: a y made while a copy runs waits for
// it, so the clipboard ends up with the latest y, whichever helper is
// slower; only the latest of those waiting is copied.
func TestClipboard_CopiesRunOneAtATime(t *testing.T) {
	var copied []string
	setForTest(t, &clipboardWrite, func(_ context.Context, text string) error { copied = append(copied, text); return nil })
	m := newTestModel(t, "a,b,c\n1,2,3\n")
	_, first := m.Update(key("y")) // A2
	m.Update(key("l"))
	if _, cmd := m.Update(key("y")); cmd != nil { // B2, waits
		t.Fatal("a second copy started while the first ran")
	}
	m.Update(key("l"))
	m.Update(key("y")) // C2, replaces B2
	next := runClipboardCmd(t, m, first)
	if m.statusMsg != copyingStatus {
		t.Errorf("status %q while C2 is copied", m.statusMsg)
	}
	runClipboardCmd(t, m, next)
	if !slices.Equal(copied, []string{"1", "3"}) || m.statusMsg != "copied to clipboard" {
		t.Errorf("copied %q, status %q; want [1 3], copied", copied, m.statusMsg)
	}
}

// TestClipboard_PasteWaitsForTheCopiesBeforeIt: y then p at once read the
// clipboard before the copy was made, and pasted what was there. p waits
// for the copy running, and makes the latest y waiting behind it.
func TestClipboard_PasteWaitsForTheCopiesBeforeIt(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		boardClipboard(t, 50*time.Millisecond)
		m := newTestModel(t, "a,b\n1,2\n")
		_, copyA := m.Update(key("y"))
		go copyA() // as Bubble Tea runs it, while p waits
		m.Update(key("l"))
		m.Update(key("p"))
		if got, _ := m.cellValue(0, 1); got != "1" {
			t.Errorf("B2 = %q, want the 1 y copied", got)
		}
	})
	t.Run("waiting", func(t *testing.T) {
		board := boardClipboard(t, 50*time.Millisecond)
		m := newTestModel(t, "a,b,c\n1,2,3\n")
		_, copyA := m.Update(key("y"))
		msgs := make(chan tea.Msg, 1)
		go func() { msgs <- copyA() }()
		m.Update(key("l"))
		m.Update(key("y")) // B2, waiting for A2's copy
		m.Update(key("l"))
		m.Update(key("p"))
		if got, _ := m.cellValue(0, 2); got != "2" {
			t.Errorf("C2 = %q, want the 2 of the last y", got)
		}
		// A2's outcome, arriving now, has no copy left to start.
		if _, cmd := m.Update(<-msgs); cmd != nil || board.Load() != "2" {
			t.Errorf("a copy started after p made it; clipboard %q", board.Load())
		}
	})
	t.Run("hung", func(t *testing.T) {
		setForTest(t, &pasteTimeout, 50*time.Millisecond) // the copy's stays long
		hangClipboard(t)
		m := newTestModel(t, "a,b\n1,2\n")
		_, copyA := m.Update(key("y"))
		go copyA()
		for !m.clip.copying.claimed.Load() { // running, as Bubble Tea runs it
			time.Sleep(time.Millisecond)
		}
		start := time.Now()
		m.Update(key("p"))
		if took := time.Since(start); took > time.Second {
			t.Errorf("p waited %v", took)
		}
		if want := "paste failed: the copy before it gave no answer in 50ms"; m.statusMsg != want {
			t.Errorf("status %q, want %q", m.statusMsg, want)
		}
		m.Close(context.Background())
	})
}

// TestClipboard_QuitMakesTheLastCopy: y, y again while the first copy
// runs, then q: the second copy waited for a message that never came
// once the program ended, and the clipboard kept the first.
func TestClipboard_QuitMakesTheLastCopy(t *testing.T) {
	board := boardClipboard(t, 50*time.Millisecond)
	m := newTestModel(t, "a,b\n1,2\n")
	_, first := m.Update(key("y"))
	go first()
	m.Update(key("l"))
	m.Update(key("y"))
	if _, cmd := m.Update(key("q")); !isQuit(cmd) {
		t.Fatal("q didn't quit")
	}
	m.Close(context.Background())
	if got := board.Load(); got != "2" {
		t.Errorf("clipboard %q after q, want the 2 of the last y", got)
	}
}

// TestClipboard_PasteAfterAFailedCopyFails: p waited for the copy before
// it, but not for how it went, and pasted what the clipboard held before
// the y, saving it.
func TestClipboard_PasteAfterAFailedCopyFails(t *testing.T) {
	board := boardClipboard(t, 0)
	clipboardWrite = func(context.Context, string) error { return errors.New("no seat") }
	m := newTestModel(t, "a,b\n1,2\n")
	_, copyA := m.Update(key("y"))
	msg := copyA() // the copy fails; its outcome has not reached Update yet
	m.Update(key("l"))
	m.Update(key("p"))
	if got, _ := m.cellValue(0, 1); got != "2" || m.dirty {
		t.Errorf("B2 = %q, dirty %v; want it as it was, not the %q from before the y", got, m.dirty, board.Load())
	}
	if want := "paste failed: the copy before it failed: no seat"; m.statusMsg != want {
		t.Errorf("status %q, want %q", m.statusMsg, want)
	}
	m.Update(msg) // p has told of it already
	if m.statusMsg != "paste failed: the copy before it failed: no seat" {
		t.Errorf("status %q after the copy's outcome came", m.statusMsg)
	}
}

// TestClipboard_PasteAfterACopyThatGaveUpFails: the copy's own timeout,
// not p's, is the one the message names.
func TestClipboard_PasteAfterACopyThatGaveUpFails(t *testing.T) {
	boardClipboard(t, 0)
	clipboardWrite = func(context.Context, string) error { return &clip.TimeoutError{Helper: "xclip"} }
	m := newTestModel(t, "a,b\n1,2\n")
	_, copyA := m.Update(key("y"))
	copyA()
	m.Update(key("p"))
	if want := "paste failed: the copy before it failed: xclip gave no answer in " + clipboardTimeout.String(); m.statusMsg != want {
		t.Errorf("status %q, want %q", m.statusMsg, want)
	}
}

// TestClipboard_PasteWithAFormulaCopyWaitingIsRefused: a y on a formula
// still being calculated copies once the result is in; a p before then
// pasted what the clipboard held before the y. Waiting in Update for the
// result is not possible: it arrives through Update.
func TestClipboard_PasteWithAFormulaCopyWaitingIsRefused(t *testing.T) {
	board := boardClipboard(t, 0)
	m := newTestWorkbookModelWithFormula(t) // B1 = 100, B2 = =B1+50; no header
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})
	m.row, m.col = 1, 1
	m.Update(key("y"))
	m.row = 0
	m.Update(key("p"))
	if got, _ := m.cellValue(0, 1); got != "100" {
		t.Errorf("B1 = %q, want it as it was", got)
	}
	if want := "paste failed: the copy before it waits for its formula's result"; m.statusMsg != want {
		t.Errorf("status %q, want %q", m.statusMsg, want)
	}
	runClipboardCmd(t, m, settlePreview(t, m))
	if got := board.Load(); got != "1099" {
		t.Errorf("clipboard %q, want the 1099 y copied", got)
	}
}

// TestClipboard_CloseMakesACopyBubbleTeaNeverRan: a copy's Cmd returned
// as the program ended (a formula's result arriving with q, the copy in
// the Batch after it) is never run: Bubble Tea drops it. Close waited for
// it all the same, then for the kill, and the copy was not made.
func TestClipboard_CloseMakesACopyBubbleTeaNeverRan(t *testing.T) {
	board := boardClipboard(t, 0)
	m := newTestModel(t, "a,b\n1,2\n")
	if _, job := m.Update(key("y")); job == nil {
		t.Fatal("y started no copy")
	} // and Bubble Tea never runs it
	start := time.Now()
	m.Close(context.Background())
	m.Close(context.Background()) // a second Close does nothing
	if took := time.Since(start); took > clipboardQuitGrace/2 {
		t.Errorf("Close took %v", took)
	}
	if got := board.Load(); got != "1" {
		t.Errorf("clipboard %q, want the 1 y copied", got)
	}
}

// TestClipboard_ACopyRunAfterCloseDoesNothing: Bubble Tea may still run a
// copy's Cmd after Close made the copy itself.
func TestClipboard_ACopyRunAfterCloseDoesNothing(t *testing.T) {
	var copied []string
	setForTest(t, &clipboardWrite, func(_ context.Context, text string) error { copied = append(copied, text); return nil })
	m := newTestModel(t, "a,b\n1,2\n")
	_, job := m.Update(key("y"))
	m.Close(context.Background())
	if msg := job(); msg != nil {
		t.Errorf("the Cmd run after Close gave %T", msg)
	}
	if !slices.Equal(copied, []string{"1"}) {
		t.Errorf("copied %q, want [1] once", copied)
	}
}

// TestClipboard_ARefusedCopyCancelsTheOneWaiting: the latest y wins, a
// refused one too. A y waiting behind the copy running was still made
// once that copy returned, and said "copied" over the refusal.
func TestClipboard_ARefusedCopyCancelsTheOneWaiting(t *testing.T) {
	board := boardClipboard(t, 0)
	m := newTestModel(t, "a,b\n1,2\n")
	_, first := m.Update(key("y")) // A2
	m.Update(key("l"))
	m.Update(key("y")) // B2, waits behind A2's copy
	_ = m.file.Close()
	m.Update(key("y")) // B2 again, which can't be read any more
	refusal := m.statusMsg
	if !strings.HasPrefix(refusal, "copy failed") {
		t.Fatalf("status %q, want the refusal", refusal)
	}
	runClipboardCmd(t, m, first)
	if got := board.Load(); got != "1" || m.statusMsg != refusal {
		t.Errorf("clipboard %q, status %q; want only A2's 1, and %q", got, m.statusMsg, refusal)
	}
}

// TestClipboard_ACopyFailureKeepsASaveError: a copy that fails tells so
// seconds after the y, and hid an error said meanwhile, such as a save's.
func TestClipboard_ACopyFailureKeepsASaveError(t *testing.T) {
	boardClipboard(t, 0)
	clipboardWrite = func(context.Context, string) error { return errors.New("no seat") }
	m := newTestModel(t, "a,b\n1,2\n")
	_, copyA := m.Update(key("y"))
	m.setStatus(statusError, "save failed: permission denied")
	runClipboardCmd(t, m, copyA)
	if m.statusMsg != "save failed: permission denied" {
		t.Errorf("status %q, want the save's error kept", m.statusMsg)
	}
}

// TestClipboard_PasteAfterACopyFailureWasShown: once "copy failed" is on
// screen, p pastes what the clipboard holds, as Neovim's does: the user
// has seen the failure, and may have copied again in another program.
func TestClipboard_PasteAfterACopyFailureWasShown(t *testing.T) {
	board := boardClipboard(t, 0)
	clipboardWrite = func(context.Context, string) error { return errors.New("no seat") }
	m := newTestModel(t, "a,b\n1,2\n")
	pressClipboardKey(t, m, "y") // the copy fails and says so
	board.Store("orange")        // copied again in a browser
	m.Update(key("l"))
	m.Update(key("p"))
	if got, _ := m.cellValue(0, 1); got != "orange" {
		t.Errorf("B2 = %q, want the orange copied since", got)
	}
}

// TestClipboard_QuitEndingEndsTheClosingWait: quit ending while Close
// waits for a copy (main ends it on SIGINT or SIGTERM) kills the helper
// at once, and Close returns for main's cleanup to run.
func TestClipboard_QuitEndingEndsTheClosingWait(t *testing.T) {
	setForTest(t, &clipboardQuitGrace, 10*time.Second)
	calls := hangClipboard(t)
	m := newTestModel(t, "a,b\n1,2\n")
	_, job := m.Update(key("y"))
	go job()
	quit, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	m.Close(quit)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Close took %v", took)
	}
	select {
	case err := <-calls:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the helper's context ended with %v, want canceled", err)
		}
	default:
		t.Error("Close returned with the helper still running")
	}
}
