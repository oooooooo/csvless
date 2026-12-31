//go:build !windows

package tui

import (
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
)

// suspend gives the terminal back to the shell until it continues csvless
// (fg), as less does on Ctrl-Z.
func suspend() tea.Cmd { return tea.Exec(suspension{}, nil) }

// suspension stops csvless, with the programs its input is piped from, as
// the terminal does on Ctrl-Z when it isn't in raw mode.
//
// tea.Suspend isn't used: it waits to be continued, for ever if it was never
// stopped. The system stops nobody that no shell could continue, such as a
// csvless that is all a tmux window runs.
type suspension struct{}

func (suspension) Run() error {
	continued := make(chan os.Signal, 1)
	signal.Notify(continued, syscall.SIGCONT)
	defer signal.Stop(continued)
	if err := syscall.Kill(0, syscall.SIGTSTP); err != nil {
		return err
	}
	// The signal takes a moment to stop every thread. Time spent stopped
	// ends the wait too.
	select {
	case <-continued:
	case <-time.After(200 * time.Millisecond):
	}
	return nil
}

func (suspension) SetStdin(io.Reader)  {}
func (suspension) SetStdout(io.Writer) {}
func (suspension) SetStderr(io.Writer) {}
