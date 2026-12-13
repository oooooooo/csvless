//go:build unix

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestSelectPaths_RejectsWhatIsNotARegularFile covers a FIFO or directory
// among several files. Files after the first open only when switched to,
// so a FIFO nobody writes to there hung the session once reached (q
// included). It is now refused before the viewer starts.
func TestSelectPaths_RejectsWhatIsNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	first := touch(t, filepath.Join(dir, "a.csv"))
	fifo := filepath.Join(dir, "b.csv")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	for name, second := range map[string]string{"fifo": fifo, "directory": dir} {
		t.Run(name, func(t *testing.T) {
			_, err := selectPaths([]string{first, second}, "")
			if !errors.Is(err, csvindex.ErrNotRegular) {
				t.Errorf("err = %v, want csvindex.ErrNotRegular", err)
			}
		})
	}
}

// TestErrorMessage_SuggestsPipingASpecialFile covers the message for a
// path that isn't a regular file: it now says how to read it instead.
func TestErrorMessage_SuggestsPipingASpecialFile(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &fs.PathError{Op: "open", Path: "in.fifo", Err: csvindex.ErrNotRegular})
	if got := errorMessage(err); !strings.Contains(got, "cat in.fifo | csvless") {
		t.Errorf("errorMessage = %q, want a hint to pipe it", got)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"in.fifo":     "in.fifo",
		"my file.csv": "'my file.csv'",
		"it's.csv":    `'it'\''s.csv'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestErrorMessage_DirectoryGetsNoPipeHint keeps the pipe hint to what a
// pipe can read: cat can't read a directory, so suggesting it would mislead.
func TestErrorMessage_DirectoryGetsNoPipeHint(t *testing.T) {
	dir := t.TempDir()
	_, err := selectPaths([]string{touch(t, filepath.Join(dir, "a.csv")), dir}, "")
	if err == nil {
		t.Fatal("a directory was accepted")
	}
	got := errorMessage(err)
	if strings.Contains(got, "cat ") || !strings.Contains(got, "is a directory") {
		t.Errorf("errorMessage = %q, want \"is a directory\" and no pipe hint", got)
	}
}

// TestErrorMessage_PipeHintKeepsADashNameAFile covers a FIFO named like an
// option: the hint said "cat -n | csvless", which cat reads as its -n flag
// and then waits on stdin. A relative name starting with "-" now gets "./".
func TestErrorMessage_PipeHintKeepsADashNameAFile(t *testing.T) {
	err := &fs.PathError{Op: "open", Path: "-n", Err: csvindex.ErrNotRegular}
	if got := errorMessage(err); !strings.Contains(got, "cat ./-n | csvless") {
		t.Errorf("errorMessage = %q, want the hint to name ./-n", got)
	}
}

// TestShellQuote_ControlCharactersStayACommand covers the pipe hint for a
// name holding control characters: escaping them for the terminal inside
// single quotes gave a command that names a different file. $'...' quoting
// writes them as escapes the shell turns back into the same bytes.
func TestShellQuote_ControlCharactersStayACommand(t *testing.T) {
	if got, want := shellQuote("in\x1b[8m.fifo"), `$'in\x1b[8m.fifo'`; got != want {
		t.Errorf("shellQuote = %s, want %s", got, want)
	}
	if got, want := shellQuote("it's\x07"), `$'it\'s\x07'`; got != want {
		t.Errorf("shellQuote = %s, want %s", got, want)
	}
}

// TestShellQuote_EscapesBytesNotCodePoints covers a name holding a
// right-to-left override: written as \u202e, bash under LC_ALL=C did not
// turn it back into the name and zsh refused it. Its UTF-8 bytes as \xNN
// work in every locale.
func TestShellQuote_EscapesBytesNotCodePoints(t *testing.T) {
	if got, want := shellQuote("a\u202eb"), `$'a\xe2\x80\xaeb'`; got != want {
		t.Errorf("shellQuote = %s, want %s", got, want)
	}
}
