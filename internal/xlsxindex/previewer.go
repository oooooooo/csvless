package xlsxindex

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/xuri/excelize/v2"
)

// PreviewCell is one cell of a workbook: a sheet index, and a zero-based
// data row and column, as an edits.Overlay addresses them.
type PreviewCell struct{ Sheet, Row, Col int }

func (c PreviewCell) compare(d PreviewCell) int {
	return cmp.Or(cmp.Compare(c.Sheet, d.Sheet), cmp.Compare(c.Row, d.Row), cmp.Compare(c.Col, d.Col))
}

// PreviewSnapshot is every sheet's edits at one moment, for a Previewer
// to calculate on. The Previewer owns it once requested: the caller must
// not change Edits afterwards.
type PreviewSnapshot struct {
	HeaderRows int
	Edits      map[PreviewCell]string
}

// PreviewValue is what one edited formula calculates to, or why it could
// not be calculated.
type PreviewValue struct {
	Value string
	Err   error
}

// PreviewResult answers one request: a value for every edited formula of
// its snapshot (every edit starting with "="), so that whoever reads it
// never has to ask for more. Err is set when no preview could be built
// at all; every formula then carries that error too.
type PreviewResult struct {
	Generation uint64
	Values     map[PreviewCell]PreviewValue
	Err        error
}

// Previewer calculates edited formulas off the caller's goroutine.
// Building a preview means opening the workbook again, which decodes
// every worksheet's XML: about 220 ms for 100,000 cells and 1.1 s for
// 500,000, during which a caller drawing the screen would freeze. The
// workbook built is kept, and a request that only adds edits to cells
// not edited before writes those into it, which takes microseconds (see
// planPreview); one that changes or removes an edit builds afresh.
//
// One worker owns every workbook it opens. Requests replace each other:
// only the latest waiting one is built, and a build whose request has
// been replaced is abandoned between formulas, so a burst of edits costs
// one build, not one per edit. Results arrive on Results; an unread
// result is replaced by a newer one.
type Previewer struct {
	wb *Workbook

	mu      sync.Mutex
	pending *previewRequest
	closed  bool

	wake      chan struct{}
	results   chan PreviewResult
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once

	// Worker-only state. resident is the workbook built for an earlier
	// request, kept so the next can build on it (see planPreview), and
	// applied the edits it holds. eligibility caches each edited sheet's
	// sheetEligibility.
	resident *excelize.File
	applied  *PreviewSnapshot

	eligibilityMu sync.Mutex // eligibility is read by tests too
	eligibility   map[int]*sheetEligibility

	// seenSource is the source's fingerprint as of the start of the
	// latest request: resident and eligibility were read after it.
	seenSource sourceFingerprint

	// beforeBuild, when set, runs on the worker before each workbook it
	// opens, letting tests hold a build in progress; afterCalc runs after
	// each formula it calculates.
	beforeBuild func()
	afterCalc   func()
}

type previewRequest struct {
	snap       PreviewSnapshot
	generation uint64
}

// NewPreviewer starts a Previewer for wb. Close it before closing wb.
func (wb *Workbook) NewPreviewer() *Previewer {
	p := &Previewer{
		wb:      wb,
		wake:    make(chan struct{}, 1),
		results: make(chan PreviewResult, 1),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go p.run()
	return p
}

// Request asks for snap's formulas to be calculated, replacing any
// request still waiting, and returns at once. The result carries
// generation, which should grow with every request so the caller can tell
// results apart. It returns false once the Previewer is closed.
func (p *Previewer) Request(snap PreviewSnapshot, generation uint64) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	p.pending = &previewRequest{snap, generation}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return true
}

// Results delivers each finished request's result.
func (p *Previewer) Results() <-chan PreviewResult { return p.results }

// Close stops the worker, dropping any waiting request, and returns once
// the worker has closed every workbook it opened; a build or calculation
// in progress finishes first. Closing again does nothing.
func (p *Previewer) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed, p.pending = true, nil
		p.mu.Unlock()
		close(p.stop)
	})
	<-p.done
	return nil
}

func (p *Previewer) run() {
	defer close(p.done)
	defer p.dropResident()
	for {
		select {
		case <-p.stop:
			return
		case <-p.wake:
		}
		req := p.take()
		if req == nil {
			continue
		}
		if res, ok := p.calculateRecovering(req); ok {
			p.publish(res)
			p.readEligibility(req.snap)
		}
	}
}

func (p *Previewer) take() *previewRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	req := p.pending
	p.pending = nil
	return req
}

// replaced reports whether the request being worked on is no longer
// wanted: a newer one is waiting, or the Previewer is closing.
func (p *Previewer) replaced() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending != nil || p.closed
}

// publish hands res over, replacing an older result nobody has read.
func (p *Previewer) publish(res PreviewResult) {
	for {
		select {
		case p.results <- res:
			return
		case <-p.stop:
			return
		default:
		}
		select {
		case <-p.results:
		default:
		}
	}
}

// calculate gets a workbook holding req's edits, as Save writes them
// (see planPreview), and calculates every edited formula on it. ok is
// false when req was replaced before it finished.
func (p *Previewer) calculate(req *previewRequest) (res PreviewResult, ok bool) {
	res = PreviewResult{Generation: req.generation, Values: map[PreviewCell]PreviewValue{}}
	var formulas []PreviewCell
	for c, v := range req.snap.Edits {
		if strings.HasPrefix(v, "=") {
			formulas = append(formulas, c)
		}
	}
	if len(formulas) == 0 {
		p.dropResident()
		return res, true
	}
	slices.SortFunc(formulas, PreviewCell.compare)

	if fp := p.wb.src.fingerprint(); fp != p.seenSource {
		// The file changed in place since the kept workbook or the
		// eligibility was read from it, kept or not right now; a save
		// would read the new contents.
		p.dropResident()
		p.dropEligibility()
		p.seenSource = fp
	}
	plan := planPreview(p.applied, req.snap, p.ordinary(req.snap.HeaderRows))
	if plan.mode == replayDelta {
		if err := p.wb.applyCellEdits(p.resident, plan.additions, req.snap.HeaderRows); err != nil {
			// A half-applied workbook matches no request: build afresh.
			plan.mode = replayRebuild
		}
	}
	if plan.mode == replayRebuild {
		p.dropResident()
		if p.beforeBuild != nil {
			p.beforeBuild()
		}
		if p.replaced() {
			return res, false
		}
		cells := make([]cellEdit, 0, len(req.snap.Edits))
		for c, v := range req.snap.Edits {
			cells = append(cells, cellEdit{c, v})
		}
		xf, err := p.wb.withCellEdits(cells, req.snap.HeaderRows)
		if err != nil {
			res.Err = err
			for _, c := range formulas {
				res.Values[c] = PreviewValue{Err: err}
			}
			return res, true
		}
		p.resident = xf
	}
	p.applied = &PreviewSnapshot{HeaderRows: req.snap.HeaderRows, Edits: maps.Clone(req.snap.Edits)}

	failed := false
	// A calculation that failed part way may leave state behind that a
	// fresh copy would not have; the next request builds afresh, also when
	// this one is abandoned.
	defer func() {
		if failed {
			p.dropResident()
		}
	}()
	for _, c := range formulas {
		if p.replaced() {
			return res, false
		}
		v, err := calcCell(p.resident, p.wb.names[c.Sheet], c, req.snap.HeaderRows)
		res.Values[c] = PreviewValue{v, err}
		failed = failed || err != nil
		if p.afterCalc != nil {
			p.afterCalc()
		}
	}
	return res, true
}

// calculateRecovering is calculate, turning a panic inside excelize into
// an error on every formula. The worker is not a Bubble Tea command, so a
// panic here would end the program without restoring the terminal. The
// workbook kept may be in any state after one, so it is dropped.
func (p *Previewer) calculateRecovering(req *previewRequest) (res PreviewResult, ok bool) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		p.dropResident()
		err := fmt.Errorf("calculating formulas: %v", r)
		res = PreviewResult{Generation: req.generation, Values: map[PreviewCell]PreviewValue{}, Err: err}
		for c, v := range req.snap.Edits {
			if strings.HasPrefix(v, "=") {
				res.Values[c] = PreviewValue{Err: err}
			}
		}
		ok = true
	}()
	return p.calculate(req)
}

// dropResident closes the workbook kept from an earlier request.
func (p *Previewer) dropResident() {
	if p.resident != nil {
		_ = p.resident.Close()
	}
	p.resident, p.applied = nil, nil
}

// readEligibility reads, while nothing else waits, the eligibility of
// every sheet snap edits, so that the next request adding an edit need
// not. A request arriving meanwhile stops it, and the sheet is read when
// next needed instead.
func (p *Previewer) readEligibility(snap PreviewSnapshot) {
	for c := range snap.Edits {
		if p.replaced() {
			return
		}
		p.sheetEligibility(c.Sheet, p.replaced)
	}
}

// sheetEligibility is sheet sheetIdx's sheetEligibility, read the first
// time it is needed and kept. stop, when not nil, abandons the reading;
// nothing is kept then.
func (p *Previewer) sheetEligibility(sheetIdx int, stop func() bool) *sheetEligibility {
	if sheetIdx < 0 || sheetIdx >= len(p.wb.names) {
		return &sheetEligibility{unknown: true}
	}
	p.eligibilityMu.Lock()
	e, ok := p.eligibility[sheetIdx]
	p.eligibilityMu.Unlock()
	if ok {
		return e
	}
	e, err := p.wb.sheetEligibility(sheetIdx, stop)
	if errors.Is(err, errStopped) {
		return nil
	}
	if err != nil {
		e = &sheetEligibility{unknown: true}
	}
	p.eligibilityMu.Lock()
	defer p.eligibilityMu.Unlock()
	if p.eligibility == nil {
		p.eligibility = map[int]*sheetEligibility{}
	}
	p.eligibility[sheetIdx] = e
	return e
}

// dropEligibility forgets every sheet's eligibility.
func (p *Previewer) dropEligibility() {
	p.eligibilityMu.Lock()
	defer p.eligibilityMu.Unlock()
	p.eligibility = nil
}

// eligibilityRead reports whether sheet sheetIdx's eligibility is kept.
func (p *Previewer) eligibilityRead(sheetIdx int) bool {
	p.eligibilityMu.Lock()
	defer p.eligibilityMu.Unlock()
	_, ok := p.eligibility[sheetIdx]
	return ok
}

// ordinary reports whether an edit to a cell can be written into the
// kept workbook (see sheetEligibility), reading each sheet's original
// XML the first time one of its cells is asked about. A sheet that cannot
// be read has no ordinary cells.
func (p *Previewer) ordinary(headerRows int) func(PreviewCell) bool {
	return func(c PreviewCell) bool {
		e := p.sheetEligibility(c.Sheet, nil)
		ref, err := CellRef(c.Col, c.Row, headerRows)
		if err != nil {
			return false
		}
		col, row, err := excelize.CellNameToCoordinates(ref)
		return err == nil && e.ordinary(col, row)
	}
}

func calcCell(xf *excelize.File, sheet string, c PreviewCell, headerRows int) (string, error) {
	ref, err := CellRef(c.Col, c.Row, headerRows)
	if err != nil {
		return "", err
	}
	return xf.CalcCellValue(sheet, ref)
}
