package main

// quitOnHangup does nothing on Windows, which sends no SIGHUP.
func quitOnHangup() (stop func()) { return func() {} }
