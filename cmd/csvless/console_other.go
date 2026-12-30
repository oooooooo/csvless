//go:build !windows

package main

// readKeysFromConsole does nothing here: Bubble Tea reads the keys from
// /dev/tty when the standard input is redirected, and can stop.
func readKeysFromConsole() {}
