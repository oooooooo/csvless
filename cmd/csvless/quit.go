package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// quitSignals is what ends quitContext: SIGINT and SIGTERM, less one
// csvless was started to ignore (a SIGINT in a job started with &), which
// Notify would catch. It is read as csvless starts: once Bubble Tea's Run
// has caught SIGINT and let it go, signal.Ignored no longer tells.
var quitSignals = notIgnored(os.Interrupt, syscall.SIGTERM)

func notIgnored(sigs ...os.Signal) []os.Signal {
	var out []os.Signal
	for _, s := range sigs {
		if !signal.Ignored(s) {
			out = append(out, s)
		}
	}
	return out
}

// quitContext is the context Close gets once the program has ended: a
// signal in quitSignals ends it, cutting short Close's wait for the
// copies still to be made (Bubble Tea, too, takes SIGINT and SIGTERM as a
// quit; it handles them only until Run returns). A SIGHUP is
// quitOnHangup's.
func quitContext() (context.Context, context.CancelFunc) {
	if len(quitSignals) == 0 {
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), quitSignals...)
}
