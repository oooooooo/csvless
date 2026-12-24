package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
)

// terminationSignals end csvless tidily, as crush's do: Ctrl+C before the
// UI takes the terminal, SIGTERM, and SIGHUP from a closed terminal. One
// csvless was started to ignore (SIGHUP under nohup, SIGINT in a job
// started with &) is left out: Notify would catch it. Bubble Tea's Run
// catches SIGINT and SIGTERM itself while it runs (crush keeps that
// handler too), so only SIGHUP stays ignored then. They are read as
// csvless starts: once Run has caught SIGINT and let it go,
// signal.Ignored no longer tells.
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
		select {
		case sig := <-ch:
			cancel(signalError{sig})
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		cancel(nil)
		signal.Stop(ch)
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
