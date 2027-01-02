package tui

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/oooooooo/csvless/internal/sortview"
)

var cancelKeys = map[string]tea.KeyPressMsg{
	"Esc":    {Code: tea.KeyEscape},
	"Ctrl-C": {Code: 'c', Mod: tea.ModCtrl},
}

// scans are the ways to start each scan: the keys, what the footer says
// while it runs, and whether its result is on screen.
var scans = []struct {
	name, running string
	start         func(m *Model) tea.Cmd
	shows         func(m *Model) bool
}{
	{"search", "searching...", func(m *Model) tea.Cmd { return typed(m, "/", "c") }, func(m *Model) bool { return m.row != 0 }},
	{"next match", "searching...", func(m *Model) tea.Cmd {
		m.searchQuery, m.searchForward = "c", true
		m.searchRe, _ = m.compileSearchPattern("c")
		return m.press("n")
	}, func(m *Model) bool { return m.row != 0 }},
	{"filter", "filtering...", func(m *Model) tea.Cmd { return typed(m, "&", "a") }, func(m *Model) bool { return m.filterQuery == "a" }},
	{"sort", "sorting...", func(m *Model) tea.Cmd { return m.press("s") }, func(m *Model) bool { return m.sortCol >= 0 }},
	{"profile", "summing...", func(m *Model) tea.Cmd { return m.press("S") }, func(m *Model) bool { return m.sumCol >= 0 }},
}

func (m *Model) press(k string) tea.Cmd {
	_, cmd := m.Update(key(k))
	return cmd
}

func typed(m *Model, prompt, text string) tea.Cmd {
	m.press(prompt)
	m.input.SetValue("")
	typeKeys(m, text)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return cmd
}

func scanModel(t *testing.T) *Model {
	t.Helper()
	m := newTestModel(t, "h\na\nb\nc\na\n")
	waitIndexed(t, m)
	m.indexingDone = true
	m.width, m.height = 100, 10
	return m
}

// TestCancel_StopsEachScan: before the scan runs, and with its result
// already on the way. Either way what was on screen stays, and the same
// scan can be started again, whose result the old one's doesn't spoil.
func TestCancel_StopsEachScan(t *testing.T) {
	for _, scan := range scans {
		for name, k := range cancelKeys {
			for _, finished := range []bool{false, true} {
				m := scanModel(t)
				before := stripANSI(strings.Join(screenLines(m)[:5], "\n"))
				cmd := scan.start(m)
				if got := bottomLine(m); !strings.Contains(got, scan.running) {
					t.Fatalf("%s: the footer is %q, want %q", scan.name, got, scan.running)
				}
				var result tea.Msg
				if finished {
					result = cmd()
				}
				m.Update(k)
				if got := bottomLine(m); strings.Contains(got, scan.running) || !strings.Contains(got, "cancelled") {
					t.Errorf("%s, %s: the footer is %q", scan.name, name, got)
				}
				again := scan.start(m)
				if again == nil {
					t.Fatalf("%s, %s: refused after the cancel: %q", scan.name, name, m.statusMsg)
				}
				if !finished {
					result = cmd()
				}
				m.Update(result)
				if got := stripANSI(strings.Join(screenLines(m)[:5], "\n")); scan.shows(m) || got != before {
					t.Errorf("%s, %s, finished %v: the cancelled result is on screen:\n%s", scan.name, name, finished, got)
				}
				if got := bottomLine(m); !strings.Contains(got, scan.running) {
					t.Errorf("%s, %s, finished %v: the old result ended the new scan: %q", scan.name, name, finished, got)
				}
				m.Update(again())
				if !scan.shows(m) || strings.Contains(bottomLine(m), scan.running) {
					t.Errorf("%s, %s: started again, its result isn't on screen: %q", scan.name, name, bottomLine(m))
				}
			}
		}
	}
}

func bottomLine(m *Model) string {
	lines := strings.Split(stripANSI(m.View().Content), "\n")
	return lines[len(lines)-1]
}

// TestCancel_KeepsTheFilterBefore: the rows go on being those of the
// filter already on, and of its sort.
func TestCancel_KeepsTheFilterBefore(t *testing.T) {
	m := scanModel(t)
	m.Update(typed(m, "&", "a")())
	m.Update(m.press("s")())
	cmd := typed(m, "&", "b")
	m.Update(cancelKeys["Esc"])
	m.Update(cmd())
	if m.filterQuery != "a" || m.dataRowCount() != 2 || m.sortCol != 0 {
		t.Errorf("filter %q of %d rows, sorted by %d", m.filterQuery, m.dataRowCount(), m.sortCol)
	}
}

// TestScans_StopReading: a stopped scan reads no more rows.
func TestScans_StopReading(t *testing.T) {
	m := scanModel(t)
	stopped := new(job)
	stopped.stop.Store(true)
	re, _ := m.compileSearchPattern("a")
	edited, _ := m.scanEdits()
	if row, _, _ := findMatch(stopped, m.file, edited, 4, m.order, 1, re, "a", true, true, 0, 0); row != -1 {
		t.Errorf("the search went on to row %d", row)
	}
	if rows := filterRows(stopped, m.file, edited, cellNumbers{}, 4, 1, "a", false, nil); len(rows) != 0 {
		t.Errorf("the filter went on: %v", rows)
	}
	if keys := extractSortKeys(stopped, new(atomic.Bool), m.file, edited, cellNumbers{}, nil, 4, 0, 1); strings.Join(keys, "") != "" {
		t.Errorf("the sort went on: %q", keys)
	}
	if sum := computeSum(stopped, maxProfileRoom, m.file, edited, cellNumbers{}, nil, 4, 0, 1); sum.nonNull != 0 {
		t.Errorf("the profile went on: %+v", sum)
	}
}

// TestScans_StopWhenTheRowsChange: a filter, a sheet switch and reopening
// left the scans over the old rows running to the end.
func TestScans_StopWhenTheRowsChange(t *testing.T) {
	for name, change := range map[string]func(m *Model){
		"filter":         func(m *Model) { m.Update(m.startFilterScan("a", false, nil)()) },
		"filter started": func(m *Model) { typed(m, "&", "a") },
		"filter removed": func(m *Model) { typed(m, "&", "") },
		"sheet":          func(m *Model) { m.applySheet(1, openTestFile(t, "h\nz\n"), nil) },
	} {
		m := scanModel(t)
		m.sheetNames = []string{"one", "two"}
		m.press("s")
		m.press("S")
		m.searchQuery = "c"
		m.searchRe, _ = m.compileSearchPattern("c")
		m.press("n")
		var running []*job
		for _, kind := range []jobKind{sortJob, sumJob, searchJob} {
			running = append(running, m.jobs[kind])
		}
		change(m)
		for i, j := range running {
			if j == nil || !j.stopped() {
				t.Errorf("%s: scan %d goes on", name, i)
			}
		}
	}
}

func TestCancel_WithNothingRunning(t *testing.T) {
	for name, k := range cancelKeys {
		m := scanModel(t)
		m.press("3")
		m.Update(k)
		if m.statusMsg != "" {
			t.Errorf("%s: says %q", name, m.statusMsg)
		}
		m.press("G")
		if m.row != 3 {
			t.Errorf("%s: the count typed before it still counts: row %d", name, m.row)
		}
		m.press("g")
		m.Update(k)
		if m.pending != "" {
			t.Errorf("%s: %q is still pending", name, m.pending)
		}
	}
}

func TestCancel_LetsASaveGoOn(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "h\na\n")
	waitIndexed(t, m)
	m.overlay.Set(0, 0, "x")
	m.dirty = true
	save := m.press("w")
	m.Update(cancelKeys["Esc"])
	if m.savesPending() != 1 {
		t.Fatalf("%d saves pending, want 1", m.savesPending())
	}
	m.Update(save())
	if m.dirty || !strings.Contains(m.statusMsg, "saved to") {
		t.Errorf("dirty %v, status %q", m.dirty, m.statusMsg)
	}
}

// TestCancel_ASearchWaitingForTheIndex: its prompt doesn't open later.
func TestCancel_ASearchWaitingForTheIndex(t *testing.T) {
	m, finish := newGrowingTestModel(t, "a\n1\n2\n")
	m.press("/")
	m.Update(cancelKeys["Esc"])
	finish()
	m.Update(tickMsg(time.Now()))
	if m.mode != modeNormal {
		t.Errorf("mode = %v: the prompt opened", m.mode)
	}
}

// TestCancel_ASortWaitingForFormulas: it doesn't start once they are in.
func TestCancel_ASortWaitingForFormulas(t *testing.T) {
	m := newTestWorkbookModelWithFormula(t)
	waitIndexed(t, m)
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})
	if cmd := m.toggleSort(); cmd != nil || !m.sorting {
		t.Fatal("precondition: the sort waits for the formula")
	}
	m.Update(cancelKeys["Esc"])
	if cmd := settlePreview(t, m); cmd != nil {
		m.Update(cmd())
	}
	if m.sortCol != -1 || m.sortDir != sortview.None || m.sorting {
		t.Errorf("sorted by column %d", m.sortCol)
	}
}
