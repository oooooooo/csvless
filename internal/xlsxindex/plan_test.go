package xlsxindex

import (
	"slices"
	"testing"
)

// TestPlanPreview pins when a preview may build on the workbook holding
// the previous request's edits: only when every earlier edit is still
// there unchanged and every cell, old or new, is ordinary (see
// sheetEligibility). Changing or removing an edit needs a fresh build:
// the INDIRECT case (A1 "hello", then "=99", read through INDIRECT) gave
// 0 on the reused workbook where a fresh one gives 42, because excelize
// keeps the replaced cell's old value.
func TestPlanPreview(t *testing.T) {
	a, b, c := PreviewCell{0, 0, 0}, PreviewCell{0, 1, 0}, PreviewCell{1, 0, 0}
	special := PreviewCell{0, 9, 9}
	ordinary := func(cell PreviewCell) bool { return cell != special }
	snap := func(header int, edits map[PreviewCell]string) PreviewSnapshot {
		return PreviewSnapshot{HeaderRows: header, Edits: edits}
	}
	applied := &PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{a: "1", b: "=A2"}}
	for _, tc := range []struct {
		name      string
		applied   *PreviewSnapshot
		next      PreviewSnapshot
		mode      replayMode
		additions []PreviewCell
	}{
		{"nothing built yet", nil, snap(1, map[PreviewCell]string{a: "1"}), replayRebuild, nil},
		{"same edits", applied, snap(1, map[PreviewCell]string{a: "1", b: "=A2"}), replayReuse, nil},
		{"new ordinary cells", applied, snap(1, map[PreviewCell]string{a: "1", b: "=A2", c: "=1", {0, 5, 0}: "x"}), replayDelta, []PreviewCell{{0, 5, 0}, c}},
		{"an edit changed", applied, snap(1, map[PreviewCell]string{a: "2", b: "=A2"}), replayRebuild, nil},
		{"an edit removed", applied, snap(1, map[PreviewCell]string{b: "=A2"}), replayRebuild, nil},
		{"a new special cell", applied, snap(1, map[PreviewCell]string{a: "1", b: "=A2", special: "1"}), replayRebuild, nil},
		{"header rows changed", applied, snap(0, map[PreviewCell]string{a: "1", b: "=A2"}), replayRebuild, nil},
		{
			"an earlier special cell", &PreviewSnapshot{HeaderRows: 1, Edits: map[PreviewCell]string{special: "1"}},
			snap(1, map[PreviewCell]string{special: "1", a: "1"}), replayRebuild, nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := planPreview(tc.applied, tc.next, ordinary)
			var got []PreviewCell
			for _, e := range p.additions {
				got = append(got, e.cell)
			}
			if p.mode != tc.mode || !slices.Equal(got, tc.additions) {
				t.Errorf("plan = %v %v, want %v %v", p.mode, got, tc.mode, tc.additions)
			}
		})
	}
}
