//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/layout"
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

// TestErrorMessage_XLSXGetsNoPipeHint keeps the pipe hint off workbook
// paths: piped input is always read as CSV, so piping an .xlsx FIFO in
// would show the zip bytes as text instead of opening the workbook.
func TestErrorMessage_XLSXGetsNoPipeHint(t *testing.T) {
	for _, path := range []string{"book.xlsx", "book.xlsm", "BOOK.XLSX"} {
		err := &fs.PathError{Op: "open", Path: path, Err: csvindex.ErrNotRegular}
		got := errorMessage(err)
		if strings.Contains(got, "cat ") || !strings.Contains(got, "can't be read from a pipe") {
			t.Errorf("errorMessage(%s) = %q, want no pipe hint and a note that xlsx can't be piped", path, got)
		}
	}
}

// TestBinary_FIFOPipeHintByExtension passes real .csv and .xlsx FIFOs to
// the built binary: both must fail at startup, the .csv one with the pipe
// hint and the .xlsx one without it. The error belongs on stderr, since
// stdout may be redirected. All of stderr is compared: it also quotes the
// temp dir, which could hold any text a search looks for.
func TestBinary_FIFOPipeHintByExtension(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go toolchain not on PATH: %v", err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "csvless")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// A binary built with coverage (GOFLAGS=-cover) warns on stderr.
	if out, err := exec.CommandContext(ctx, goBin, "build", "-cover=false", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	csvFIFO, xlsxFIFO := filepath.Join(dir, "in.csv"), filepath.Join(dir, "book.xlsx")
	for fifo, want := range map[string]string{
		csvFIFO: "csvless: open " + layout.EscapeControls(csvFIFO, "") +
			": not a regular file (to read it, pipe it in: cat " + shellQuote(csvFIFO) + " | csvless)\n",
		xlsxFIFO: openingNotice(xlsxFIFO) + "\ncsvless: open " + layout.EscapeControls(xlsxFIFO, "") +
			": not a regular file (.xlsx/.xlsm files can't be read from a pipe; pass a regular file)\n",
	} {
		name := filepath.Base(fifo)
		t.Run(name, func(t *testing.T) {
			if err := syscall.Mkfifo(fifo, 0o644); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var stdout, stderr strings.Builder
			cmd := exec.CommandContext(ctx, bin, fifo)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("csvless %s error = %v, want exit code 1; stderr: %q", name, err, stderr.String())
			}
			if stdout.Len() > 0 {
				t.Errorf("csvless %s stdout = %q, want nothing", name, stdout.String())
			}
			if got := stderr.String(); got != want {
				t.Errorf("csvless %s stderr = %q, want %q", name, got, want)
			}
		})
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
