//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// terminate ends csvless by sig, once its cleanup is done, as lazygit's
// cleanup package does: the shell that waits for it sees the signal, not
// an exit status.
func terminate(sig os.Signal) {
	s, ok := sig.(syscall.Signal)
	if !ok {
		os.Exit(1)
	}
	signal.Reset(s)
	_ = syscall.Kill(syscall.Getpid(), s)
	select {}
}
