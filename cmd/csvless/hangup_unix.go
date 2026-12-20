//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// quitOnHangup sends csvless a SIGTERM when it gets a SIGHUP, until stop
// is called. Bubble Tea quits on SIGTERM and leaves SIGHUP alone. Handing
// it the SIGTERM, rather than quitting from here, keeps Bubble Tea the one
// handler: a second one sending its own quit beside Bubble Tea's left
// Bubble Tea's send with no one to read it, and its shutdown waited for
// it forever. Bubble Tea also ignores the signal while $EDITOR runs, as it
// should.
func quitOnHangup() (stop func()) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-hup:
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
		case <-done:
		}
	}()
	return func() {
		close(done)
		signal.Stop(hup)
	}
}
