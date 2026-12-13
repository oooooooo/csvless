package main

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
)

// A file name holding terminal commands: OSC 52 sets the clipboard, SGR 8
// hides the text after it.
const hostileName = "bad\x1b]52;c;Zm9v\x07\x1b[8m.xlsx"

func checkNoControls(t *testing.T, where, s string) {
	t.Helper()
	for _, c := range []string{"\x1b", "\x07"} {
		if strings.Contains(s, c) {
			t.Errorf("%s writes %q to the terminal: %q", where, c, s)
		}
	}
	if !strings.Contains(s, `\x1b`) {
		t.Errorf("%s hides the control characters instead of showing them: %q", where, s)
	}
}

// TestErrorMessage_ShowsControlCharactersInFileNames covers the message
// main prints for an error: errors quote file names (an invalid xlsx, a
// missing CSV), and a name holding ESC sequences reached stderr as
// commands the terminal obeyed.
func TestErrorMessage_ShowsControlCharactersInFileNames(t *testing.T) {
	err := &fs.PathError{Op: "open", Path: hostileName, Err: fs.ErrNotExist}
	checkNoControls(t, "errorMessage", errorMessage(err))
}

// TestOpeningNotice_QuotesTheFileName covers the "opening …" line printed
// before a workbook loads, which printed the name as it was.
func TestOpeningNotice_QuotesTheFileName(t *testing.T) {
	checkNoControls(t, "openingNotice", openingNotice(hostileName))
}

// TestFlagOutput_ShowsControlCharacters covers the flag package's own
// messages, which print a mistyped flag name as it was given.
func TestFlagOutput_ShowsControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	w := controlEscaper{&buf}
	if _, err := w.Write([]byte("flag provided but not defined: -\x1b]52;c;Zm9v\x07\nUsage:\n\t-x\n")); err != nil {
		t.Fatal(err)
	}
	checkNoControls(t, "flag output", buf.String())
	if !strings.Contains(buf.String(), "\nUsage:\n\t-x\n") {
		t.Errorf("flag output lost its line breaks or tabs: %q", buf.String())
	}
}
