//go:build !windows

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPipedOutput_ASignalEndsIt: while it waits for its input, or for its
// output to be read, Ctrl-C and SIGTERM end csvless, by the signal.
func TestPipedOutput_ASignalEndsIt(t *testing.T) {
	big := filepath.Join(t.TempDir(), "big.csv")
	if err := os.WriteFile(big, []byte(strings.Repeat("a,b\n", 1<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"input": nil, "one file": {big}, "two files": {big, os.Args[0]}} {
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
			t.Run(name+" "+sig.String(), func(t *testing.T) {
				cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestMainAsProgram$", "--"}, args...)...)
				cmd.Env = append(os.Environ(), "CSVLESS_AS_PROGRAM=1")
				in, err := cmd.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				out, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				kill := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
				defer kill.Stop()
				// The first bytes out: csvless is copying.
				_, _ = io.WriteString(in, "x\n")
				if _, err := io.ReadFull(out, make([]byte, 2)); err != nil {
					t.Fatal(err)
				}
				_ = cmd.Process.Signal(sig)
				state, err := cmd.Process.Wait()
				if err != nil {
					t.Fatal(err)
				}
				if ws := state.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != sig {
					t.Errorf("csvless ended with %v; want %v", state, sig)
				}
			})
		}
	}
}
