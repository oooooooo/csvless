package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// quitContext is the context Close gets once the program has ended: a
// SIGINT or SIGTERM ends it, cutting short Close's wait for the copies
// still to be made (Bubble Tea, too, takes either as a quit; it handles
// them only until Run returns). A SIGHUP is quitOnHangup's. A signal
// csvless was started to ignore (a SIGINT in a job started with &) is
// left ignored: Notify would catch it.
func quitContext() (context.Context, context.CancelFunc) {
	var sigs []os.Signal
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	if len(sigs) == 0 {
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), sigs...)
}
