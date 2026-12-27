package xlsxindex

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

func compareCells(a, b gridCell) int {
	return cmp.Or(cmp.Compare(a.row, b.row), cmp.Compare(a.col, b.col))
}

type bookPlace struct {
	sheet int
	at    gridCell
}

// recalc is what some edits make of a workbook's formulas: which of them
// the edits reach, and in which order to calculate those. Any other keeps
// the result the file holds, as in Excel and LibreOffice, so that a formula
// excelize can't calculate loses its result only when that may be wrong.
type recalc struct {
	book  *formulaBook
	edits map[bookPlace]string   // by the cell a save writes to
	kinds map[bookPlace]cellKind // of the edits that aren't formulas
	nodes []recalcFormula
	// order has the formulas to calculate, each after those it reads. A
	// stack overflow in excelize, which goes into every formula one reads,
	// can't be recovered from.
	order []int
	// alone says the one formula to calculate may read any cell.
	alone bool
	// results holds what the formulas in order came to, by node.
	results map[int]string
}

// recalcFormula is a formula of the workbook or, where one was edited, the
// edit.
type recalcFormula struct {
	bookFormula
	edited bool
	gone   bool // overwritten by an edit
	// dirty says its result may differ from the one shown.
	dirty bool
	// withheld says its result can't be known: it is not calculated.
	withheld bool
	// readsError is the error value it reads, if any.
	readsError string
}

// plan finds what edits, by sheet and cell, reach in b.
func (b *formulaBook) plan(edits map[bookPlace]string) *recalc {
	rc := &recalc{book: b, edits: edits}
	rc.nodes = make([]recalcFormula, len(b.formulas), len(b.formulas)+len(edits))
	for i, f := range b.formulas {
		rc.nodes[i] = recalcFormula{bookFormula: f}
	}
	var reached []sheetRange
	reach := func(i int) {
		if n := &rc.nodes[i]; !n.dirty && !n.gone {
			n.dirty = true
			reached = append(reached, sheetRange{n.sheet, n.out})
		}
	}
	for place, value := range edits {
		if c := b.sheets[place.sheet].cell(place.at); c != nil && c.formula >= 0 && rc.nodes[c.formula].at == place.at {
			old := &rc.nodes[c.formula]
			old.gone = true
			reached = append(reached, sheetRange{old.sheet, old.out})
		}
		reached = append(reached, sheetRange{place.sheet, cellAt(place.at)})
		if text, ok := strings.CutPrefix(value, "="); ok {
			rc.nodes = append(rc.nodes, recalcFormula{edited: true, bookFormula: bookFormula{
				sheet: place.sheet, at: place.at, text: text, out: cellAt(place.at), reads: b.names.reads(text, place.sheet, place.at),
			}})
		}
	}
	for i := range rc.nodes {
		if r := &rc.nodes[i].reads; r.volatile || r.dynamic || i >= len(b.formulas) {
			reach(i)
		}
	}
	index := b.index.clone()
	for len(reached) > 0 {
		r := reached[len(reached)-1]
		reached = reached[:len(reached)-1]
		index.take(r, reach)
	}
	rc.sort()
	return rc
}

// toCalculate says formula n has no result to read: it is dirty, or the
// file holds none.
func (n *recalcFormula) toCalculate() bool { return !n.gone && (n.dirty || !n.stored) }

// sort puts the dirty formulas, and those without a result that they read,
// in order. Formulas that read each other in a circle are withheld.
func (rc *recalc) sort() {
	b := rc.book
	type column struct{ sheet, col int }
	type cellOf struct{ row, node int }
	columns := map[column][]cellOf{}
	total := 0
	for i := range rc.nodes {
		n := &rc.nodes[i]
		if !n.toCalculate() {
			continue
		}
		total++
		cells := n.fills
		if cells == nil {
			cells = []gridCell{n.at}
		}
		for _, c := range cells {
			key := column{n.sheet, c.col}
			columns[key] = append(columns[key], cellOf{c.row, i})
		}
	}
	used := make([][]int, len(b.sheets)) // the columns with any, by sheet
	// next[key][i] leads to the first cell from i on not in order yet.
	next := map[column][]int{}
	for key, cells := range columns {
		slices.SortFunc(cells, func(a, z cellOf) int { return cmp.Compare(a.row, z.row) })
		used[key.sheet] = append(used[key.sheet], key.col)
		skip := make([]int, len(cells)+1)
		for i := range skip {
			skip[i] = i
		}
		next[key] = skip
	}
	for _, cols := range used {
		slices.Sort(cols)
	}
	find := func(skip []int, i int) int {
		for skip[i] != i {
			skip[i] = skip[skip[i]]
			i = skip[i]
		}
		return i
	}

	const visiting, done = 1, 2
	state := make([]uint8, len(rc.nodes))
	type visit struct{ node, read, col int }
	var stack []visit
	// unread is a formula v reads that is not in order yet, or -1.
	unread := func(v *visit) int {
		reads := rc.nodes[v.node].reads.ranges
		for ; v.read < len(reads); v.read, v.col = v.read+1, 0 {
			r := reads[v.read]
			cols := used[r.sheet]
			first, _ := slices.BinarySearch(cols, r.c1)
			for v.col = max(v.col, first); v.col < len(cols) && cols[v.col] <= r.c2; v.col++ {
				key := column{r.sheet, cols[v.col]}
				cells := columns[key]
				at, _ := slices.BinarySearchFunc(cells, r.r1, func(c cellOf, row int) int { return cmp.Compare(c.row, row) })
				if at = find(next[key], at); at < len(cells) && cells[at].row <= r.r2 {
					return cells[at].node
				}
			}
		}
		return -1
	}
	for i := range rc.nodes {
		if !rc.nodes[i].dirty || rc.nodes[i].gone || state[i] != 0 {
			continue
		}
		stack = append(stack, visit{node: i})
		state[i] = visiting
		for len(stack) > 0 {
			v := &stack[len(stack)-1]
			n := &rc.nodes[v.node]
			// One withheld needs nothing it reads.
			if !n.withheld {
				m := unread(v)
				if m >= 0 && state[m] == visiting {
					for j := len(stack) - 1; ; j-- {
						rc.nodes[stack[j].node].withheld = true
						if stack[j].node == m {
							break
						}
					}
					continue
				}
				if m >= 0 {
					state[m] = visiting
					stack = append(stack, visit{node: m})
					continue
				}
			}
			state[v.node] = done
			rc.order = append(rc.order, v.node)
			cells := n.fills
			if cells == nil {
				cells = []gridCell{n.at}
			}
			for _, c := range cells {
				key := column{n.sheet, c.col}
				of := columns[key]
				at, _ := slices.BinarySearchFunc(of, c.row, func(c cellOf, row int) int { return cmp.Compare(c.row, row) })
				for ; at < len(of) && of[at].row == c.row; at++ {
					next[key][at] = at + 1
				}
			}
			stack = stack[:len(stack)-1]
		}
	}

	// What a dynamic formula reads is known only when every cell it could
	// read is a plain value.
	for _, i := range rc.order {
		n := &rc.nodes[i]
		if n.reads.unsupported {
			n.withheld = true
		} else if n.reads.dynamic {
			rc.alone = total == 1 && len(b.errors) == 0
			n.withheld = !rc.alone
		}
	}
}

// cell is the sheet's cell at at, or nil when the XML has none.
func (sh *bookSheet) cell(at gridCell) *bookCell {
	i, ok := slices.BinarySearchFunc(sh.cells, at, func(c bookCell, at gridCell) int { return compareCells(c.at, at) })
	if !ok {
		return nil
	}
	return &sh.cells[i]
}

// classify finds what a save makes of the edits. isText says whether a
// style, by number, is for texts.
func (rc *recalc) classify(isText func(style int) bool) {
	rc.kinds = make(map[bookPlace]cellKind, len(rc.edits))
	for place, value := range rc.edits {
		if strings.HasPrefix(value, "=") {
			continue
		}
		sh := rc.book.sheets[place.sheet]
		c := sh.cell(place.at)
		wasText := c != nil && c.formula < 0 && c.kind > emptyText
		kind := kindOfText(value)
		if kind == numericText && isNumberEdit(value, wasText, isText(sh.styleOf(place.at))) {
			kind = valueCell
		}
		rc.kinds[place] = kind
	}
}

// sheetsXML is the XML of every sheet with only the cells the formulas to
// calculate read, by part: formulas without results, results without
// formulas, and the edits. Merged ranges are left out, since excelize would
// read the first cell's value from each of the others.
func (rc *recalc) sheetsXML() map[string][]byte {
	b := rc.book
	read := make([][]cellRange, len(b.sheets))
	calculated := make([]map[gridCell]int, len(b.sheets))
	for _, i := range rc.order {
		n := &rc.nodes[i]
		if n.withheld {
			continue
		}
		for _, r := range n.reads.ranges {
			read[r.sheet] = append(read[r.sheet], r.cellRange)
		}
		if calculated[n.sheet] == nil {
			calculated[n.sheet] = map[gridCell]int{}
		}
		calculated[n.sheet][n.at] = i
	}
	edits := make([]map[gridCell]string, len(b.sheets))
	for place, value := range rc.edits {
		if edits[place.sheet] == nil {
			edits[place.sheet] = map[gridCell]string{}
		}
		edits[place.sheet][place.at] = value
	}
	out := map[string][]byte{}
	for i, sh := range b.sheets {
		if sh.part != "" {
			out[sh.part] = rc.sheetXML(i, read[i], calculated[i], edits[i])
		}
	}
	return out
}

func (rc *recalc) sheetXML(sheet int, read []cellRange, calculated map[gridCell]int, edits map[gridCell]string) []byte {
	sh := rc.book.sheets[sheet]
	type cellOut struct {
		at gridCell
		c  *bookCell // nil for a cell the XML doesn't have
	}
	var cells []cellOut
	isRead := readTest(read, sh.cells, edits)
	for i := range sh.cells {
		c := &sh.cells[i]
		if i > 0 && sh.cells[i-1].at == c.at {
			continue
		}
		_, calc := calculated[c.at]
		if calc || rc.alone || isRead(c.at) {
			cells = append(cells, cellOut{c.at, c})
		}
	}
	for at := range edits {
		_, calc := calculated[at]
		if sh.cell(at) == nil && (calc || rc.alone || isRead(at)) {
			cells = append(cells, cellOut{at, nil})
		}
	}
	slices.SortFunc(cells, func(a, b cellOut) int { return compareCells(a.at, b.at) })

	var out bytes.Buffer
	prefix := writeRoot(&out, sh)
	out.WriteString("<" + prefix + "sheetData>")
	row := 0
	for _, o := range cells {
		if o.at.row != row {
			if row > 0 {
				out.WriteString("</" + prefix + "row>")
			}
			row = o.at.row
			out.WriteString("<" + prefix + `row r="` + ref{kind: rowRef, row: row}.String() + `">`)
		}
		open := "<" + prefix + `c r="` + o.at.String() + `"`
		if o.c != nil && o.c.style != "" {
			open += ` s="` + escapeXML(o.c.style) + `"`
		}
		value, edited := edits[o.at]
		i, calc := calculated[o.at]
		switch {
		case calc:
			out.WriteString(open + "><" + prefix + "f>" + escapeXML(cmp.Or(rc.nodes[i].reads.calc, rc.nodes[i].text)) + "</" + prefix + "f></" + prefix + "c>")
		case edited && rc.kinds[bookPlace{sheet, o.at}] == valueCell:
			out.WriteString(open + "><" + prefix + "v>" + value + "</" + prefix + "v></" + prefix + "c>")
		case edited:
			if !strings.HasPrefix(value, "=") { // else withheld
				out.WriteString(open + ` t="inlineStr"><` + prefix + "is><" + prefix + `t xml:space="preserve">` + escapeXML(value) +
					"</" + prefix + "t></" + prefix + "is></" + prefix + "c>")
			}
		case o.c.formula >= 0 && rc.nodes[o.c.formula].gone, o.c.formula >= 0 && rc.nodes[o.c.formula].toCalculate():
			// Withheld, and so is every formula that reads it.
		default:
			c := o.c
			xml := sh.data[c.start:c.end]
			tag := bytes.IndexAny(xml, " \t\r\n/>")
			out.Write(xml[:tag])
			if !c.named {
				out.WriteString(` r="` + o.at.String() + `"`)
			}
			if c.f1 > 0 {
				out.Write(xml[tag : c.f1-c.start])
				tag = c.f2 - c.start
			}
			out.Write(xml[tag:])
		}
	}
	if row > 0 {
		out.WriteString("</" + prefix + "row>")
	}
	out.WriteString("</" + prefix + "sheetData></" + prefix + "worksheet>")
	return out.Bytes()
}

// readTest returns a test for whether any of read holds a cell, for the
// columns the sheet has cells in.
func readTest(read []cellRange, cells []bookCell, edits map[gridCell]string) func(gridCell) bool {
	slices.SortFunc(read, func(a, b cellRange) int {
		return cmp.Or(cmp.Compare(a.r1, b.r1), cmp.Compare(a.r2, b.r2), cmp.Compare(a.c1, b.c1), cmp.Compare(a.c2, b.c2))
	})
	read = slices.Compact(read)
	last := 0
	for _, c := range cells {
		last = max(last, c.at.col)
	}
	for c := range edits {
		last = max(last, c.col)
	}
	type rows struct{ r1, r2 int }
	columns := make([][]rows, last+1) // apart and in order
	for _, r := range read {
		for col := r.c1; col <= min(r.c2, last); col++ {
			of := columns[col]
			if n := len(of); n > 0 && r.r1 <= of[n-1].r2+1 {
				of[n-1].r2 = max(of[n-1].r2, r.r2)
			} else {
				columns[col] = append(of, rows{r.r1, r.r2})
			}
		}
	}
	return func(at gridCell) bool {
		of := columns[at.col]
		i, _ := slices.BinarySearchFunc(of, at.row, func(r rows, row int) int { return cmp.Compare(r.r2, row) })
		return i < len(of) && of[i].r1 <= at.row
	}
}

// writeRoot writes the start tag of sh's root element, and returns the
// prefix, colon included, its elements have.
func writeRoot(out *bytes.Buffer, sh *bookSheet) (prefix string) {
	out.WriteString("<")
	var attrs strings.Builder
	for _, a := range sh.root.Attr {
		name := a.Name.Local
		switch a.Name.Space {
		case "xmlns":
			name = "xmlns:" + name
			if a.Value == sh.root.Name.Space && prefix == "" {
				prefix = a.Name.Local + ":"
			}
		case "":
		default:
			continue // mc:Ignorable and the like
		}
		attrs.WriteString(" " + name + `="` + escapeXML(a.Value) + `"`)
	}
	if attr(sh.root, "xmlns") == sh.root.Name.Space {
		prefix = ""
	}
	out.WriteString(prefix + "worksheet" + attrs.String() + ">")
	return prefix
}

// placeEdits is snap's edits by the cells a save writes them to, in its
// order: of two that reach the same cell of a merged range, the last stays.
func (b *formulaBook) placeEdits(snap PreviewSnapshot) map[bookPlace]string {
	cells := make([]PreviewCell, 0, len(snap.Edits))
	for c := range snap.Edits {
		cells = append(cells, c)
	}
	slices.SortFunc(cells, PreviewCell.compare)
	edits := make(map[bookPlace]string, len(cells))
	for _, c := range cells {
		edits[b.place(c, snap.HeaderRows)] = snap.Edits[c]
	}
	return edits
}

func (b *formulaBook) place(c PreviewCell, headerRows int) bookPlace {
	return bookPlace{c.Sheet, b.sheets[c.Sheet].target(gridCell{c.Col + 1, c.Row + headerRows + 1})}
}

// calculate calculates the formulas in order with calc. It returns false
// once stop reports true.
//
// excelize gives a formula that reads a cell without a result, or with an
// error, a value all the same: SUM takes it for 0. So one that reads a
// withheld formula is withheld too, and one that reads an error value keeps
// its result only when that is the same error, or it is made to read one
// (see formulaReads.guarded). It also takes some kinds of cell for others;
// see formulaReads for which formulas that makes wrong.
func (rc *recalc) calculate(calc func(sheet int, at gridCell) (string, error), stop func() bool) bool {
	rc.results = map[int]string{}
	b := rc.book
	// index finds the formulas in order that read a cell, but for those
	// ranges except names.
	index := func(which func(*formulaReads) bool, except func(*formulaReads) []int) *rangeIndex {
		return newRangeIndex(len(rc.order), func(i int) []sheetRange {
			n := &rc.nodes[rc.order[i]]
			if n.withheld || !which(&n.reads) {
				return nil
			}
			skip := except(&n.reads)
			if skip == nil {
				return n.reads.ranges
			}
			var ranges []sheetRange
			for j, r := range n.reads.ranges {
				if !slices.Contains(skip, j) {
					ranges = append(ranges, r)
				}
			}
			return ranges
		})
	}
	all := func(*formulaReads) bool { return true }
	none := func(*formulaReads) []int { return nil }
	readWithheld := index(all, none)
	readError := index(all, func(r *formulaReads) []int { return r.guarded })
	readNumericText := index(func(r *formulaReads) bool { return r.functions }, func(r *formulaReads) []int { return r.textsOK })
	readText := index(func(r *formulaReads) bool { return r.textsFail }, none)
	readCriterion := index(func(r *formulaReads) bool { return r.criteria }, none)
	readExactly := index(func(r *formulaReads) bool { return r.exact != nil }, func(r *formulaReads) []int {
		var others []int
		for j := range r.ranges {
			if !slices.Contains(r.exact, j) {
				others = append(others, j)
			}
		}
		return others
	})

	withhold := func(i int) {
		rc.nodes[i].withheld = true
		reached := []int{i}
		for len(reached) > 0 {
			n := &rc.nodes[reached[len(reached)-1]]
			reached = reached[:len(reached)-1]
			readWithheld.take(sheetRange{n.sheet, n.out}, func(j int) {
				if j = rc.order[j]; !rc.nodes[j].withheld {
					rc.nodes[j].withheld = true
					reached = append(reached, j)
				}
			})
		}
	}
	withholdReader := func(j int) { withhold(rc.order[j]) }
	hasError := func(r sheetRange, value string) {
		readError.take(r, func(j int) {
			n := &rc.nodes[rc.order[j]]
			if n.readsError != "" && n.readsError != value {
				n.readsError = "several" // which one it gives isn't known
			} else {
				n.readsError = value
			}
		})
	}
	hasKind := func(r sheetRange, kind cellKind) {
		if kind < emptyText {
			return
		}
		readText.take(r, withholdReader)
		switch kind {
		case numericText:
			readNumericText.take(r, withholdReader)
			if rc.alone {
				withholdReader(0)
			}
		case criterionText:
			readCriterion.take(r, withholdReader)
		}
	}
	// kept says a cell of the file still holds what it did.
	kept := func(sheet int, c *bookCell) bool {
		if _, edited := rc.edits[bookPlace{sheet, c.at}]; edited {
			return false
		}
		return c.formula < 0 || !rc.nodes[c.formula].gone && !rc.nodes[c.formula].toCalculate()
	}

	for _, i := range rc.order {
		if rc.nodes[i].withheld {
			withhold(i)
		}
	}
	for i, sh := range b.sheets {
		for j := range sh.cells {
			if c := &sh.cells[j]; c.kind >= emptyText && kept(i, c) {
				hasKind(sheetRange{i, cellAt(c.at)}, c.kind)
			}
		}
	}
	for place, kind := range rc.kinds {
		hasKind(sheetRange{place.sheet, cellAt(place.at)}, kind)
	}
	for _, e := range b.errors {
		if kept(e.at.sheet, b.sheets[e.at.sheet].cell(e.at.at)) {
			hasError(sheetRange{e.at.sheet, cellAt(e.at.at)}, e.value)
		}
	}
	for _, i := range rc.order {
		if stop() {
			return false
		}
		n := &rc.nodes[i]
		if n.withheld {
			continue
		}
		if n.reads.blanksFail && rc.readsKind(n, blankCell) {
			withhold(i)
			continue
		}
		v, err := calc(n.sheet, n.at)
		out := sheetRange{n.sheet, n.out}
		switch {
		case n.readsError != "" && v != n.readsError,
			n.readsError == "" && err != nil && !isErrorValue(v, err, n.reads.functions),
			// Excel gives 0 for an empty cell, and FALSE where IF has
			// nothing to give.
			v == "" && !n.reads.emptyText && !rc.readsKind(n, emptyText):
			withhold(i)
			continue
		case err != nil || strings.HasPrefix(v, "#") && errorLen(v) == len(v): // it may pass on one it reads
			hasError(out, v)
		case v == "":
			hasKind(out, emptyText)
		case v != "TRUE" && v != "FALSE":
			if kind := kindOfText(v); kind != numericText { // else a number
				hasKind(out, kind)
			} else if n.reads.inexact || strings.Contains(v, ".") {
				readExactly.take(out, withholdReader)
			}
		}
		rc.results[i] = v
	}
	return true
}

// readsKind reports whether n reads a cell that is of kind, blankCell or
// emptyText.
func (rc *recalc) readsKind(n *recalcFormula, kind cellKind) bool {
	is := func(place bookPlace) bool {
		if value, edited := rc.edits[place]; edited {
			return value == "" && kind == emptyText
		}
		c := rc.book.sheets[place.sheet].cell(place.at)
		if c == nil {
			return kind == blankCell
		}
		if c.formula < 0 {
			return c.kind == kind
		}
		f := &rc.nodes[c.formula]
		if f.gone {
			return kind == blankCell
		}
		if f.toCalculate() {
			return rc.results[int(c.formula)] == "" && kind == emptyText
		}
		return c.kind == kind
	}
	for _, r := range n.reads.ranges {
		// More cells than the sheet has are not all filled.
		if (r.c2-r.c1+1)*(r.r2-r.r1+1) > len(rc.book.sheets[r.sheet].cells)+len(rc.edits) {
			if kind == blankCell {
				return true
			}
			continue
		}
		for row := r.r1; row <= r.r2; row++ {
			for col := r.c1; col <= r.c2; col++ {
				if is(bookPlace{r.sheet, gridCell{col, row}}) {
					return true
				}
			}
		}
	}
	return false
}

// isErrorValue reports whether err, which excelize gave with v, is the
// error value v as Excel would calculate it, and not excelize failing at
// something Excel can do. #VALUE! and #REF! stand for both, told apart by
// err, but not where a function is given a text; #NAME? is always a name or
// function excelize doesn't know.
func isErrorValue(v string, err error, functions bool) bool {
	switch v {
	case "#DIV/0!", "#N/A", "#NULL!", "#NUM!":
		return true
	case "#VALUE!", "#REF!":
		return err.Error() == v && !functions
	}
	return false
}

// publish puts what the formulas' cells show into values, by data row and
// column: those the edits reach, the edited ones, and the cells merged with
// either.
func (rc *recalc) publish(snap PreviewSnapshot, values map[PreviewCell]PreviewValue) {
	show := func(sheet int, at gridCell, v PreviewValue) {
		put := func(at gridCell) {
			values[PreviewCell{sheet, at.row - snap.HeaderRows - 1, at.col - 1}] = v
		}
		put(at)
		sh := rc.book.sheets[sheet]
		if m, merged := sh.merges[at]; merged && len(sh.cells) > 0 {
			// As at opening, no row is added below the last.
			for row := m.r1; row <= min(m.r2, sh.cells[len(sh.cells)-1].at.row); row++ {
				for col := m.c1; col <= m.c2; col++ {
					put(gridCell{col, row})
				}
			}
		}
	}
	edited := map[bookPlace]PreviewValue{}
	for i := range rc.nodes {
		n := &rc.nodes[i]
		if n.gone {
			for _, at := range n.fills { // a save leaves these empty
				if at != n.at {
					show(n.sheet, at, PreviewValue{})
				}
			}
			continue
		}
		if !n.dirty {
			continue
		}
		v := PreviewValue{"=" + n.text, errWithheld}
		if result, ok := rc.results[i]; ok && !n.withheld {
			v = PreviewValue{Value: result}
		}
		if n.edited {
			edited[bookPlace{n.sheet, n.at}] = v
		}
		if n.fills == nil {
			show(n.sheet, n.at, v)
		}
		for _, at := range n.fills {
			show(n.sheet, at, v)
		}
	}
	for c, value := range snap.Edits {
		if !strings.HasPrefix(value, "=") {
			continue
		}
		place := rc.book.place(c, snap.HeaderRows)
		v, ok := edited[place]
		if !ok { // another edit of the same merged range came later
			v = PreviewValue{Value: rc.edits[place]}
		}
		values[c] = v
	}
}
