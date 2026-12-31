package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
)

// terminationSignals end csvless tidily, as crush's do: Ctrl+C before the
// UI takes the terminal, SIGTERM, and SIGHUP from a closed terminal. One
// csvless was started to ignore (SIGHUP under nohup, SIGINT in a job
// started with &) is left out, and stays ignored: Notify would catch it,
// and Bubble Tea's own handler, which would too, is off (see runProgram).
// They are read as csvless starts, before anything has caught one.
var terminationSignals = notIgnored(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

func notIgnored(sigs ...os.Signal) []os.Signal {
	var out []os.Signal
	for _, s := range sigs {
		if !signal.Ignored(s) {
			out = append(out, s)
		}
	}
	return out
}

// notifyContext is signal.NotifyContext, except that the context's cause
// keeps the signal that ended it, for caughtSignal (crush's notifyContext).
// The signals stay caught until stop is called: one arriving while the
// deferred cleanup runs is not left to end csvless before it is done.
func notifyContext(parent context.Context, sigs ...os.Signal) (ctx context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(parent)
	if len(sigs) == 0 { // Notify with none would catch every signal
		return ctx, func() { cancel(nil) }
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	go func() {
		for {
			select {
			case sig := <-ch:
				if sig == os.Interrupt && editorRunning.Load() {
					continue
				}
				cancel(signalError{sig})
			case <-ctx.Done():
			}
			return
		}
	}()
	return ctx, func() {
		cancel(nil)
		signal.Stop(ch)
	}
}

// editorRunning is true while $EDITOR has the terminal (see lendTerminal).
var editorRunning atomic.Bool

// lendTerminal leaves Ctrl-C and Ctrl-\ to $EDITOR from now until takeBack
// is called. The terminal sends their SIGINT and SIGQUIT to csvless as
// well, which would end and lose the edits not saved yet. git's
// launch_editor ignores both, too, and Bubble Tea's own handler SIGINT,
// while a command runs (see runProgram for why that one is off). They are
// caught and dropped rather than ignored: the editor would inherit an
// ignored signal.
func lendTerminal() (takeBack func()) {
	editorRunning.Store(true)
	dropped := make(chan os.Signal, 1)
	if !signal.Ignored(syscall.SIGQUIT) { // Notify would end the ignoring
		signal.Notify(dropped, syscall.SIGQUIT)
	}
	return func() {
		signal.Stop(dropped)
		editorRunning.Store(false)
	}
}

// caughtSignal returns the signal that ended ctx, or nil if none did.
func caughtSignal(ctx context.Context) os.Signal {
	var se signalError
	if errors.As(context.Cause(ctx), &se) {
		return se.sig
	}
	return nil
}

// signalError is the cause of a context notifyContext ended. Like the
// cause signal.NotifyContext gives, it matches context.Canceled.
type signalError struct{ sig os.Signal }

func (e signalError) Error() string { return e.sig.String() + " signal received" }

func (e signalError) Is(target error) bool { return target == context.Canceled }
