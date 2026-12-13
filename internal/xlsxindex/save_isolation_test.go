package xlsxindex

import (
	"bytes"
	"sync"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

func savedCell(t *testing.T, wb *Workbook, overlays map[int]*edits.Overlay, cell string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := wb.Save(&buf, overlays, 1); err != nil {
		t.Fatalf("Save: %v", err)
	}
	xf, err := excelize.OpenReader(&buf)
	if err != nil {
		t.Fatalf("reading the saved workbook: %v", err)
	}
	defer func() { _ = xf.Close() }()
	v, err := xf.GetCellValue("one", cell)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestSave_UndoneEditIsNotSavedAgain covers U after a save: Save wrote
// edits into the workbook it keeps open, so a later save without that
// edit (U dropped it from the overlay) still wrote it, and the file kept
// a value the grid no longer showed. Each save now starts from the
// workbook as it was opened.
func TestSave_UndoneEditIsNotSavedAgain(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{"one": {{"h"}, {"orig"}}}, []string{"one"})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	ov := edits.New()
	ov.Set(0, 0, "EDIT")
	if got := savedCell(t, wb, map[int]*edits.Overlay{0: ov}, "A2"); got != "EDIT" {
		t.Fatalf("first save wrote %q, want EDIT", got)
	}
	if got := savedCell(t, wb, map[int]*edits.Overlay{0: edits.New()}, "A2"); got != "orig" {
		t.Errorf("save after undoing the edit wrote %q, want orig", got)
	}
}

// TestSave_DoesNotRaceWithPreview covers a save running while the grid
// calculates edited formulas: previews used to change the one open
// workbook, Save from its own goroutine. Previews now build on the
// Previewer's worker while Save runs on another. Run with -race.
func TestSave_DoesNotRaceWithPreview(t *testing.T) {
	path := writeWorkbook(t, map[string][][]string{"one": {{"h"}, {"1"}, {"2"}}}, []string{"one"})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	ov := edits.New()
	ov.Set(0, 0, "5")
	ov.Set(1, 0, "=A2*2")
	overlays := map[int]*edits.Overlay{0: ov}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			var buf bytes.Buffer
			if err := wb.Save(&buf, overlays, 1); err != nil {
				t.Error(err)
			}
		}
	})
	p := newTestPreviewer(t, wb)
	snap := PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{{0, 0, 0}: "5", {0, 1, 0}: "=A2*2"}}
	for i := range 20 {
		p.Request(snap, uint64(i+1))
		if r := nextResult(t, p); r.Values[PreviewCell{0, 1, 0}].Value != "10" {
			t.Errorf("preview = %+v; want 10", r)
		}
	}
	wg.Wait()
}
