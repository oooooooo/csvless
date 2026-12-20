package clip

import (
	"context"
	"errors"
	"strings"

	"github.com/atotto/clipboard"
)

// On Windows atotto/clipboard calls the Win32 clipboard API, not a helper
// program, so there is nothing to kill: a call still going when ctx ends
// is left to finish on its own, and its result is dropped. Three things
// golang.design/x/clipboard v0.11.0 does are done here around atotto:
//
//   - Calls run one at a time (its package lock), so a copy given up on
//     that finishes later cannot land after a newer one and replace it.
//   - ctx is checked once a call's turn comes (it checks only before
//     waiting for the lock): a call given up on while it waited does
//     nothing. The wait itself ends with ctx, so calls given up on do not
//     pile up behind one that never returns.
//   - Text with a NUL is refused before the clipboard is opened (it
//     converts with syscall.UTF16FromString first): atotto empties the
//     clipboard, then panics in syscall.StringToUTF16.

// turn is the one call allowed at a time.
var turn = make(chan struct{}, 1)

// errNUL is the error for text with a NUL, which Windows' clipboard text
// (CF_UNICODETEXT) ends at.
var errNUL = errors.New("the text holds a NUL character, which the Windows clipboard cannot hold")

// Write puts text on the clipboard.
func Write(ctx context.Context, text string) error {
	if strings.IndexByte(text, 0) >= 0 {
		return errNUL
	}
	_, err := call(ctx, func() (string, error) { return "", clipboard.WriteAll(text) })
	return err
}

// Read returns the clipboard's text.
func Read(ctx context.Context) (string, error) {
	return call(ctx, clipboard.ReadAll)
}

func call(ctx context.Context, f func() (string, error)) (string, error) {
	type result struct {
		s   string
		err error
	}
	done := make(chan result, 1)
	go func() {
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-turn }()
		if ctx.Err() != nil {
			return
		}
		s, err := f()
		done <- result{s, err}
	}()
	select {
	case r := <-done:
		return r.s, r.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", &TimeoutError{Helper: "the clipboard"}
		}
		return "", ctx.Err()
	}
}
