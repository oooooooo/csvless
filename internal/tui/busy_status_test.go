package tui

import (
	"testing"
	"time"
)

// TestScans_BusyNoticeEndsWithTheScan covers pressing s (or &, S) again
// while the first is still running: "still sorting; please wait" stayed
// in the footer after the sort had finished, saying it was still busy.
func TestScans_BusyNoticeEndsWithTheScan(t *testing.T) {
	m := newTestModel(t, "a\n2\n1\n")
	for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never finished indexing")
		}
	}
	m.indexingDone = true

	sort := m.toggleSort()
	m.toggleSort()
	if m.statusMsg != "still sorting; please wait" {
		t.Fatalf("status = %q, want the busy notice", m.statusMsg)
	}
	m.Update(sort())
	if m.statusMsg == "still sorting; please wait" {
		t.Error("the busy notice stayed after the sort finished")
	}

	sum := m.toggleSum()
	m.toggleSum()
	m.col = 0
	m.Update(sum())
	if m.statusMsg == "still summing; please wait" {
		t.Error("the busy notice stayed after the profile finished")
	}

	filter := m.startFilterScan("2", false, nil)
	m.filtering = true
	m.setStatus(statusNeutral, "still filtering; please wait")
	m.Update(filter())
	if m.statusMsg == "still filtering; please wait" {
		t.Error("the busy notice stayed after the filter finished")
	}
}

// TestScans_BusyNoticeEndsWhenTheScanIsCancelled covers a scan dropped
// rather than finished: a filter changing the rows cancels a sort, whose
// result is then ignored, but "still sorting; please wait" stayed.
func TestScans_BusyNoticeEndsWhenTheScanIsCancelled(t *testing.T) {
	m := newTestModel(t, "a\n2\n1\n")
	for deadline := time.Now().Add(2 * time.Second); !m.file.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never finished indexing")
		}
	}
	m.indexingDone = true

	sort := m.toggleSort()
	filter := m.startFilterScan("2", false, nil)
	m.filtering = true
	m.toggleSort()
	if m.statusMsg != "still sorting; please wait" {
		t.Fatalf("status = %q, want the busy notice", m.statusMsg)
	}
	m.Update(filter())
	m.Update(sort())
	if m.statusMsg == "still sorting; please wait" {
		t.Errorf("the busy notice stayed after the sort was cancelled (sorting = %v)", m.sorting)
	}
}
