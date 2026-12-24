//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestIgnoredSignalsStayIgnored: started with SIGHUP ignored (nohup), a
// hangup cleaned up, the piped input's temp file with it, and csvless ran
// on without it; and Close, catching SIGHUP too, took the ignore away
// while it waited for a copy. A SIGINT ignored (a job started with &)
// stays ignored, too. The test runs in a child started with both ignored,
// as nohup and & start one: a signal's disposition, once changed, cannot
// be given back to this test process.
func TestIgnoredSignalsStayIgnored(t *testing.T) {
	if os.Getenv("CSVLESS_IGNORED_SIGNALS_CHILD") == "1" {
		cleaned := make(chan struct{}, 1)
		defer onHangup(func() { cleaned <- struct{}{} })()
		stop := quitOnHangup()
		defer stop()
		// Bubble Tea's Run catches SIGINT and SIGTERM until it returns
		// (tea.go): after that, signal.Ignored no longer tells an
		// ignored SIGINT.
		tea := make(chan os.Signal, 1)
		signal.Notify(tea, syscall.SIGINT, syscall.SIGTERM)
		signal.Stop(tea)
		quit, cancel := quitContext() // as runProgram makes it for Close
		defer cancel()
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGHUP)
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		select {
		case <-cleaned:
			t.Error("a hangup csvless was started to ignore ran the cleanup")
		case <-quit.Done():
			t.Error("a signal csvless was started to ignore ended Close's wait")
		case <-time.After(200 * time.Millisecond):
		}
		// The SIGINT still ignored shows as this child living on.
		if !signal.Ignored(syscall.SIGHUP) {
			t.Error("SIGHUP is no longer ignored")
		}
		return
	}
	cmd := exec.Command("sh", "-c", `trap "" HUP INT; exec "$@"`, "sh",
		os.Args[0], "-test.run=^TestIgnoredSignalsStayIgnored$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), "CSVLESS_IGNORED_SIGNALS_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("the child: %v\n%s", err, out)
	} else if !strings.Contains(string(out), "--- PASS: TestIgnoredSignalsStayIgnored") {
		// -test.run matching nothing exits 0 too (as testenv.Wide checks)
		t.Errorf("the child did not run the test:\n%s", out)
	}
}

// TestQuitContextEndsOnSIGTERM: a SIGTERM while Close waits for a copy
// ends the wait, and csvless lives on to run main's cleanup.
func TestQuitContextEndsOnSIGTERM(t *testing.T) {
	quit, cancel := quitContext()
	defer cancel()
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	select {
	case <-quit.Done():
	case <-time.After(2 * time.Second):
		t.Error("a SIGTERM did not end the context")
	}
}
