package tui

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The whole status line a cell operation shows when the grid has no data
// row for the cursor to be on, by why it has none.
const (
	noDataRowStatus  = "no data rows"
	noMatchRowStatus = "no rows match the filter"
)

// noDataRowCases are the ways the grid ends up with no data row: a file of
// a header alone, a file of one blank line read with the header on, and a
// filter that matches nothing. With the filter the file still has rows,
// and the first is what a cell operation used to reach.
var noDataRowCases = []struct {
	name    string
	content string
	filter  string
	status  string
}{
	{name: "header alone", content: "a\n", status: noDataRowStatus},
	{name: "empty file", content: "", status: noDataRowStatus},
	{name: "one blank line", content: "\n", status: noDataRowStatus},
	{name: "filter matching nothing", content: "a,b\n1,2\n", filter: "zzz", status: noMatchRowStatus},
}

// TestNoDataRow_CellWritesAreRefused: v, p and U on a grid with no data row
// change nothing. They used to reach a row that isn't on screen: past the
// end of the file, where the save then dropped it while reporting
// "saved", or, under a filter, the file's first row.
func TestNoDataRow_CellWritesAreRefused(t *testing.T) {
	old := clipboardRead
	reads := 0
	clipboardRead = func(context.Context) (string, error) { reads++; return "EDIT", nil }
	t.Cleanup(func() { clipboardRead = old })

	for _, tc := range noDataRowCases {
		for _, k := range []string{"v", "p", "U"} {
			t.Run(tc.name+"/"+k, func(t *testing.T) {
				reads = 0
				path, m := newTestModelAt(t, "t.csv", tc.content)
				if tc.filter != "" {
					filterFor(t, m, tc.filter)
				}
				if got := m.dataRowCount(); got != 0 {
					t.Fatalf("dataRowCount() = %d, want 0", got)
				}

				_, cmd := m.Update(key(k))
				if cmd != nil {
					t.Errorf("%s returned a Cmd (an editor or a save); want none", k)
				}
				if m.statusMsg != tc.status {
					t.Errorf("status = %q, want %q", m.statusMsg, tc.status)
				}
				if m.dirty || m.overlay.Len() != 0 {
					t.Errorf("dirty = %v, overlay holds %d edit(s); want nothing to save", m.dirty, m.overlay.Len())
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("ReadFile: %v", err)
				}
				if string(got) != tc.content {
					t.Errorf("file = %q, want it unchanged: %q", got, tc.content)
				}
				if reads != 0 {
					t.Errorf("read the clipboard %d time(s); want no read", reads)
				}
				if m.statusKind != statusError {
					t.Errorf("status kind = %v, want statusError", m.statusKind)
				}
			})
		}
	}
}

// TestNoDataRow_UndoLeavesAHiddenEditAlone: U under a filter matching
// nothing would undo, and autosave, an edit on a row the filter hides.
func TestNoDataRow_UndoLeavesAHiddenEditAlone(t *testing.T) {
	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "EDIT", nil }
	t.Cleanup(func() { clipboardRead = old })

	path, m := newTestModelAt(t, "t.csv", "a,b\n1,2\n")
	runCmd(t, m, pressClipboardKey(t, m, "p"))
	const edited = "a,b\nEDIT,2\n"
	if got, _ := os.ReadFile(path); string(got) != edited {
		t.Fatalf("file after p = %q, want %q", got, edited)
	}
	filterFor(t, m, "zzz")

	_, cmd := m.Update(key("U"))
	if cmd != nil {
		t.Error("U returned a Cmd (a save); want none")
	}
	if m.statusMsg != noMatchRowStatus {
		t.Errorf("status = %q, want %q", m.statusMsg, noMatchRowStatus)
	}
	if !m.overlay.Has(0, 0) {
		t.Error("the hidden edit was dropped from the overlay")
	}
	if got, _ := os.ReadFile(path); string(got) != edited {
		t.Errorf("file after U = %q, want it unchanged: %q", got, edited)
	}
}

// TestNoDataRow_CopyAndViewSayWhy: y and V read the cell rather than write
// it, but on no row they would copy, or show, a row not on screen (the
// file's first, under a filter), or say "cell unavailable" as if a read
// had failed.
func TestNoDataRow_CopyAndViewSayWhy(t *testing.T) {
	old := clipboardWrite
	var copied []string
	clipboardWrite = func(_ context.Context, s string) error { copied = append(copied, s); return nil }
	t.Cleanup(func() { clipboardWrite = old })

	for _, tc := range noDataRowCases {
		t.Run(tc.name+"/y", func(t *testing.T) {
			copied = nil
			_, m := newTestModelAt(t, "t.csv", tc.content)
			if tc.filter != "" {
				filterFor(t, m, tc.filter)
			}
			m.Update(key("y"))
			if len(copied) != 0 {
				t.Errorf("copied %q; want nothing", copied)
			}
			if m.statusMsg != tc.status {
				t.Errorf("status = %q, want %q", m.statusMsg, tc.status)
			}
		})
		t.Run(tc.name+"/V", func(t *testing.T) {
			_, m := newTestModelAt(t, "t.csv", tc.content)
			if tc.filter != "" {
				filterFor(t, m, tc.filter)
			}
			m.Update(key("V"))
			if m.mode != modeNormal {
				t.Errorf("mode = %v, want V not to open", m.mode)
			}
			if m.statusMsg != tc.status {
				t.Errorf("status = %q, want %q", m.statusMsg, tc.status)
			}
		})
	}
}

// TestNoDataRow_FilterLandingClosesTheExpandedView: V was opened on a row,
// then a filter matching nothing landed. V went on showing a cell, the
// file's first row, that the grid no longer had.
func TestNoDataRow_FilterLandingClosesTheExpandedView(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a,b\n1,2\n3,4\n")
	m.Update(key("&"))
	m.input.SetValue("zzz")
	_, filter := m.Update(keyEnter())
	if filter == nil {
		t.Fatal("expected a filter Cmd")
	}
	m.Update(key("j"))
	m.Update(key("V"))
	if m.mode != modeExpandedCell {
		t.Fatalf("mode = %v, want V open before the filter lands", m.mode)
	}

	m.Update(filter())

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want V closed once the grid has no row", m.mode)
	}
	if m.statusMsg != noMatchRowStatus {
		t.Errorf("status = %q, want %q", m.statusMsg, noMatchRowStatus)
	}
}

// TestNoDataRow_SheetSwitchClosesTheExpandedView: the same, for a switch
// that lands on an xlsx sheet of a header alone while V is open.
// With a filter on the sheet left, the view was reset through that
// filter, which still matched a row, so V stayed open.
func TestNoDataRow_SheetSwitchClosesTheExpandedView(t *testing.T) {
	for _, filter := range []string{"", "x"} {
		t.Run("filter="+filter, func(t *testing.T) {
			sheetSwitchClosesTheExpandedView(t, filter)
		})
	}
}

func sheetSwitchClosesTheExpandedView(t *testing.T, filter string) {
	m := newTestWorkbookModel(t, map[string][][]string{
		"data":  {{"h"}, {"x"}, {"y"}},
		"empty": {{"h"}},
	}, []string{"data", "empty"})
	if filter != "" {
		filterFor(t, m, filter)
		if got := m.dataRowCount(); got != 1 {
			t.Fatalf("dataRowCount() under the filter = %d, want 1", got)
		}
	}
	m.Update(key("V"))
	if m.mode != modeExpandedCell {
		t.Fatalf("mode = %v, want V open on sheet data", m.mode)
	}
	// A gt that landed while the sheet was still loading: the switch
	// completes on a tick, with V still open.
	m.pendingSheet = 1
	deadline := time.Now().Add(2 * time.Second)
	for m.sheetIndex != 1 {
		m.Update(tickMsg(time.Now()))
		if time.Now().After(deadline) {
			t.Fatal("pending sheet switch never completed")
		}
	}
	if m.mode != modeNormal {
		t.Errorf("mode = %v, want V closed on a sheet with no data row", m.mode)
	}
	if m.statusMsg != noDataRowStatus {
		t.Errorf("status = %q, want %q", m.statusMsg, noDataRowStatus)
	}
}

// TestNoDataRow_RefusedCopyCancelsAWaitingOne: the latest y wins (see
// TestPreview_LatestCopyWins), a refused one too. A y still waiting for
// its formula's result used to land after a newer y was refused.
func TestNoDataRow_RefusedCopyCancelsAWaitingOne(t *testing.T) {
	var copied []string
	old := clipboardWrite
	clipboardWrite = func(_ context.Context, text string) error { copied = append(copied, text); return nil }
	t.Cleanup(func() { clipboardWrite = old })

	m := newTestWorkbookModelWithFormula(t) // B1 = 100
	m.Update(editorFinishedMsg{row: 1, col: 1, original: "=B1+50", value: "=B1+999"})
	m.row, m.col = 1, 1
	m.Update(key("y")) // waits for the formula's result
	m.Update(filterResultMsg{gen: m.sheetGen, query: "zzz", rows: []uint32{}})
	m.Update(key("y"))
	if m.statusMsg != noMatchRowStatus {
		t.Errorf("status = %q, want %q", m.statusMsg, noMatchRowStatus)
	}
	// The result arrives the way the program receives it.
	for !m.previewReady() {
		got := make(chan tea.Msg, 1)
		go func() { got <- m.waitPreview()() }()
		select {
		case msg := <-got:
			m.Update(msg)
		case <-time.After(10 * time.Second):
			t.Fatal("no formula preview within 10s")
		}
	}
	if len(copied) != 0 || m.clip.copying != nil {
		t.Errorf("clipboard writes = %q, copy started %v; want none", copied, m.clip.copying != nil)
	}
}

// TestNoDataRow_ProfileLineShowsTheRefusal: with S's profile on screen the
// footer line is the profile's, and a refusal behind it went unseen.
func TestNoDataRow_ProfileLineShowsTheRefusal(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a\n")
	_, cmd := m.Update(key("S"))
	if cmd != nil {
		runCmd(t, m, cmd)
	}
	if m.sumCol < 0 {
		t.Fatal("S showed no profile")
	}
	m.Update(key("v"))
	lines := strings.Split(viewText(t, m), "\n")
	if footer := lines[len(lines)-1]; !strings.Contains(footer, noDataRowStatus) {
		t.Errorf("footer %q doesn't show %q", footer, noDataRowStatus)
	}
}

// TestNoDataRow_FooterNamesNoCell: the footer used to show "1/1:1 A2" for
// a header alone, a row the file does not have.
func TestNoDataRow_FooterNamesNoCell(t *testing.T) {
	for _, tc := range noDataRowCases {
		t.Run(tc.name, func(t *testing.T) {
			_, m := newTestModelAt(t, "t.csv", tc.content)
			if tc.filter != "" {
				filterFor(t, m, tc.filter)
			}
			if got, want := m.footerPosition(), "0/0:1"; got != want {
				t.Errorf("footerPosition() = %q, want %q", got, want)
			}
		})
	}
}

// TestNoDataRow_StillLoadingSaysSo: piped input of a header alone so far
// may yet bring rows, so the refusal says "yet" until it ends.
func TestNoDataRow_StillLoadingSaysSo(t *testing.T) {
	m, finish := newGrowingTestModel(t, "a\n")
	m.Update(key("y"))
	if want := "no data rows yet"; m.statusMsg != want {
		t.Errorf("status while loading = %q, want %q", m.statusMsg, want)
	}
	if got, want := m.footerPosition(), "0/0+:1"; got != want {
		t.Errorf("footerPosition() while loading = %q, want %q", got, want)
	}
	finish()
	// Loading ended: "yet" no longer holds, and is gone by the next tick.
	m.Update(tickMsg(time.Now()))
	if m.statusMsg != "" {
		t.Errorf("status once loaded, before any key = %q, want it cleared", m.statusMsg)
	}
	m.Update(key("y"))
	if m.statusMsg != noDataRowStatus {
		t.Errorf("status once loaded = %q, want %q", m.statusMsg, noDataRowStatus)
	}
}

// TestNoDataRow_RefusalGoesWhenAFilterFindsRows: the refusal of an empty
// filter stayed beside the rows of the next one.
func TestNoDataRow_RefusalGoesWhenAFilterFindsRows(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a,b\n1,2\n")
	filterFor(t, m, "zzz")
	m.Update(key("&"))
	m.input.SetValue("1")
	_, cmd := m.Update(keyEnter())
	// y while the new filter runs: the old one still shows no row.
	m.Update(key("y"))
	if m.statusMsg != noMatchRowStatus {
		t.Fatalf("status = %q, want %q", m.statusMsg, noMatchRowStatus)
	}
	m.Update(cmd())
	if got := m.dataRowCount(); got != 1 {
		t.Fatalf("dataRowCount() = %d, want 1", got)
	}
	if m.statusMsg == noMatchRowStatus {
		t.Errorf("status = %q beside a matching row; want it gone", m.statusMsg)
	}
}

// TestNoDataRow_ClosingTheExpandedViewKeepsAnError: an error that landed
// while V was open (a save refused, say) stays when V closes on an empty
// grid; the refusal would replace it, and it can't be seen again.
func TestNoDataRow_ClosingTheExpandedViewKeepsAnError(t *testing.T) {
	_, m := newTestModelAt(t, "t.csv", "a,b\n1,2\n")
	m.Update(key("&"))
	m.input.SetValue("zzz")
	_, filter := m.Update(keyEnter())
	m.Update(key("V"))
	// What a failed save's result sets (see saveResultMsg).
	const saveErr = "t.csv changed on disk; edits kept, not saved"
	m.setStatus(statusError, saveErr)

	m.Update(filter())

	if m.mode != modeNormal {
		t.Errorf("mode = %v, want V closed", m.mode)
	}
	if m.statusMsg != saveErr {
		t.Errorf("status = %q, want the save error kept: %q", m.statusMsg, saveErr)
	}
}

// TestNoDataRowReasonFor covers each reason, and indexing that failed:
// unfinished but bringing no row, which is not "yet". Failing indexing
// from this package needs a hook csvindex keeps unexported, so the reason
// is checked here rather than through a key.
func TestNoDataRowReasonFor(t *testing.T) {
	failed := errors.New("remap failed")
	for _, c := range []struct {
		rows     int
		filtered bool
		indexed  bool
		err      error
		want     string
	}{
		{rows: 1, want: ""},
		{rows: 1, filtered: true, want: ""},
		{filtered: true, indexed: false, want: noMatchRowStatus},
		{indexed: false, want: "no data rows yet"},
		{indexed: false, err: failed, want: noDataRowStatus},
		{indexed: true, want: noDataRowStatus},
	} {
		if got := noDataRowReasonFor(c.rows, c.filtered, c.indexed, c.err); got != c.want {
			t.Errorf("noDataRowReasonFor(%d, %v, %v, %v) = %q, want %q", c.rows, c.filtered, c.indexed, c.err, got, c.want)
		}
	}
}

// TestNoDataRow_SheetSwitchDropsTheFilterRefusal: a filter's refusal on
// the sheet left stayed after the switch cleared that filter.
func TestNoDataRow_SheetSwitchDropsTheFilterRefusal(t *testing.T) {
	for _, c := range []struct {
		name string
		dest [][]string
		want string
	}{
		{name: "to rows", dest: [][]string{{"h"}, {"y"}}, want: ""},
		{name: "to a header alone", dest: [][]string{{"h"}}, want: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newTestWorkbookModel(t, map[string][][]string{
				"data": {{"h"}, {"x"}},
				"dest": c.dest,
			}, []string{"data", "dest"})
			filterFor(t, m, "zzz")
			m.pendingSheet = 1
			m.Update(key("y"))
			if m.statusMsg != noMatchRowStatus {
				t.Fatalf("status = %q, want %q", m.statusMsg, noMatchRowStatus)
			}
			deadline := time.Now().Add(2 * time.Second)
			for m.sheetIndex != 1 {
				m.Update(tickMsg(time.Now()))
				if time.Now().After(deadline) {
					t.Fatal("pending sheet switch never completed")
				}
			}
			if m.statusMsg != c.want {
				t.Errorf("status after the switch = %q, want %q", m.statusMsg, c.want)
			}
		})
	}
}
