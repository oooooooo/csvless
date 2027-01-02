package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"golang.org/x/sys/unix"
)

// TestEditorSignals_Child is csvless on the workbook a test names, as main
// runs it, for that test to drive in a terminal of its own.
func TestEditorSignals_Child(t *testing.T) {
	path := os.Getenv("CSVLESS_EDITOR_SIGNALS_CHILD")
	if path == "" {
		t.Skip("run by the tests below")
	}
	ctx, stop := notifyContext(context.Background(), terminationSignals...)
	err := runXLSXFile(ctx, path, "", false, false, true, true, false)
	if sig := caughtSignal(ctx); sig != nil {
		terminate(sig)
	}
	stop()
	if err != nil {
		t.Error(err)
	}
}

// session is csvless running in a terminal, on a workbook whose A1 and B1
// hold a1 and b1.
type session struct {
	t    *testing.T
	dir  string
	path string
	cmd  *exec.Cmd
	keys *os.File // the terminal's other end

	mu     sync.Mutex
	screen strings.Builder
	exited chan error
}

// startSession starts csvless with an $EDITOR that tells it has started,
// waits for finishEditor, then writes what that was given. ignores is
// whether it lives on through Ctrl-C and Ctrl-\, as vim does.
func startSession(t *testing.T, ignores bool) *session {
	t.Helper()
	dir := t.TempDir()
	s := &session{t: t, dir: dir, path: filepath.Join(dir, "book.xlsx"), exited: make(chan error, 1)}
	xf := excelize.NewFile()
	for cell, v := range map[string]string{"A1": "a1", "B1": "b1"} {
		if err := xf.SetCellStr("Sheet1", cell, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := xf.SaveAs(s.path); err != nil {
		t.Fatal(err)
	}
	trap := ""
	if ignores {
		trap = "trap '' INT QUIT\n"
	}
	editor := filepath.Join(dir, "editor")
	script := "#!/bin/sh\n" + trap + fmt.Sprintf("cd '%s' || exit 1\n", dir) +
		"touch started\nwhile ! [ -e result ]; do sleep 0.02; done\ncat result > \"$1\"\nrm result\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	keys, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no terminal to run in: %v", err)
	}
	n, err := unix.IoctlGetInt(int(keys.Fd()), unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(int(keys.Fd()), unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		err = unix.IoctlSetWinsize(int(keys.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 10, Col: 60})
	}
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.keys = keys
	s.cmd = exec.Command(os.Args[0], "-test.run=^TestEditorSignals_Child$", "-test.count=1")
	s.cmd.Env = append(os.Environ(), "CSVLESS_EDITOR_SIGNALS_CHILD="+s.path, "EDITOR="+editor, "TERM=xterm-256color", "TMPDIR="+dir)
	s.cmd.Stdin, s.cmd.Stdout, s.cmd.Stderr = tty, tty, tty
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = tty.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := keys.Read(buf)
			s.mu.Lock()
			s.screen.Write(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() { s.exited <- s.cmd.Wait() }()
	t.Cleanup(func() {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL) // its own session, the editor included
		_ = keys.Close()
	})
	s.waitScreen("b1")
	return s
}

func (s *session) waitFor(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.t.Fatalf("no %s; the terminal got:\n%q", what, s.screen.String())
		}
	}
}

// waitScreen waits until csvless has drawn text since the last call.
func (s *session) waitScreen(text string) {
	s.t.Helper()
	s.waitFor(fmt.Sprintf("%q on screen", text), func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, after, ok := strings.Cut(s.screen.String(), text)
		if ok {
			s.screen.Reset()
			s.screen.WriteString(after)
		}
		return ok
	})
}

func (s *session) press(keys string) {
	s.t.Helper()
	if _, err := s.keys.WriteString(keys); err != nil {
		s.t.Fatal(err)
	}
}

// openEditor presses v and waits for the editor.
func (s *session) openEditor() {
	s.t.Helper()
	started := filepath.Join(s.dir, "started")
	s.press("v")
	s.waitFor("editor started", func() bool { return os.Remove(started) == nil })
}

// finishEditor has the editor save value and exit.
func (s *session) finishEditor(value string) {
	s.t.Helper()
	tmp := filepath.Join(s.dir, "result.tmp")
	if err := os.WriteFile(tmp, []byte(value), 0o600); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, "result")); err != nil {
		s.t.Fatal(err)
	}
}

// saveAndQuit presses w and q, and checks what A1 and B1 hold then.
func (s *session) saveAndQuit(a1, b1 string) {
	s.t.Helper()
	s.press("w")
	s.waitScreen("saved to")
	s.press("q")
	select {
	case err := <-s.exited:
		if err != nil {
			s.t.Errorf("csvless ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		s.t.Fatal("q did not end csvless")
	}
	xf, err := excelize.OpenFile(s.path)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = xf.Close() }()
	for cell, want := range map[string]string{"A1": a1, "B1": b1} {
		if got, err := xf.GetCellValue("Sheet1", cell); err != nil || got != want {
			s.t.Errorf("%s = %q, %v; want %q", cell, got, err, want)
		}
	}
}

// TestEditorSignals_KeysAreTheEditors: Ctrl-C and Ctrl-\ typed while
// $EDITOR runs are
// for the editor. csvless, which the terminal sends them to as well, ended
// by them and lost every edit not saved yet.
func TestEditorSignals_KeysAreTheEditors(t *testing.T) {
	for name, keys := range map[string]string{
		"Ctrl-C":  "\x03",
		"Ctrl-\\": "\x1c",
		"many":    "\x03\x1c\x03\x03\x1c",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := startSession(t, true)
			s.openEditor()
			s.finishEditor("first")
			s.waitScreen("first")
			s.press("l")
			s.openEditor()
			for _, k := range keys {
				s.press(string(k))
				time.Sleep(50 * time.Millisecond)
			}
			s.finishEditor("second")
			s.waitScreen("second")
			s.saveAndQuit("first", "second")
		})
	}
}

// TestEditorSignals_EditorEndedByCtrlC: an editor that Ctrl-C ends takes
// its own edit with it, and no other. It gets the signal as it would from
// a shell: csvless must not have it start with the signal ignored.
func TestEditorSignals_EditorEndedByCtrlC(t *testing.T) {
	t.Parallel()
	s := startSession(t, false)
	s.openEditor()
	s.finishEditor("first")
	s.waitScreen("first")
	s.press("l")
	s.openEditor()
	s.press("\x03")
	s.waitScreen("edit failed: signal: interrupt")
	s.saveAndQuit("first", "b1")
}

// ended waits for csvless to end by sig.
func (s *session) ended(sig syscall.Signal) {
	s.t.Helper()
	select {
	case err := <-s.exited:
		if ws := s.cmd.ProcessState.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != sig {
			s.t.Errorf("csvless ended with %v, want %v", err, sig)
		}
	case <-time.After(10 * time.Second):
		s.t.Fatalf("%v did not end csvless", sig)
	}
}

// TestEditorSignals_OthersStillEnd: SIGTERM and SIGHUP end csvless once
// the editor has, even after a Ctrl-C it left to the editor.
func TestEditorSignals_OthersStillEnd(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			s := startSession(t, true)
			s.openEditor()
			s.press("\x03")
			time.Sleep(50 * time.Millisecond)
			_ = s.cmd.Process.Signal(sig)
			time.Sleep(50 * time.Millisecond)
			s.finishEditor("x")
			s.ended(sig)
			// The text goes unused; where it is stays in the terminal.
			s.waitScreen("the text of an edit not made is in " + s.dir + "/csvless-cell-")
		})
	}
}

// TestEditorSignals_BackAfterTheEditor: with the editor closed, a SIGINT
// sent to csvless ends it again.
func TestEditorSignals_BackAfterTheEditor(t *testing.T) {
	t.Parallel()
	s := startSession(t, true)
	s.openEditor()
	s.finishEditor("first")
	s.waitScreen("first")
	_ = s.cmd.Process.Signal(os.Interrupt)
	s.ended(syscall.SIGINT)
}
