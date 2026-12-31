//go:build !windows

package tui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

var ctrlZ = tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}

// TestSuspend_CtrlZOnEveryScreen: as in less, Ctrl-Z gives the terminal
// back to the shell wherever it is pressed, and the screen is as it was.
func TestSuspend_CtrlZOnEveryScreen(t *testing.T) {
	for _, keys := range []string{"", "V", "H", "/ab", "?ab", "&ab", "g", "12"} {
		t.Run("after "+keys, func(t *testing.T) {
			m := newTestModel(t, "a,b\n1,2\n3,4\n")
			waitIndexed(t, m)
			m.width, m.height = 60, 12
			for _, r := range keys {
				m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			before := m.View().Content
			_, cmd := m.Update(ctrlZ)
			if !hasExec(cmd) {
				t.Error("Ctrl-Z didn't suspend csvless")
			}
			if after := m.View().Content; after != before {
				t.Errorf("the screen changed:\n%s\nwant:\n%s", after, before)
			}
		})
	}
}

// hasExec reports whether cmd, or a command it batches, hands the terminal
// over. Bubble Tea's message for that is private, so it goes by its name.
func hasExec(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if hasExec(c) {
				return true
			}
		}
	}
	return strings.HasSuffix(fmt.Sprintf("%T", msg), ".execMsg")
}

// startSuspended runs this test in a child that suspends itself.
func startSuspended(t *testing.T, attr *syscall.SysProcAttr) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CSVLESS_SUSPEND_CHILD=1")
	cmd.SysProcAttr = attr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd
}

func suspendChild(t *testing.T) bool {
	if os.Getenv("CSVLESS_SUSPEND_CHILD") != "1" {
		return false
	}
	if err := (suspension{}).Run(); err != nil {
		t.Error(err)
	}
	return true
}

// TestSuspend_StopsAndGoesOn: the process stops, for the shell to go on,
// and runs again when the shell continues it.
func TestSuspend_StopsAndGoesOn(t *testing.T) {
	if suspendChild(t) {
		return
	}
	pid := startSuspended(t, &syscall.SysProcAttr{Setpgid: true}).Process.Pid
	var status syscall.WaitStatus
	wait := func() {
		t.Helper()
		done := time.AfterFunc(20*time.Second, func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		defer done.Stop()
		for {
			if _, err := syscall.Wait4(pid, &status, syscall.WUNTRACED, nil); err != syscall.EINTR {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
		}
	}
	if wait(); !status.Stopped() {
		t.Fatalf("the process didn't stop: status %#x", status)
	}
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	if wait(); !status.Exited() || status.ExitStatus() != 0 {
		t.Errorf("continued, the process didn't go on: status %#x", status)
	}
}

// TestSuspend_WithNoShellGoesOn: started by no shell that could continue
// it, as with `tmux new-session csvless`, the system doesn't stop the
// process, and csvless must not wait for ever to be continued.
func TestSuspend_WithNoShellGoesOn(t *testing.T) {
	if suspendChild(t) {
		return
	}
	cmd := startSuspended(t, &syscall.SysProcAttr{Setsid: true})
	kill := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
	defer kill.Stop()
	if err := cmd.Wait(); err != nil {
		t.Errorf("the process never went on: %v", err)
	}
}
