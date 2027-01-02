package xlsxindex

import (
	"cmp"
	"errors"
	"fmt"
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

// PreviewValue is what a formula's cell shows: its result, which may be an
// error value such as #DIV/0!, or, with Err saying why there is none, the
// formula itself.
type PreviewValue struct {
	Value string
	Err   error
	// number is the result's digits where Value shows it in the number
	// format of style, or "" (see CalculatedNumber).
	number string
	style  int
}

// PreviewResult answers one request: a value for every edited formula of
// its snapshot (every edit starting with "=") and for every other cell
// whose content the edits may have changed through a formula, so that
// whoever reads it never has to ask for more. Any other formula keeps the
// result the file holds. Err is set when no preview could be built at all.
type PreviewResult struct {
	Generation uint64
	Values     map[PreviewCell]PreviewValue
	Err        error
}

// Previewer calculates the formulas edits reach off the caller's
// goroutine: the first request reads every sheet's XML (see formulaBook),
// about 0.8 s for 400,000 cells, during which a caller drawing the screen
// would freeze. Each calculates on a workbook of its own that holds only
// the cells it needs.
//
// One worker does all of it. Requests replace each other: only the latest
// waiting one is worked on, and one that has been replaced is abandoned
// between formulas, so a burst of edits costs little more than one.
// Results arrive on Results; an unread result is replaced by a newer one.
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

	// Worker-only state: the source as read for an earlier request, and
	// its fingerprint from before that.
	book       *formulaBook
	seenSource sourceFingerprint
	// planned is what the request being worked on has to answer, once
	// known.
	planned *recalc

	// beforeBuild, when set, runs on the worker before each workbook it
	// opens, letting tests hold a build in progress; beforeRead before it
	// reads the source; afterCalc after each formula it calculates.
	beforeBuild func()
	beforeRead  func()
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

// errWithheld is a formula without a result: excelize can't calculate it,
// or may do so wrongly, or it reads such a formula.
var errWithheld = errors.New("can't calculate this formula")

// calculate finds the formulas req's edits reach and calculates them. ok is
// false when req was replaced before it finished.
func (p *Previewer) calculate(req *previewRequest) (res PreviewResult, ok bool) {
	p.planned = nil
	res = PreviewResult{Generation: req.generation, Values: map[PreviewCell]PreviewValue{}}
	if len(req.snap.Edits) == 0 {
		return res, true
	}
	fail := func(err error) (PreviewResult, bool) {
		return failedResult(req, p.planned, err), true
	}
	for c := range req.snap.Edits {
		if c.Sheet < 0 || c.Sheet >= len(p.wb.names) {
			return fail(fmt.Errorf("sheet index %d out of range", c.Sheet))
		}
	}
	if fp := p.wb.src.fingerprint(); p.book == nil || fp != p.seenSource {
		// The file may have changed in place since; a save would read the
		// new contents.
		p.book = nil
		if p.beforeRead != nil {
			p.beforeRead()
		}
		book, err := p.wb.readFormulaBook(p.replaced)
		if errors.Is(err, ErrStopped) {
			return res, false
		}
		if err != nil {
			return fail(err)
		}
		p.book, p.seenSource = book, fp
	}
	rc := p.book.plan(p.book.placeEdits(req.snap))
	rc.filled = func(sheet int) map[gridCell]cellRange { return p.wb.filledMerges(sheet, p.stop) }
	p.planned = rc

	finished, err := p.wb.run(rc, p.replaced, p.beforeBuild, p.afterCalc)
	if err != nil {
		return fail(err)
	}
	if !finished {
		return res, false
	}
	rc.publish(req.snap, res.Values)
	return res, true
}

// run calculates the formulas rc has in order. It returns false once stop
// reports true. beforeBuild and afterCalc may be nil (see Previewer).
func (wb *Workbook) run(rc *recalc, stop func() bool, beforeBuild, afterCalc func()) (finished bool, err error) {
	if !slices.ContainsFunc(rc.order, func(i int) bool { return !rc.nodes[i].withheld }) {
		return true, nil
	}
	if beforeBuild != nil {
		beforeBuild()
	}
	if stop() {
		return false, nil
	}
	xf, err := wb.src.openWithStrings()
	if err != nil {
		return false, err
	}
	defer func() { _ = xf.Close() }()
	textStyles := map[int]bool{}
	rc.classify(func(id int) bool {
		is, known := textStyles[id]
		if !known {
			is = isTextStyle(xf, id)
			textStyles[id] = is
		}
		return is
	})
	// Before excelize reads a sheet, as it takes the new XML only then.
	for part, data := range rc.sheetsXML() {
		xf.Pkg.Store(part, data)
	}
	rc.raw = func(sheet int, at gridCell) (number string, style int, shown string) {
		style = rc.book.sheets[sheet].styleOf(at)
		format := wb.entries.of(wb.xf, style)
		if style == 0 || format.kind == generalEntry {
			return "", 0, ""
		}
		number, err := xf.CalcCellValue(wb.names[sheet], at.String(), excelize.Options{RawCellValue: true})
		if err != nil || kindOfText(number) != numericText {
			return "", 0, ""
		}
		return number, style, wb.entries.show(format, number)
	}
	return rc.calculate(func(sheet int, at gridCell) (string, error) {
		v, err := xf.CalcCellValue(wb.names[sheet], at.String())
		if afterCalc != nil {
			afterCalc()
		}
		return v, err
	}, stop), nil
}

// calculateRecovering is calculate, turning a panic inside excelize into
// an error on every formula. The worker is not a Bubble Tea command, so a
// panic here would end the program without restoring the terminal.
func (p *Previewer) calculateRecovering(req *previewRequest) (res PreviewResult, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			res, ok = failedResult(req, p.planned, fmt.Errorf("calculating formulas: %v", r)), true
		}
	}()
	return p.calculate(req)
}

// failedResult answers req with no formula calculated. planned may be nil:
// which formulas the edits reach isn't known then.
func failedResult(req *previewRequest, planned *recalc, err error) PreviewResult {
	res := PreviewResult{Generation: req.generation, Values: map[PreviewCell]PreviewValue{}, Err: err}
	if planned != nil {
		for i := range planned.nodes {
			planned.nodes[i].withheld = true
		}
		planned.publish(req.snap, res.Values)
	}
	for c, v := range req.snap.Edits {
		if strings.HasPrefix(v, "=") {
			res.Values[c] = PreviewValue{Value: v, Err: err}
		}
	}
	return res
}
