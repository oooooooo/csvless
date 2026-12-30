package tui

import (
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
)

// job is one run of a scan of the whole file: a search, filter, sort or
// profile. Stopping it ends the scan at its next row, as less's ^C, ov's
// cancel keys and csvlens dropping a search do, and drops its result, one
// already on its way too.
type job struct{ stop atomic.Bool }

// stopped reports whether j was told to stop. A nil job never is.
func (j *job) stopped() bool { return j != nil && j.stop.Load() }

// jobKind is a scan that runs once at a time.
type jobKind int

const (
	searchJob jobKind = iota
	filterJob
	sortJob
	sumJob
	jobKinds
)

// The refusals of a second scan while the first runs.
const (
	busySearching = "still searching; Esc stops it"
	busyFiltering = "still filtering; Esc stops it"
	busySorting   = "still sorting; Esc stops it"
	busySumming   = "still summing; Esc stops it"
)

// startJob is a new run of kind.
func (m *Model) startJob(kind jobKind) *job {
	m.stopJob(kind)
	m.jobs[kind] = new(job)
	return m.jobs[kind]
}

// stopJob stops the run of kind, if any, and what the screen says of it.
func (m *Model) stopJob(kind jobKind) {
	if j := m.jobs[kind]; j != nil {
		j.stop.Store(true)
		m.jobs[kind] = nil
	}
	switch kind {
	case searchJob:
		m.searching = false
		m.endBusyNotice(busySearching)
	case filterJob:
		m.filtering = false
		m.endBusyNotice(busyFiltering)
	case sortJob:
		m.sorting = false
		m.endBusyNotice(busySorting)
	case sumJob:
		m.summing = false
		m.endBusyNotice(busySumming)
	}
}

// cancelScans is Esc or Ctrl-C on the grid: it stops every scan, one
// waiting for formulas or for the index to finish as well. What the screen
// showed before the scan stays. A save goes on: it isn't one to give up by
// accident.
func (m *Model) cancelScans() {
	if !m.searching && !m.filtering && !m.sorting && !m.summing && !m.searchPending {
		return
	}
	m.searchPending = false
	for kind := range jobKinds {
		m.stopJob(kind)
	}
	m.setStatus(statusNeutral, "cancelled")
}

// unlessStopped is run, put off by waitForPreview for j, doing nothing if
// j is stopped by then.
func unlessStopped(j *job, run func() tea.Cmd) func() tea.Cmd {
	return func() tea.Cmd {
		if j.stopped() {
			return nil
		}
		return run()
	}
}
