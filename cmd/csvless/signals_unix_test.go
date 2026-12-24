//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestIgnoredSignalsStayIgnored: started with SIGHUP ignored (nohup), a
// hangup must not end csvless, nor take the ignore away while it waits in
// Close; and a SIGINT ignored (a job started with &) stays ignored, too.
// The test runs in a child started with both ignored, as nohup and &
// start one: a signal's disposition, once changed, cannot be given back
// to this test process.
func TestIgnoredSignalsStayIgnored(t *testing.T) {
	if os.Getenv("CSVLESS_IGNORED_SIGNALS_CHILD") == "1" {
		ctx, stop := notifyContext(context.Background(), terminationSignals...)
		defer stop()
		// Bubble Tea's Run catches SIGINT and SIGTERM until it returns
		// (tea.go): after that, signal.Ignored no longer tells an
		// ignored SIGINT.
		tea := make(chan os.Signal, 1)
		signal.Notify(tea, syscall.SIGINT, syscall.SIGTERM)
		signal.Stop(tea)
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGHUP)
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		select {
		case <-ctx.Done():
			t.Errorf("a signal csvless was started to ignore ended it: %v", context.Cause(ctx))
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

// TestNotifyContextKeepsTheSignal: a SIGTERM ends the context with the
// signal as its cause, for main to end csvless by once it has cleaned
// up; the cause still matches context.Canceled, as NotifyContext's does.
func TestNotifyContextKeepsTheSignal(t *testing.T) {
	ctx, stop := notifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if sig := caughtSignal(ctx); sig != nil {
		t.Errorf("caughtSignal before any signal = %v, want nil", sig)
	}
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("a SIGTERM did not end the context")
	}
	if sig := caughtSignal(ctx); sig != syscall.SIGTERM {
		t.Errorf("caughtSignal = %v, want SIGTERM", sig)
	}
	if !errors.Is(context.Cause(ctx), context.Canceled) {
		t.Errorf("cause %v does not match context.Canceled", context.Cause(ctx))
	}
}

// TestNotifyContextWithNoSignals: every signal ignored leaves none to
// catch, and Notify with none would catch them all.
func TestNotifyContextWithNoSignals(t *testing.T) {
	ctx, stop := notifyContext(context.Background())
	if ctx.Err() != nil {
		t.Fatal("the context ended at once")
	}
	stop()
	if caughtSignal(ctx) != nil {
		t.Error("stop reads as a signal")
	}
}
