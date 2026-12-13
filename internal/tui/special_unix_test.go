//go:build unix

package tui

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

func mkfifo(t *testing.T) string {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "out.csv")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	return fifo
}

func stillFIFO(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("%s is no longer a FIFO (info=%v, err=%v)", path, info, err)
	}
}

// TestStartSave_RefusesWhatIsNotARegularFile covers a save whose path is a
// FIFO: the save renamed its temp file over it, so the FIFO became a
// regular file. The save now fails and leaves it alone.
func TestStartSave_RefusesWhatIsNotARegularFile(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	fifo := mkfifo(t)
	msg := m.startSave(fifo)().(saveResultMsg)
	if !errors.Is(msg.err, csvindex.ErrNotRegular) {
		t.Errorf("save err = %v, want csvindex.ErrNotRegular", msg.err)
	}
	stillFIFO(t, fifo)
}

// TestSavePrompt_RefusesWhatIsNotARegularFile covers "w" on piped input
// given a FIFO's path: it asked whether to overwrite it, and "y" replaced
// the FIFO. It now says the path isn't a regular file instead of asking.
func TestSavePrompt_RefusesWhatIsNotARegularFile(t *testing.T) {
	m := newTestStdinModel(t, "h\na\n")
	fifo := mkfifo(t)
	if cmd := saveVia(m, fifo); cmd != nil {
		t.Fatal("a save started")
	}
	if m.mode != modeNormal || m.statusKind != statusError {
		t.Errorf("mode = %v, status %q (kind %v); want back to normal with an error", m.mode, m.statusMsg, m.statusKind)
	}
	stillFIFO(t, fifo)
}
