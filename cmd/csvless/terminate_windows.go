package main

import "os"

// terminate ends csvless after sig, as lazygit's cleanup package does on
// Windows: it sends nothing but the SIGTERM Go makes of a closed console,
// a logoff or a shutdown, and has no way to end a process by a signal.
func terminate(os.Signal) {
	os.Exit(1)
}
