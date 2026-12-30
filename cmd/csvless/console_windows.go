package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// readKeysFromConsole makes the console the standard input when that is
// redirected (piped input, or "csvless a.csv < x"), as less reads its keys
// from CONIN$. Bubble Tea would open the console itself, but it can stop
// reading only a console that is the standard input: with any other, q left
// csvless waiting for one more key, the keys typed into $EDITOR went to
// csvless, and a new window size was never noticed.
//
// If there is no console, the input is left as it is, for Bubble Tea to
// report.
func readKeysFromConsole() {
	var mode uint32
	if windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil {
		return
	}
	// Written to as well as read: setting its mode needs that.
	console, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return
	}
	if windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(console.Fd())) != nil {
		_ = console.Close()
		return
	}
	os.Stdin = console
}
