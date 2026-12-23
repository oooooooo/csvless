package main

import (
	"slices"
	"sync"
)

// hangupCleanups is what a SIGHUP runs before it ends csvless (see
// quitOnHangup), as lazygit's cleanup.OnTermination does: the deferred
// calls that remove such things do not run then.
var hangupCleanups struct {
	sync.Mutex
	fs []*func() // in the order registered; pointers, to find one to remove
}

// onHangup registers f to run if a SIGHUP ends csvless, until the returned
// function is called. f must not depend on the UI, which may be busy or
// running $EDITOR.
func onHangup(f func()) (remove func()) {
	hangupCleanups.Lock()
	defer hangupCleanups.Unlock()
	pf := &f
	hangupCleanups.fs = append(hangupCleanups.fs, pf)
	return func() {
		hangupCleanups.Lock()
		hangupCleanups.fs = slices.DeleteFunc(hangupCleanups.fs, func(p *func()) bool { return p == pf })
		hangupCleanups.Unlock()
	}
}

// runHangupCleanups runs what onHangup registered, the latest first, as
// deferred calls run.
func runHangupCleanups() {
	hangupCleanups.Lock()
	defer hangupCleanups.Unlock()
	for _, f := range slices.Backward(hangupCleanups.fs) {
		(*f)()
	}
	hangupCleanups.fs = nil
}
