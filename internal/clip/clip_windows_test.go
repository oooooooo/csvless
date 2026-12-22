package clip

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestWriteRefusesNUL: atotto emptied the clipboard, then panicked in
// syscall.StringToUTF16, in a goroutine nothing recovers.
func TestWriteRefusesNUL(t *testing.T) {
	if err := Write(context.Background(), "a\x00b"); !errors.Is(err, errNUL) {
		t.Errorf("Write = %v, want errNUL", err)
	}
}

// TestACallGivenUpOnDoesNotRunLater: a call that timed out while another
// held the clipboard ran once its turn came, and could replace what a
// newer call had copied. One given up on while it waited now does
// nothing, and calls run one at a time.
func TestACallGivenUpOnDoesNotRunLater(t *testing.T) {
	release := make(chan struct{})
	var ran []string
	first := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		_, err := call(context.Background(), func() (string, error) {
			close(started)
			<-release
			ran = append(ran, "first")
			return "", nil
		})
		first <- err
	}()
	<-started // first holds the turn

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := call(ctx, func() (string, error) { ran = append(ran, "given up"); return "", nil })
	var te *TimeoutError
	if !errors.As(err, &te) {
		t.Errorf("call = %v, want a TimeoutError", err)
	}

	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := call(context.Background(), func() (string, error) { ran = append(ran, "last"); return "", nil }); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 2 || ran[0] != "first" || ran[1] != "last" {
		t.Errorf("ran %q, want [first last]", ran)
	}
}
