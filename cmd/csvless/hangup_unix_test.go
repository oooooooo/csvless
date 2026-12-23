//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestAnIgnoredHangupStaysIgnored: started with SIGHUP ignored (nohup),
// a hangup cleaned up, the piped input's temp file with it, and csvless
// ran on without it. The test runs in a child started with SIGHUP
// ignored, as nohup starts one: a signal's disposition, once changed,
// cannot be given back to this test process.
func TestAnIgnoredHangupStaysIgnored(t *testing.T) {
	if os.Getenv("CSVLESS_IGNORED_HANGUP_CHILD") == "1" {
		cleaned := make(chan struct{}, 1)
		defer onHangup(func() { cleaned <- struct{}{} })()
		stop := quitOnHangup()
		defer stop()
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGHUP)
		select {
		case <-cleaned:
			t.Error("a hangup csvless was started to ignore ran the cleanup")
		case <-time.After(200 * time.Millisecond):
		}
		return
	}
	cmd := exec.Command("sh", "-c", `trap "" HUP; exec "$@"`, "sh",
		os.Args[0], "-test.run=^TestAnIgnoredHangupStaysIgnored$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), "CSVLESS_IGNORED_HANGUP_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("the child: %v\n%s", err, out)
	} else if !strings.Contains(string(out), "--- PASS: TestAnIgnoredHangupStaysIgnored") {
		// -test.run matching nothing exits 0 too (as testenv.Wide checks)
		t.Errorf("the child did not run the test:\n%s", out)
	}
}
