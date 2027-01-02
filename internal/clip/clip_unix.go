//go:build !windows

package clip

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// helper is the clipboard's helper programs, as argv.
type helper struct {
	copy, paste []string
	// base64 marks a helper that takes and prints the text, in UTF-8, as
	// base64 (see windowsHelper).
	base64 bool
	// x11 marks a helper that needs an X server ($DISPLAY).
	x11 bool
}

// errNoHelper is atotto/clipboard's message for a system with none of the
// helpers it knows.
var errNoHelper = errors.New("no clipboard utilities available: install wl-clipboard, xclip, xsel or Termux:API")

// detect finds the helper on first use, as atotto/clipboard does at
// start-up. A variable for tests.
var detect = sync.OnceValues(find)

// find chooses the helper in atotto/clipboard v0.1.4's order: pbcopy on
// macOS; otherwise wl-copy under Wayland, xclip, xsel, Termux's, and last
// Windows' clipboard by powershell.exe (WSL). Where atotto's choices differ
// from Neovim's and Helix's, theirs are followed: xclip and xsel only with
// a display to talk to (WSL with no X server then gets powershell.exe, not
// an xclip that fails), wl-copy told the text is text/plain (left to guess,
// it runs xdg-mime on the text and can offer a cell such as "<html>" as
// HTML), and powershell.exe kept from loading the user's profile, which
// is slow and can print into what it returns.
func find() (*helper, error) {
	if runtime.GOOS == "darwin" {
		return &helper{copy: []string{"pbcopy"}, paste: []string{"pbpaste"}}, nil
	}
	found := func(names ...string) bool {
		for _, n := range names {
			if _, err := exec.LookPath(n); err != nil {
				return false
			}
		}
		return true
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" && found("wl-copy", "wl-paste") {
		return &helper{copy: []string{"wl-copy", "--type", "text/plain"}, paste: []string{"wl-paste", "--no-newline"}}, nil
	}
	display := os.Getenv("DISPLAY") != ""
	for _, h := range []*helper{
		{copy: []string{"xclip", "-in", "-selection", "clipboard"}, paste: []string{"xclip", "-out", "-selection", "clipboard"}, x11: true},
		{copy: []string{"xsel", "--input", "--clipboard"}, paste: []string{"xsel", "--output", "--clipboard"}, x11: true},
		{copy: []string{"termux-clipboard-set"}, paste: []string{"termux-clipboard-get"}},
		windowsHelper(),
	} {
		if (display || !h.x11) && found(h.copy[0], h.paste[0]) {
			return h, nil
		}
	}
	return nil, errNoHelper
}

// windowsHelper is powershell.exe, run from WSL. What it prints is in the
// code page of Windows, CP932 on a Japanese one, and a character that isn't
// there is lost ("?"). So the text goes in base64, as pyperclip reads it,
// with -Raw: Get-Clipboard alone gives lines, and the line breaks are its
// own. clip.exe, which atotto, Neovim and micro copy with, guesses at the
// encoding and rewrites line breaks; Codex uses Set-Clipboard instead, for
// that reason.
func windowsHelper() *helper {
	command := func(script string) []string {
		return []string{"powershell.exe", "-NoProfile", "-NoLogo", "-Command", script}
	}
	return &helper{copy: command(windowsCopy), paste: command(windowsPaste), base64: true}
}

// The messages are csvless's: PowerShell's are in the language and code
// page of Windows. Get-Clipboard gives $null for an image, or nothing at
// all, which is no text to paste.
const (
	windowsCopy = "try { Set-Clipboard -Value ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd()))) -ErrorAction Stop } " +
		"catch { [Console]::Error.Write('could not write the Windows clipboard'); exit 1 }"
	windowsPaste = "try { $t = Get-Clipboard -Raw -ErrorAction Stop } " +
		"catch { [Console]::Error.Write('could not read the Windows clipboard'); exit 1 }; " +
		"if ($null -eq $t) { [Console]::Error.Write('the clipboard has no text'); exit 1 }; " +
		"[Console]::Out.Write([Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($t)))"
)

// Write puts text on the clipboard.
func Write(ctx context.Context, text string) error {
	h, err := detect()
	if err != nil {
		return err
	}
	if h.base64 {
		text = base64.StdEncoding.EncodeToString([]byte(text))
	}
	_, err = run(ctx, h.copy, strings.NewReader(text))
	return err
}

// Read returns the clipboard's text.
func Read(ctx context.Context) (string, error) {
	h, err := detect()
	if err != nil {
		return "", err
	}
	out, err := run(ctx, h.paste, nil)
	if err != nil {
		return "", err
	}
	if h.base64 {
		if out, err = base64.StdEncoding.DecodeString(string(out)); err != nil { // line breaks are skipped
			return "", fmt.Errorf("%s: %w", filepath.Base(h.paste[0]), err)
		}
	}
	return string(out), nil
}

// environ is the helper's environment; nil is csvless's own. pbcopy and
// pbpaste take the text to be in the locale's encoding, so on macOS that is
// UTF-8 whatever the terminal's, as in Neovim.
func environ() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "LC_ALL=") })
	return append(env, "LC_CTYPE=UTF-8")
}

// waitDelay bounds how long run waits, once the helper has exited or been
// killed, for its pipes to close: a child the helper left running could
// hold them open.
const waitDelay = 500 * time.Millisecond

// stderrMax is how much of a helper's stderr an error quotes.
const stderrMax = 4096

// run runs argv: a copy's helper with the text on stdin, or with stdin
// nil a paste's, returning what it printed.
//
// The helper starts a session of its own, as Helix starts its helpers
// (setsid): the terminal's signals are not sent to it, and when ctx ends
// before the helper does, its whole process group is killed, a child
// such as the xclip a wrapper script started included. That holds after
// the helper has exited too, while a child it left holds a pipe run reads.
//
// A child left running after a copy's helper returns, such as the one
// wl-copy and xclip fork to hold the selection, is left alone when the
// copy was made: killing it loses the copy. It is killed when the copy
// was not made (the helper failed, timed out, or exited with text it did
// not take still to write), and always after a paste.
//
// The text goes to the helper through stdin as an io.Reader, so writing
// it never blocks past ctx.
func run(ctx context.Context, argv []string, stdin *strings.Reader) ([]byte, error) {
	output := stdin == nil
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var out bytes.Buffer
	stderr := newStderr(output)
	defer stderr.close()
	cmd.Stderr = stderr.w
	if output {
		cmd.Stdout = &out
	}
	err := cmd.Start()
	if err == nil {
		err = wait(ctx, cmd)
	}
	timedOut := ctx.Err()
	// os/exec drops a write's EPIPE when the helper exits 0. What is left
	// unwritten shows it, but text the pipe took (64KiB on Linux) before
	// the helper exited counts as written, whether it was read or not.
	short := stdin != nil && stdin.Len() > 0
	if cmd.Process != nil && (output || err != nil || timedOut != nil || short) {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	name := filepath.Base(argv[0])
	switch {
	case timedOut != nil:
		if errors.Is(timedOut, context.DeadlineExceeded) {
			return nil, &TimeoutError{Helper: name}
		}
		return nil, timedOut
	case err != nil:
		if msg := stderr.message(err); msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	case short:
		return nil, fmt.Errorf("%s exited with %d of the %d bytes not yet taken", name, stdin.Len(), stdin.Size())
	}
	return out.Bytes(), nil
}

// wait waits for cmd, started. os/exec kills the helper when ctx ends
// before it exits, but not after: then it waits up to WaitDelay more for
// a child left holding a pipe. That child's process group is killed here
// as soon as ctx ends, so a call ends at its deadline.
func wait(ctx context.Context, cmd *exec.Cmd) error {
	pid := cmd.Process.Pid
	waited := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		case <-waited:
		}
	}()
	err := cmd.Wait()
	close(waited)
	<-watched
	return err
}

// helperStderr is where a helper's stderr goes. A paste's is a buffer: the
// paste's helper and its children are killed once it returns. A copy's is
// a file, as Jenkins gives the jobs it leaves running: os/exec copies a
// pipe until every process holding it is gone, and the child wl-copy and
// xclip leave keeps their stderr. A pipe closed once the helper exits
// instead kills that child (SIGPIPE) when it writes to stderr later, and
// the copy with it.
type helperStderr struct {
	w   io.Writer
	buf *bytes.Buffer
	f   *os.File
}

func newStderr(output bool) helperStderr {
	if output {
		buf := new(bytes.Buffer)
		return helperStderr{w: buf, buf: buf}
	}
	f, err := os.CreateTemp("", "csvless-clip-*")
	if err != nil {
		return helperStderr{} // stderr is dropped, as atotto and Helix drop it
	}
	// The open file outlives its name: nothing is left behind if csvless
	// is killed.
	_ = os.Remove(f.Name())
	return helperStderr{w: f, f: f}
}

// message returns what the helper printed to stderr, for a failure err;
// "" for an exit status Neovim would not report either (killed by a
// signal) or when there is nothing.
func (s helperStderr) message(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) && (ee.ExitCode() < 1 || ee.ExitCode() > 127) {
		return ""
	}
	var b []byte
	switch {
	case s.buf != nil:
		b = s.buf.Bytes()
		if len(b) > stderrMax {
			b = b[:stderrMax]
		}
	case s.f != nil:
		// ReadAt leaves the offset alone: a child still running shares it.
		b = make([]byte, stderrMax)
		n, _ := s.f.ReadAt(b, 0)
		b = b[:n]
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func (s helperStderr) close() {
	if s.f != nil {
		_ = s.f.Close()
	}
}
