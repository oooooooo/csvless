//go:build !windows

package tui

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"
)

// TestClipboard_ASignalWhileClosingEndsTheWait: a SIGTERM while Close
// waits for a copy kills the helper at once. Close then returns, for
// main's cleanup to run (the temporary file of piped input is removed
// there): sending the signal on again ended the process before it ran.
func TestClipboard_ASignalWhileClosingEndsTheWait(t *testing.T) {
	old := clipboardQuitGrace
	clipboardQuitGrace = 10 * time.Second
	caught := make(chan struct{})
	quitSignalsCaught = func() { close(caught) }
	t.Cleanup(func() { clipboardQuitGrace = old; quitSignalsCaught = func() {} })
	calls := hangClipboard(t)
	m := newTestModel(t, "a,b\n1,2\n")
	_, job := m.Update(key("y"))
	go job()
	go func() {
		<-caught // sent sooner, it would end this test process
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	}()
	start := time.Now()
	m.Close() // this test process lives on: Close caught the signal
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
