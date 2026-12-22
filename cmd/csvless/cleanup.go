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
	next int
	fs   map[int]func()
}

// onHangup registers f to run if a SIGHUP ends csvless, until the returned
// function is called. f must not depend on the UI, which may be busy or
// running $EDITOR.
func onHangup(f func()) (remove func()) {
	hangupCleanups.Lock()
	defer hangupCleanups.Unlock()
	if hangupCleanups.fs == nil {
		hangupCleanups.fs = map[int]func(){}
	}
	id := hangupCleanups.next
	hangupCleanups.next++
	hangupCleanups.fs[id] = f
	return func() {
		hangupCleanups.Lock()
		delete(hangupCleanups.fs, id)
		hangupCleanups.Unlock()
	}
}

// runHangupCleanups runs what onHangup registered, the latest first, as
// deferred calls run.
func runHangupCleanups() {
	hangupCleanups.Lock()
	defer hangupCleanups.Unlock()
	ids := make([]int, 0, len(hangupCleanups.fs))
	for id := range hangupCleanups.fs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range slices.Backward(ids) {
		hangupCleanups.fs[id]()
	}
	clear(hangupCleanups.fs)
}
