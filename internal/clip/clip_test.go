//go:build !windows

package clip

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// useHelper makes copy and paste run the given shell scripts in place of
// the system's helper.
func useHelper(t *testing.T, copyScript, pasteScript string) {
	t.Helper()
	useHelperArgv(t, &helper{copy: []string{"sh", "-c", copyScript}, paste: []string{"sh", "-c", pasteScript}})
}

// useHelperArgv makes copy and paste run h in place of the system's helper.
func useHelperArgv(t *testing.T, h *helper) {
	t.Helper()
	old := detect
	detect = func() (*helper, error) { return h, nil }
	t.Cleanup(func() { detect = old })
}

func TestWriteAndRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "board")
	useHelper(t, "cat > "+file, "cat "+file)
	ctx := context.Background()
	if err := Write(ctx, "a\nb"); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(ctx); err != nil || got != "a\nb" {
		t.Errorf("Read = %q, %v", got, err)
	}
}

func TestHelperFailureIsReported(t *testing.T) {
	useHelper(t, "echo cannot open display >&2; exit 3", "echo no display >&2; exit 1")
	if err := Write(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "cannot open display") {
		t.Errorf("Write: %v, want the helper's message", err)
	}
	if _, err := Read(context.Background()); err == nil || !strings.Contains(err.Error(), "no display") {
		t.Errorf("Read: %v, want the helper's message", err)
	}
}

// TestACopyHelpersMessageDoesNotWaitForItsChild: the child wl-copy and
// xclip leave holding the selection keeps the stderr they were given. Read
// through a pipe, a copy's message waited for that child (until
// waitDelay); stderr goes to a file instead, as Jenkins does for the jobs
// it leaves running. Neovim shows the message for an exit status of 1 to
// 127, as here.
func TestACopyHelpersMessageDoesNotWaitForItsChild(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "(sleep 2 & echo $! > "+dir+"/child); echo no seat >&2; exit 1", "")
	start := time.Now()
	err := Write(context.Background(), "x")
	if took := time.Since(start); took >= waitDelay {
		t.Errorf("Write took %v, waiting for the child", took)
	}
	if err == nil || !strings.Contains(err.Error(), "no seat") {
		t.Errorf("Write: %v, want the helper's message", err)
	}
	waitGone(t, "child", readPid(t, filepath.Join(dir, "child")))
}

// TestACopyThatFailsKillsTheHelpersChild: a child is left running only
// when the copy it holds was made. A helper that failed, or never took all
// of the text, leaves nothing worth keeping.
func TestACopyThatFailsKillsTheHelpersChild(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"exit status", "exit 1"},
		// Takes one byte and exits 0: os/exec drops the EPIPE of the rest.
		{"text not taken", "dd bs=1 count=1 > /dev/null 2>&1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			useHelper(t, "(sleep 30 < /dev/null > /dev/null 2>&1 & echo $! > "+dir+"/child); "+tc.script, "")
			if err := Write(context.Background(), strings.Repeat("x", 1<<20)); err == nil {
				t.Error("Write: no error")
			}
			waitGone(t, "child", readPid(t, filepath.Join(dir, "child")))
		})
	}
}

// TestACopyWhoseChildHoldsStdinIsGivenUpOn: a helper that returns while a
// child it left holds the text's pipe unread kept Write waiting until
// waitDelay, past the deadline, and the child ran on.
func TestACopyWhoseChildHoldsStdinIsGivenUpOn(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "exec 3<&0; sleep 30 <&3 & echo $! > "+dir+"/child; exit 0", "")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := Write(ctx, strings.Repeat("x", 1<<20)); err == nil {
		t.Error("Write: no error")
	}
	waitGone(t, "child", readPid(t, filepath.Join(dir, "child")))
}

// TestAPasteKeepsItsDeadline: a paste helper that returned, leaving a
// child to print later, made Read wait past its deadline, and what the
// child printed then came back as the clipboard.
func TestAPasteKeepsItsDeadline(t *testing.T) {
	useHelper(t, "", "(sleep 1; printf late) & exit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := Read(ctx)
	if took := time.Since(start); took > 200*time.Millisecond+waitDelay/2 {
		t.Errorf("Read took %v, past its deadline", took)
	}
	var te *TimeoutError
	if !errors.As(err, &te) || got != "" {
		t.Errorf("Read = %q, %v; want a TimeoutError", got, err)
	}
}

// TestAHelperThatHangsIsGivenUpOnAndKilled is issue #3: a helper that
// never returns held up the screen, and q and SIGTERM with it. Now the
// call ends at the context's deadline with a TimeoutError, and the helper
// and any child it started are killed.
func TestAHelperThatHangsIsGivenUpOnAndKilled(t *testing.T) {
	dir := t.TempDir()
	// The helper starts a child, as a shell script wrapping xclip does,
	// and both write their pids for the test to look for afterwards.
	script := "sleep 30 & echo $! > " + dir + "/child; echo $$ > " + dir + "/parent; wait"
	for _, tc := range []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"write", func(ctx context.Context) error { return Write(ctx, strings.Repeat("x", 1<<20)) }},
		{"read", func(ctx context.Context) error { _, err := Read(ctx); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useHelper(t, script, script)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			err := tc.call(ctx)
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("returned after %v, want soon after the deadline", took)
			}
			var te *TimeoutError
			if !errors.As(err, &te) || te.Helper != "sh" {
				t.Errorf("err = %v, want a TimeoutError naming sh", err)
			}
			for _, who := range []string{"parent", "child"} {
				waitGone(t, who, readPid(t, filepath.Join(dir, who)))
			}
		})
	}
}

// TestCancelKillsTheHelper: a context canceled, as at quit, ends the call
// and the helper, and the error is the context's, not a timeout.
func TestCancelKillsTheHelper(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "echo $$ > "+dir+"/parent; exec sleep 30", "")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for readPidOK(filepath.Join(dir, "parent")) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	err := Write(ctx, "x")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	var te *TimeoutError
	if errors.As(err, &te) {
		t.Errorf("err = %v, a cancel is not a timeout", err)
	}
	waitGone(t, "helper", readPid(t, filepath.Join(dir, "parent")))
}

// TestAHelperLeftRunningKeepsTheCopy: a helper such as xclip or wl-copy
// forks a child that holds the selection and returns; that child must
// outlive the call, or the copy is lost.
func TestAHelperLeftRunningKeepsTheCopy(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "(sleep 2 < /dev/null > /dev/null 2>&1 & echo $! > "+dir+"/child)", "")
	if err := Write(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	pid := readPid(t, filepath.Join(dir, "child"))
	time.Sleep(100 * time.Millisecond) // for a kill to land, if one was sent
	if syscall.Kill(pid, 0) != nil || zombie(pid) {
		t.Error("the helper's child was killed")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// TestDetect follows Neovim's and Helix's choices where atotto's differ:
// X11's helpers only with a display to talk to (WSL with no X server then
// gets clip.exe), wl-copy told the text is text, and powershell.exe kept
// from loading the user's profile.
func TestDetect(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"wl-copy", "wl-paste", "xclip", "clip.exe", "powershell.exe"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	if runtime.GOOS == "darwin" {
		if h, err := find(); err != nil || h.copy[0] != "pbcopy" {
			t.Errorf("find = %v, %v; want pbcopy on macOS", h, err)
		}
		return
	}
	for _, tc := range []struct {
		wayland, display string
		copy, paste      []string
	}{
		{"wayland-0", "", []string{"wl-copy", "--type", "text/plain"}, []string{"wl-paste", "--no-newline"}},
		{"", ":0", []string{"xclip", "-in", "-selection", "clipboard"}, []string{"xclip", "-out", "-selection", "clipboard"}},
		{"", "", []string{"clip.exe"}, []string{"powershell.exe", "-NoProfile", "-NoLogo", "-Command", "Get-Clipboard"}},
	} {
		t.Setenv("WAYLAND_DISPLAY", tc.wayland)
		t.Setenv("DISPLAY", tc.display)
		h, err := find()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(h.copy, tc.copy) || !slices.Equal(h.paste, tc.paste) {
			t.Errorf("WAYLAND_DISPLAY=%q DISPLAY=%q: %q / %q, want %q / %q", tc.wayland, tc.display, h.copy, h.paste, tc.copy, tc.paste)
		}
	}
}

func readPidOK(path string) int {
	b, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(string(b), "\n") {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if pid := readPidOK(path); pid > 0 {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pid in %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitGone fails the test if process pid is still running after a
// moment. A zombie counts as gone: it runs nothing.
func waitGone(t *testing.T, who string, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil && !zombie(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("the %s (pid %d) is still running", who, pid)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func zombie(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] == 'Z'
}

// TestAPasteHelpersChildIsKilled: a paste helper that returned but left a
// child holding its output ran on after csvless gave up on the pipe.
func TestAPasteHelpersChildIsKilled(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "", "sleep 30 & echo $! > "+dir+"/child; exit 0")
	start := time.Now()
	if _, err := Read(context.Background()); err != nil {
		t.Logf("Read: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("Read took %v", took)
	}
	waitGone(t, "child", readPid(t, filepath.Join(dir, "child")))
}

// TestAPasteHelperThatCantStartIsAnError: one that never started has no
// process group to kill; asking for it panicked.
func TestAPasteHelperThatCantStartIsAnError(t *testing.T) {
	h := &helper{paste: []string{filepath.Join(t.TempDir(), "missing")}}
	useHelperArgv(t, h)
	if _, err := Read(context.Background()); err == nil {
		t.Error("Read of a missing helper: no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.paste = []string{"true"}
	if _, err := Read(ctx); err == nil {
		t.Error("Read with an ended context: no error")
	}
}

// TestKillRunningKillsAHelperStillRunning: a SIGHUP ends csvless without
// Close, and the helper, in a session of its own, ran on.
func TestKillRunningKillsAHelperStillRunning(t *testing.T) {
	resetEnding(t)
	dir := t.TempDir()
	useHelper(t, "(sleep 30 < /dev/null > /dev/null 2>&1 & echo $! > "+dir+"/child); echo $$ > "+dir+"/helper; sleep 30", "")
	done := make(chan error, 1)
	go func() { done <- Write(context.Background(), "x") }()
	helper := readPid(t, filepath.Join(dir, "helper"))
	child := readPid(t, filepath.Join(dir, "child"))
	KillRunning()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Write: no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Write did not return within 5s of KillRunning")
	}
	waitGone(t, "helper", helper)
	waitGone(t, "child", child)
}

// TestKillRunningLeavesACopysChild: the child a copy's helper leaves to
// serve the clipboard (wl-copy, xclip) holds the copy once Write returns.
func TestKillRunningLeavesACopysChild(t *testing.T) {
	resetEnding(t)
	dir := t.TempDir()
	useHelper(t, "(sleep 30 < /dev/null > /dev/null 2>&1 & echo $! > "+dir+"/child); cat > /dev/null", "")
	if err := Write(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	child := readPid(t, filepath.Join(dir, "child"))
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	KillRunning()
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(child, 0); err != nil || zombie(child) {
		t.Errorf("the copy's child is gone after KillRunning (%v)", err)
	}
}

// TestNoHelperStartsAfterKillRunning: one started after the sweep would
// outlive csvless.
func TestNoHelperStartsAfterKillRunning(t *testing.T) {
	resetEnding(t)
	dir := t.TempDir()
	useHelper(t, "echo started > "+dir+"/started; cat > /dev/null", "")
	KillRunning()
	if err := Write(context.Background(), "x"); !errors.Is(err, errEnding) {
		t.Errorf("Write = %v, want errEnding", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
		t.Error("the helper started")
	}
}

// resetEnding lets the tests after this one start helpers again.
func resetEnding(t *testing.T) {
	t.Cleanup(func() {
		running.Lock()
		running.ended = false
		running.Unlock()
	})
}

// TestAHelperStartedDuringKillRunningIsKilled: one that started as the
// sweep ran was not in its list yet, and outlived csvless. The sweep now
// waits for it to be recorded.
func TestAHelperStartedDuringKillRunningIsKilled(t *testing.T) {
	resetEnding(t)
	dir := t.TempDir()
	useHelper(t, "echo $$ > "+dir+"/helper; sleep 30", "")
	swept := make(chan struct{})
	old := started
	started = func() { // the sweep comes between the start and the record
		go func() { KillRunning(); close(swept) }()
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() { started = old })
	done := make(chan error, 1)
	go func() { done <- Write(context.Background(), "x") }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Write: no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Write did not return within 5s: the helper ran on")
	}
	<-swept
	if pid := readPidOK(filepath.Join(dir, "helper")); pid > 0 {
		waitGone(t, "helper", pid)
	}
}
