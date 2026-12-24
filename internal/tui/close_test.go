package tui

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// TestClose_WaitsForASaveUnderWay: a signal ends the program without
// waiting for a save's Cmd, and the save's temp file (and an xlsx save's
// workbook, with excelize's temp files) was left behind as csvless ended.
// Close now waits for it.
func TestClose_WaitsForASaveUnderWay(t *testing.T) {
	m := newTestModel(t, "a\n1\n")
	if !m.saves.begin() { // as a save Cmd does as it starts
		t.Fatal("a save could not start")
	}
	closed := make(chan struct{})
	go func() {
		m.closeForTest()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned with a save under way")
	case <-time.After(100 * time.Millisecond):
	}
	m.saves.end()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return once the save ended")
	}
}

// TestClose_RefusesASaveAfterIt: a save Cmd Bubble Tea starts as it ends
// must not write after Close, once the file it reads is closed.
func TestClose_RefusesASaveAfterIt(t *testing.T) {
	path, m := newTestModelAt(t, "data.csv", "a\n1\n")
	m.overlay.Set(0, 0, "2")
	cmd, _ := m.startSaveOrPrompt()
	if cmd == nil {
		t.Fatal("w started no save")
	}
	m.closeForTest()
	msg, ok := cmd().(saveResultMsg)
	if !ok || !errors.Is(msg.err, errSessionEnding) {
		t.Errorf("the save after Close = %#v, want errSessionEnding", msg)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "a\n1\n" {
		t.Errorf("the file holds %q, %v; want it unchanged", b, err)
	}
}

// TestClose_RemovesTheEditorsTempFile: a signal ends the program while
// $EDITOR runs, and its result, whose callback removes the temp file, is
// dropped.
func TestClose_RemovesTheEditorsTempFile(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m := newTestModel(t, "a\n1\n")
	if cmd := m.startExternalEdit(); cmd == nil {
		t.Fatal("v started no editor")
	}
	path := m.editPath
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the temp file: %v", err)
	}
	m.Close(context.Background())
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file is still there after Close (%v)", err)
	}
}
