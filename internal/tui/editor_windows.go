package tui

import (
	"os/exec"
	"strings"

	"golang.org/x/sys/windows"
)

// defaultEditor is Windows 11's editor for the terminal (less runs "edit"
// too), or, where there is none, notepad, as in ov. It is "" on a Windows
// 11 without edit: Notepad there keeps its files in one window, and may
// end while the file is still open, so csvless would read it too early.
func defaultEditor() string {
	if _, err := exec.LookPath("edit"); err == nil {
		return "edit"
	}
	if windowsBuild() >= 22000 { // Windows 11
		return ""
	}
	return "notepad"
}

// windowsBuild is buildNumber, for tests to replace.
var windowsBuild = buildNumber

func buildNumber() uint32 { return windows.RtlGetVersion().BuildNumber }

// splitEditor splits an $EDITOR value as Windows splits a command line, so
// a path with spaces can be quoted. One that is a program as it stands
// needs no quotes.
func splitEditor(spec string) []string {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}
	if _, err := exec.LookPath(spec); err == nil {
		return []string{spec}
	}
	fields, err := windows.DecomposeCommandLine(spec)
	if err != nil {
		return strings.Fields(spec)
	}
	return fields
}
