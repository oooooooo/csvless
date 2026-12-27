package xlsxindex

import (
	"bytes"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

func openWorkbook(t *testing.T, sheets map[string][][]string, order []string) *Workbook {
	t.Helper()
	wb, err := Open(writeWorkbook(t, sheets, order))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

func newTestPreviewer(t *testing.T, wb *Workbook) *Previewer {
	t.Helper()
	p := wb.NewPreviewer()
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// savedThenCalculated is what cell calculates to once snap's edits are
// saved and the saved file is opened again: what a preview must show.
func savedThenCalculated(t *testing.T, wb *Workbook, snap PreviewSnapshot, cell PreviewCell) (string, error) {
	t.Helper()
	overlays := map[int]*edits.Overlay{}
	for c, v := range snap.Edits {
		if overlays[c.Sheet] == nil {
			overlays[c.Sheet] = edits.New()
		}
		overlays[c.Sheet].Set(c.Row, c.Col, v)
	}
	var buf bytes.Buffer
	if err := wb.Save(&buf, overlays, snap.HeaderRows); err != nil {
		t.Fatalf("Save: %v", err)
	}
	xf, err := excelize.OpenReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = xf.Close() }()
	ref, err := CellRef(cell.Col, cell.Row, snap.HeaderRows)
	if err != nil {
		t.Fatal(err)
	}
	return xf.CalcCellValue(wb.names[cell.Sheet], ref)
}

// nextResult waits for the next result p publishes.
func nextResult(t *testing.T, p *Previewer) PreviewResult {
	t.Helper()
	select {
	case r := <-p.Results():
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("no preview result within 10s")
		return PreviewResult{}
	}
}

// TestPreviewer_MatchesSaveThenRecalculate checks every edited formula's
// preview against what the saved file calculates to, with edits on other
// sheets and a formula that fails included.
func TestPreviewer_MatchesSaveThenRecalculate(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{
		"one": {{"h"}, {"1"}, {"2"}, {"3"}},
		"two": {{"h"}, {"10"}},
	}, []string{"one", "two"})
	p := newTestPreviewer(t, wb)

	snap := PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{
		{0, 0, 0}: "5",
		{0, 1, 0}: "=A2*2+two!A2",
		{0, 2, 0}: "=1/0",
		{1, 0, 0}: "7",
	}}
	if !p.Request(snap, 1) {
		t.Fatal("Request refused")
	}
	r := nextResult(t, p)
	if r.Generation != 1 || r.Err != nil {
		t.Fatalf("result = generation %d, err %v; want generation 1, no error", r.Generation, r.Err)
	}
	if len(r.Values) != 2 {
		t.Errorf("result has %d values, want one per edited formula (2): %v", len(r.Values), r.Values)
	}
	for _, cell := range []PreviewCell{{0, 1, 0}, {0, 2, 0}} {
		want, wantErr := savedThenCalculated(t, wb, snap, cell)
		got, ok := r.Values[cell]
		if !ok || got.Value != want || got.Err != nil {
			t.Errorf("%v = %+v (present %v), want %q, err %v", cell, got, ok, want, wantErr)
		}
	}
	if got := r.Values[PreviewCell{0, 1, 0}].Value; got != "17" {
		t.Errorf("=A2*2+two!A2 = %q, want 17", got)
	}
}

// TestPreviewer_RequestDoesNotWaitForTheBuild covers the point of the
// worker: building a preview takes about 220 ms for 100,000 cells, and
// the grid asked for it while drawing, so every edit froze input that long.
func TestPreviewer_RequestDoesNotWaitForTheBuild(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := wb.NewPreviewer()
	release := make(chan struct{})
	p.beforeBuild = func() { <-release }
	t.Cleanup(func() { _ = p.Close() })

	returned := make(chan bool)
	go func() {
		returned <- p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "=1+1"}}, 1)
	}()
	select {
	case ok := <-returned:
		if !ok {
			t.Fatal("Request refused")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Request waited for the build")
	}
	close(release)
	if r := nextResult(t, p); r.Values[PreviewCell{0, 0, 0}].Value != "2" {
		t.Errorf("result = %+v, want =1+1 calculated to 2", r)
	}
}

// TestPreviewer_PublishesOnlyTheLatestRequest covers edits arriving faster
// than previews build: each older request is dropped, or abandoned before
// its calculation, rather than built and shown in turn.
func TestPreviewer_PublishesOnlyTheLatestRequest(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := wb.NewPreviewer()
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	p.beforeBuild = func() {
		started <- struct{}{}
		<-release
	}
	t.Cleanup(func() { _ = p.Close() })

	formula := func(f string) PreviewSnapshot {
		return PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: f}}
	}
	p.Request(formula("=1"), 1)
	<-started
	p.Request(formula("=2"), 2)
	p.Request(formula("=3"), 3)
	close(release)

	r := nextResult(t, p)
	if r.Generation != 3 || r.Values[PreviewCell{0, 0, 0}].Value != "3" {
		t.Errorf("first result = %+v, want generation 3 only", r)
	}
}

// TestPreviewer_NoFormulasNeedNoWorkbook covers a request with nothing to
// calculate, such as the U that removed the last edited formula: it still
// answers, so that it supersedes older requests, but opens nothing.
func TestPreviewer_NoFormulasNeedNoWorkbook(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := wb.NewPreviewer()
	builds := 0
	p.beforeBuild = func() { builds++ }
	t.Cleanup(func() { _ = p.Close() })

	p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "plain"}}, 1)
	r := nextResult(t, p)
	if r.Generation != 1 || len(r.Values) != 0 || r.Err != nil {
		t.Errorf("result = %+v, want generation 1 with no values", r)
	}
	if builds != 0 {
		t.Errorf("built %d workbooks, want 0", builds)
	}
}

// TestPreviewer_BadEditFinishesWithAnError covers a request that cannot be
// built: every formula gets the error, so nothing waits for it forever.
func TestPreviewer_BadEditFinishesWithAnError(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := newTestPreviewer(t, wb)

	p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{
		{0, 0, 0}: "=1",
		{5, 0, 0}: "x", // no sixth sheet
	}}, 1)
	r := nextResult(t, p)
	if r.Err == nil || r.Values[PreviewCell{0, 0, 0}].Err == nil {
		t.Errorf("result = %+v, want a build error on every formula", r)
	}
}

// TestPreviewer_CloseWaitsForTheBuildAndRefusesRequests covers exit while
// a preview is being built: Close returns only once the worker is done
// with the workbook, so the caller can close the workbook after it.
func TestPreviewer_CloseWaitsForTheBuildAndRefusesRequests(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := wb.NewPreviewer()
	started := make(chan struct{})
	release := make(chan struct{})
	p.beforeBuild = func() {
		close(started)
		<-release
	}
	p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "=1"}}, 1)
	<-started

	closed := make(chan struct{})
	go func() {
		_ = p.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while the worker was still building")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the build finished")
	}
	if p.Request(PreviewSnapshot{HeaderRows: 1}, 2) {
		t.Error("Request after Close was accepted")
	}
	if err := p.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

// checkAgainstSave requests snap as generation gen and checks every edited
// formula's result against what the saved file calculates to.
func checkAgainstSave(t *testing.T, wb *Workbook, p *Previewer, snap PreviewSnapshot, gen uint64) {
	t.Helper()
	p.Request(snap, gen)
	r := nextResult(t, p)
	if r.Generation != gen || r.Err != nil {
		t.Fatalf("result = generation %d, err %v; want generation %d", r.Generation, r.Err, gen)
	}
	for cell, v := range snap.Edits {
		if len(v) == 0 || v[0] != '=' {
			continue
		}
		want, wantErr := savedThenCalculated(t, wb, snap, cell)
		got := r.Values[cell]
		if got.Value != want || got.Err != nil {
			t.Errorf("generation %d: %v %s = %+v, saved file gives %q (err %v)", gen, cell, v, got, want, wantErr)
		}
	}
}

// TestPreviewer_IndirectReadsAnEditedCell covers INDIRECT of a cell edited
// twice: once to a text, then to a formula, whose result excelize does not
// find there, giving an empty text for 99.
func TestPreviewer_IndirectReadsAnEditedCell(t *testing.T) {
	path := buildWorkbook(t, func(xf *excelize.File) {
		set(t, xf, "A1", 42)
		set(t, xf, "B1", "")
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	p := newTestPreviewer(t, wb)

	a1, b1 := PreviewCell{0, 0, 0}, PreviewCell{0, 0, 1}
	checkAgainstSave(t, wb, p, PreviewSnapshot{Edits: map[PreviewCell]string{b1: `=INDIRECT("A1")`, a1: "hello"}}, 1)
	p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{b1: `=INDIRECT("A1")`, a1: "=99"}}, 2)
	if r := nextResult(t, p); r.Values[b1].Err == nil || r.Values[a1].Value != "99" {
		t.Errorf("results = %v, want none for B1", r.Values)
	}
}

// TestPreviewer_PanicBecomesAnError covers a panic while building or
// calculating: the worker is not a Bubble Tea command, so a panic there
// ended the program without restoring the terminal, where calculating
// while drawing had been recovered by Bubble Tea. It now fails the
// request instead, and the next request builds afresh.
func TestPreviewer_PanicBecomesAnError(t *testing.T) {
	wb := openWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}}}, []string{"one"})
	p := wb.NewPreviewer()
	t.Cleanup(func() { _ = p.Close() })
	panicking := true
	p.afterCalc = func() {
		if panicking {
			panic("boom")
		}
	}
	p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "=1"}}, 1)
	r := nextResult(t, p)
	if r.Err == nil || r.Values[PreviewCell{0, 0, 0}].Err == nil {
		t.Errorf("result after a panic = %+v, want an error on every formula", r)
	}
	panicking = false
	p.Request(PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "=1", {0, 1, 0}: "=2"}}, 2)
	if r := nextResult(t, p); r.Values[PreviewCell{0, 1, 0}].Value != "2" {
		t.Errorf("result after recovering = %+v, want =2 calculated", r)
	}
}
