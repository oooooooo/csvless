package main

import (
	"slices"
	"testing"
)

// TestHangupCleanupsRunLatestFirst: they run as deferred calls do, and one
// removed does not run.
func TestHangupCleanupsRunLatestFirst(t *testing.T) {
	var ran []string
	defer onHangup(func() { ran = append(ran, "first") })()
	removeMiddle := onHangup(func() { ran = append(ran, "removed") })
	defer onHangup(func() { ran = append(ran, "last") })()
	removeMiddle()
	runHangupCleanups()
	if !slices.Equal(ran, []string{"last", "first"}) {
		t.Errorf("ran %q, want [last first]", ran)
	}
	runHangupCleanups()
	if len(ran) != 2 {
		t.Errorf("ran %q after a second run, want nothing more", ran)
	}
}
