//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/oooooooo/csvless/internal/clip"
)

// quitOnHangup ends csvless when it gets a SIGHUP (the terminal closed),
// until stop is called, as lazygit does (pkg/cleanup): it kills the
// clipboard helpers still running, which run in a session of their own
// the hangup does not reach, runs what onHangup registered, and ends
// csvless as SIGHUP would. It does not wait for $EDITOR, as less, tig,
// lazygit and NeoMutt do not: Bubble Tea, which does not handle SIGHUP,
// ignores the signals it handles while $EDITOR runs, so a hangup handed to
// it then was lost, and csvless ran on. Nothing here touches the UI, which
// may be busy or running $EDITOR; Close does not run.
//
// Started with SIGHUP ignored (nohup), csvless leaves it so: Notify would
// catch it, and Reset give it back ignored, so a hangup cleaned up and
// csvless ran on, its piped input's temp file gone.
func quitOnHangup() (stop func()) {
	if signal.Ignored(syscall.SIGHUP) {
		return func() {}
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-hup:
			clip.KillRunning()
			runHangupCleanups()
			signal.Reset(syscall.SIGHUP)
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGHUP)
			select {}
		case <-done:
		}
	}()
	return func() {
		close(done)
		signal.Stop(hup)
	}
}
