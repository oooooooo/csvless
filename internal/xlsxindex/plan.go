package xlsxindex

import "slices"

// replayMode is how a Previewer gets a workbook holding a request's edits.
type replayMode uint8

const (
	// replayRebuild opens a fresh copy and writes every edit in.
	replayRebuild replayMode = iota
	// replayDelta writes only the new edits into the workbook built for
	// the previous request.
	replayDelta
	// replayReuse calculates on the previous workbook as it is.
	replayReuse
)

func (m replayMode) String() string {
	return [...]string{"rebuild", "delta", "reuse"}[m]
}

type replayPlan struct {
	mode      replayMode
	additions []cellEdit // sorted; set for replayDelta
}

// planPreview decides how to get a workbook holding next's edits, given
// applied, the edits the workbook already built holds (nil when there is
// none). Building on it must calculate exactly what a fresh copy would,
// and excelize's setters do not undo everything an earlier write left
// behind, so the rule is narrow: every edit already applied is still
// there unchanged, and every edited cell, old or new, is ordinary (see
// sheetEligibility). Anything else builds afresh.
func planPreview(applied *PreviewSnapshot, next PreviewSnapshot, ordinary func(PreviewCell) bool) replayPlan {
	if applied == nil || applied.HeaderRows != next.HeaderRows {
		return replayPlan{mode: replayRebuild}
	}
	for cell, v := range applied.Edits {
		if nv, ok := next.Edits[cell]; !ok || nv != v {
			return replayPlan{mode: replayRebuild}
		}
	}
	var additions []cellEdit
	for cell, v := range next.Edits {
		if !ordinary(cell) {
			return replayPlan{mode: replayRebuild}
		}
		if _, ok := applied.Edits[cell]; !ok {
			additions = append(additions, cellEdit{cell, v})
		}
	}
	if len(additions) == 0 {
		return replayPlan{mode: replayReuse}
	}
	slices.SortFunc(additions, func(a, b cellEdit) int { return a.cell.compare(b.cell) })
	return replayPlan{mode: replayDelta, additions: additions}
}
