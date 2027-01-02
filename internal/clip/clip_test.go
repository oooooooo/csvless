//go:build !windows

package clip

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for readPidOK(filepath.Join(dir, "child")) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond) // for the helper to return
		cancel()
	}()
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
			// Long enough for the helper to write both pids first.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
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
// outlive the call, or the copy is lost. The helper takes the text first,
// as they do: one that returns without it can be gone before the text is
// written, which is a copy that failed.
func TestAHelperLeftRunningKeepsTheCopy(t *testing.T) {
	dir := t.TempDir()
	useHelper(t, "cat > /dev/null; (sleep 30 < /dev/null > /dev/null 2>&1 & echo $! > "+dir+"/child)", "")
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
// gets powershell.exe), wl-copy told the text is text, and powershell.exe kept
// from loading the user's profile.
func TestDetect(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"wl-copy", "wl-paste", "xclip", "powershell.exe"} {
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
		{"", "", []string{"powershell.exe", "-NoProfile", "-NoLogo", "-Command", windowsCopy}, []string{"powershell.exe", "-NoProfile", "-NoLogo", "-Command", windowsPaste}},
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

// awkwardTexts are what powershell.exe's own output and clip.exe changed:
// the code page of a Japanese Windows has no "é" or emoji, and line breaks
// were rewritten or dropped.
var awkwardTexts = []string{"", "a", "Bush hid the facts", "日本語", "é😀", "a\nb", "a\r\nb\n", "\n", " x\t", "'\"$a`", "\ufeffx", strings.Repeat("品名,数量\n", 20000)}

// TestWindowsClipboardFromWSL runs what powershell.exe is given, with its
// clipboard commands replaced by ones that keep the text in a file as
// UTF-16: the user's clipboard isn't touched.
func TestWindowsClipboardFromWSL(t *testing.T) {
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("not in WSL")
	}
	dir := t.TempDir()
	out, err := exec.Command("wslpath", "-w", dir).Output()
	if err != nil {
		t.Skip(err)
	}
	file := strings.TrimSpace(string(out)) + `\board`
	stand := "function Set-Clipboard($Value) { [IO.File]::WriteAllText('" + file + "', $Value, [Text.Encoding]::Unicode) }; " +
		"function Get-Clipboard([switch]$Raw) { if (-not $Raw) { throw 'not raw' }; [IO.File]::ReadAllText('" + file + "', [Text.Encoding]::Unicode) }; "
	h := windowsHelper()
	h.copy[len(h.copy)-1] = stand + h.copy[len(h.copy)-1]
	h.paste[len(h.paste)-1] = stand + h.paste[len(h.paste)-1]
	useHelperArgv(t, h)
	// WSL itself fails to start a Windows program now and then, on a busy
	// machine.
	skipIfWSLFailed := func(err error) {
		if err != nil && strings.Contains(err.Error(), "UtilAcceptVsock") {
			t.Skip(err)
		}
	}
	for _, text := range []string{"", "Bush hid the facts", strings.Join(awkwardTexts, "|")} { // each starts two programs
		err := Write(context.Background(), text)
		skipIfWSLFailed(err)
		if err != nil {
			t.Fatalf("%.20q: Write: %v", text, err)
		}
		got, err := Read(context.Background())
		skipIfWSLFailed(err)
		if err != nil || got != text {
			t.Errorf("Read = %.40q, %v; want %.40q", got, err, text)
		}
	}

	// An image, or nothing: an empty cell would take the place of the text
	// there.
	for name, get := range map[string]string{"no text": "$null", "could not read": "throw 'in use'"} {
		h.paste[len(h.paste)-1] = "function Get-Clipboard([switch]$Raw) { " + get + " }; " + windowsPaste
		got, err := Read(context.Background())
		skipIfWSLFailed(err)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Read = %q, %v; want an error with %q", got, err, name)
		}
	}
	h.copy[len(h.copy)-1] = "function Set-Clipboard($Value) { throw 'in use' }; " + windowsCopy
	err = Write(context.Background(), "x")
	skipIfWSLFailed(err)
	if err == nil || !strings.Contains(err.Error(), "could not write") {
		t.Errorf("Write: %v", err)
	}
}

// TestBase64Helper is the same exchange with a stand-in for the helper,
// for where there is no powershell.exe.
func TestBase64Helper(t *testing.T) {
	file := filepath.Join(t.TempDir(), "board")
	h := &helper{copy: []string{"sh", "-c", "cat > " + file}, paste: []string{"sh", "-c", "cat " + file + "; printf '\\r\\n'"}, base64: true}
	useHelperArgv(t, h)
	for _, text := range awkwardTexts {
		if err := Write(context.Background(), text); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(file); strings.Trim(string(b), "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=") != "" {
			t.Errorf("%.20q went as %.40q", text, b)
		}
		if got, err := Read(context.Background()); err != nil || got != text {
			t.Errorf("Read = %.40q, %v; want %.40q", got, err, text)
		}
	}
	h.paste = []string{"echo", "Get-Clipboard: no"}
	if got, err := Read(context.Background()); err == nil {
		t.Errorf("Read of what isn't base64 = %q", got)
	}
}
