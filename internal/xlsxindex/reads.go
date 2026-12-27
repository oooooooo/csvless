package xlsxindex

import (
	"regexp"
	"slices"
	"strings"
)

// sheetRange is a range of cells on one sheet, by the sheet's index.
type sheetRange struct {
	sheet int
	cellRange
}

func (r cellRange) overlaps(q cellRange) bool {
	return r.c1 <= q.c2 && q.c1 <= r.c2 && r.r1 <= q.r2 && q.r1 <= r.r2
}

func cellAt(c gridCell) cellRange { return cellRange{c.col, c.row, c.col, c.row} }

// formulaReads is what a formula's result depends on.
type formulaReads struct {
	ranges []sheetRange
	// guarded are the numbers of those that go straight to a function
	// made for error values, such as ISERROR: excelize gets those right,
	// where it takes an error for nothing elsewhere.
	guarded []int
	// volatile marks a result that can change with no cell changing, such
	// as NOW's. Excel calculates those after every edit.
	volatile bool
	// dynamic marks a formula whose text doesn't say which cells it reads,
	// such as INDIRECT's: any edit may change its result.
	dynamic bool
	// unsupported marks a formula excelize may calculate to a wrong value
	// without an error, which is worse than having none.
	unsupported bool

	// The rest says for which kinds of cell excelize would give another
	// value than Excel, as measured against Excel 16.

	// functions says the formula calls one or compares: a numeric text it
	// reads is then a number to excelize, except in textsOK, by number in
	// ranges.
	functions bool
	textsOK   []int
	// booleansOK are the ranges in which it reads TRUE and FALSE as Excel
	// does.
	booleansOK []int
	// keys are the cells whose value it looks for in others, except those
	// it first tests for being empty: an empty key is wrong, and so is a
	// number where lookups finds numbers kept as texts.
	keys    []int
	lookups []int
	across  bool // it looks along rows
	// passed are the ranges of which IF and the like give a cell as it is: 0
	// when empty.
	passed []passedRange
	// tested are the cells read only where IF has found them not empty.
	tested []int
	// textsFail is for one that is wrong when any text is read, blanksFail
	// when an empty cell is, criteria when a text is that means a
	// comparison.
	textsFail, blanksFail, criteria bool
	emptyFails                      bool // when an empty text is
	// compared are the ranges in which any text makes it wrong.
	compared     []int
	decimalsFail bool // when a number with decimals is
	// givesText says a number it gives may be a text.
	givesText bool
	// counted are the ranges whose texts it gives a number for.
	counted []int
	// exact are the ranges, by number, whose numbers it compares for being
	// equal: Excel does so to 15 digits, excelize to the last bit, and
	// inexact marks a formula whose number may be off by that, as every
	// ROUND to decimals is.
	exact   []int
	inexact bool
	// emptyText says the formula can give an empty text of its own.
	emptyText bool
	// calc is what excelize has to calculate instead of the formula's
	// text, when that differs: it takes A1="" for false in an empty A1.
	calc string
}

var (
	volatileFunctions = []string{"NOW", "RAND", "RANDARRAY", "RANDBETWEEN", "TODAY"}
	dynamicFunctions  = []string{"CELL", "INDIRECT", "INFO", "OFFSET"}
	errorFunctions    = []string{"ERROR.TYPE", "IFERROR", "IFNA", "ISERR", "ISERROR", "ISNA"}
	// Those that read more of a cell than its value (whether it holds a
	// formula, and which; whether its row is hidden), and those that give
	// names to values.
	unsupportedFunctions = []string{
		"AGGREGATE", "FORMULATEXT", "ISFORMULA", "LAMBDA", "LET", "SUBTOTAL",
		// Wrong even for plain numbers.
		"AVEDEV", "COVAR", "COVARIANCE.P", "COVARIANCE.S", "DOLLAR", "FINDB", "HARMEAN", "LEFTB", "LOOKUP", "MIDB", "NORM.INV",
		"NORM.S.INV", "NORMINV", "NORMSINV", "NPV", "REPLACEB", "RIGHTB", "SEARCHB", "SECOND",
	}
	// Those that take a cell's text as it is.
	textFunctions = []string{
		"CONCAT", "CONCATENATE", "COUNTA", "COUNTBLANK", "HLOOKUP", "INDEX", "ISBLANK", "LEFT", "LEN", "LOWER", "MATCH", "MID",
		"RIGHT", "SUBSTITUTE", "TEXTJOIN", "TRIM", "UPPER", "VALUE", "VLOOKUP", "XLOOKUP",
	}
	// Those that look for a number, and in which arguments.
	exactArguments = map[string][]int{
		"HLOOKUP": {0}, "MATCH": {0, 1}, "SWITCH": nil, "VLOOKUP": {0}, "XLOOKUP": {0, 1}, "XMATCH": {0, 1},
		"AVERAGEIF": {0, 1}, "SUMIF": {0, 1},
		"AVERAGEIFS": nil, "COUNTIF": nil, "COUNTIFS": nil, "MAXIFS": nil, "MINIFS": nil, "SUMIFS": nil, // all
	}
	roundingFunctions = []string{"CEILING", "CEILING.MATH", "FLOOR", "FLOOR.MATH", "MROUND", "ROUND", "ROUNDDOWN", "ROUNDUP", "TRUNC"}
	booleanFunctions  = []string{
		"AND", "CONCAT", "CONCATENATE", "COUNTA", "COUNTBLANK", "HLOOKUP", "INDEX", "ISBLANK", "ISERR", "ISERROR", "ISNA", "NOT",
		"OR", "TEXTJOIN", "VLOOKUP", "XLOOKUP", "XOR",
	}
	// Those that give TRUE or FALSE. IF takes 6 for FALSE in excelize.
	logicalFunctions = []string{
		"AND", "EXACT", "FALSE", "ISBLANK", "ISERR", "ISERROR", "ISEVEN", "ISLOGICAL", "ISNA", "ISNONTEXT", "ISNUMBER", "ISODD",
		"ISTEXT", "NOT", "OR", "TRUE", "XOR",
	}
	// Those that give a text, which Excel takes for no number.
	textResults = []string{
		"CONCAT", "CONCATENATE", "LEFT", "LOWER", "MID", "REPLACE", "REPT", "RIGHT", "SUBSTITUTE", "TEXT", "TEXTJOIN", "TRIM", "UPPER",
	}
	countingFunctions = []string{"COUNTA", "COUNTBLANK", "ISBLANK", "LEN", "MATCH", "VALUE"}
	placeFunctions    = []string{"COLUMN", "COLUMNS", "ROW", "ROWS"}
	criteriaFunctions = []string{"AVERAGEIF", "AVERAGEIFS", "COUNTIF", "COUNTIFS", "MAXIFS", "MINIFS", "SUMIF", "SUMIFS"}
)

// bookNames is what names in a workbook's formulas stand for.
type bookNames struct {
	sheets  []string
	defined map[string][]definedName // by name in lower case
	tables  map[string]sheetRange    // by name in lower case, header row included
}

type definedName struct {
	sheet int // whose formulas see it, or -1 for all
	text  string
}

// reads finds what formula reads, as text without the leading "=", in cell
// at of sheet index sheet. What it can't tell makes the formula dynamic or
// unsupported, never silently incomplete.
func (b *bookNames) reads(formula string, sheet int, at gridCell) formulaReads {
	p := readsParser{book: b, sheet: sheet, at: at}
	p.parse(formula)
	return p.out
}

type readsParser struct {
	book  *bookNames
	sheet int
	at    gridCell
	// named says the text is a defined name's, not a cell's formula.
	named bool
	out   formulaReads
	calls []readsCall // the open parentheses
	// calc is out.calc up to copied, where the formula's text goes on.
	calc   strings.Builder
	equals bool // it compares numbers for being equal
	joins  bool // it has an &
	// measures says it takes a number's digits for a text.
	measures bool
	// lastCall is the function called last, when it gives a text.
	lastCall           string
	lastStart, lastEnd int // where it is in the text
	copied             int
}

// readsCall is one open parenthesis: a function's, or a plain one.
type readsCall struct {
	function string
	start    int            // where it is in the text
	args     [][]sheetRange // what each argument reads directly
	logical  bool           // the argument being read gives TRUE or FALSE
	// filled are the cells an IF, by argument, reads only when not empty.
	filled map[int][]sheetRange
}

// passedRange is a range read only where IF has found the cells filled not
// empty.
type passedRange struct {
	sheetRange
	filled []sheetRange
}

// passesOn says whether function gives argument number arg, or a cell of it,
// as it is.
func passesOn(function string, arg int) bool {
	switch function {
	case "IFERROR", "IFNA":
		return true
	case "CHOOSE", "IF", "SWITCH":
		return arg > 0
	case "HLOOKUP", "IFS", "VLOOKUP":
		return arg%2 == 1
	case "INDEX":
		return arg == 0
	case "XLOOKUP":
		return arg >= 2
	}
	return false
}

func (p *readsParser) unknown() { p.out.dynamic, p.out.unsupported = true, true }

func (p *readsParser) add(r sheetRange) {
	if n := len(p.calls); n > 0 && slices.Contains(placeFunctions, p.calls[n-1].function) {
		return // it reads no cell
	}
	p.out.ranges = append(p.out.ranges, r)
	var filled []sheetRange
	for _, c := range p.calls {
		filled = append(filled, c.filled[len(c.args)-1]...)
	}
	if slices.Contains(filled, r) {
		p.out.tested = append(p.out.tested, len(p.out.ranges)-1)
	}
	for _, c := range slices.Backward(p.calls) {
		if c.function == "" {
			continue
		}
		if passesOn(c.function, len(c.args)-1) {
			p.out.passed = append(p.out.passed, passedRange{r, filled})
		}
		break
	}
	if n := len(p.calls); n > 0 {
		args := p.calls[n-1].args
		if p.calls[n-1].function == "CONCATENATE" && (r.c1 != r.c2 || r.r1 != r.r2) {
			p.out.unsupported = true // it joins them all
		}
		if key, table := keyArgument(p.calls[n-1].function, len(args)-1); key {
			p.out.keys = append(p.out.keys, len(p.out.ranges)-1)
		} else if table {
			p.out.lookups = append(p.out.lookups, len(p.out.ranges)-1)
			p.out.across = p.out.across || p.calls[n-1].function == "HLOOKUP"
		}
		if which, ok := exactArguments[p.calls[n-1].function]; ok && (which == nil || slices.Contains(which, len(args)-1)) {
			p.out.exact = append(p.out.exact, len(p.out.ranges)-1)
		}
		args[len(args)-1] = append(args[len(args)-1], r)
	} else if !p.named && (r.c1 != r.c2 || r.r1 != r.r2) {
		// A range where one value belongs: Excel takes the cell in line
		// with the formula, or fills more cells.
		p.out.unsupported = true
	}
}

func (p *readsParser) parse(s string) {
	braces := 0
	// afterRef and spaced find the operator that is a space: the cells two
	// ranges share.
	afterRef, spaced := false, false
	for i := 0; i < len(s); {
		c := s[i]
		wasRef := afterRef
		switch {
		case c == ' ' || c == '\n' || c == '\r' || c == '\t':
			spaced = true
			i++
			continue
		case c == '\'' || c == '[' || isWordByte(c):
			if wasRef && spaced {
				p.out.unsupported = true
			}
		}
		afterRef, spaced = false, false
		switch {
		case c == '"':
			n := quotedLen(s[i:])
			if n < 0 {
				p.unknown()
				return
			}
			p.literal(s, i, i+n)
			i += n
		case c == '\'':
			n := quotedLen(s[i:])
			if n < 0 || i+n >= len(s) || s[i+n] != '!' {
				p.unknown()
				return
			}
			start, before := i, len(p.out.ranges)
			i += n + 1
			i += p.onSheet(strings.ReplaceAll(s[start+1:start+n-1], "''", "'"), s[i:])
			afterRef = true
			i = p.argument(s, start, i, before)
		case c == '[':
			// Another workbook's cells, which no edit here changes, but
			// excelize can't read; or a table's columns without its name.
			n := bracketLen(s[i:])
			if n < 0 {
				p.unknown()
				return
			}
			i += n
			sheet := wordLen(s[i:])
			if sheet == 0 || i+sheet >= len(s) || s[i+sheet] != '!' {
				p.unknown()
				return
			}
			p.out.unsupported = true
			i += sheet + 1
			i += rangeLen(s[i:])
		case c == '#':
			// An error value, which excelize takes for nothing, or the
			// cells a formula fills (A1#).
			p.unknown()
			i += errorLen(s[i:])
		case isWordByte(c):
			var n int
			start, before := i, len(p.out.ranges)
			n, afterRef = p.word(s[i:])
			i += n
			if s[i-1] == '(' {
				p.calls[len(p.calls)-1].start = start
			}
			if afterRef {
				i = p.argument(s, start, i, before)
			}
		case c == '{':
			braces++
			i++
		case c == '}':
			braces--
			i++
		case c == '(':
			p.calls = append(p.calls, readsCall{args: make([][]sheetRange, 1)})
			i++
		case c == ')':
			if len(p.calls) == 0 {
				p.unknown()
				return
			}
			p.endCall(s[:i])
			afterRef = true
			i++
		case c == ',' && braces == 0:
			n := len(p.calls)
			if n == 0 || p.calls[n-1].function == "" {
				p.out.unsupported = true // ranges joined into one
			} else {
				p.endArgument()
				p.calls[n-1].args = append(p.calls[n-1].args, nil)
			}
			i++
		case c == ':', c == '!':
			// Between anything but two plain references: A1:INDEX(...).
			p.unknown()
			i++
		case c == '=', c == '<', c == '>':
			p.out.functions = true
			if n := len(p.calls); n > 0 {
				p.calls[n-1].logical = true
				if len(p.calls[n-1].args) == 1 {
					p.calls[n-1].filled = nil // it tests more than that
				}
			}
			operator := comparisonAfter.FindString(s[i:])
			if (operator == "=" || operator == "<>") && !harmlessBefore.MatchString(s[:i]) && !harmlessAfter.MatchString(s[i+len(operator):]) {
				p.equals = true
				if p.lastCall != "" && strings.HasSuffix(strings.TrimRight(s[:i], " \t\r\n"), ")") {
					p.out.unsupported = true // a number would equal the text
				}
			}
			if strings.IndexByte("<>", operator[0]) >= 0 && operator != "<>" && (booleanBefore.MatchString(s[:i]) || booleanAfter.MatchString(s[i+len(operator):])) {
				p.out.unsupported = true
			}
			i += len(operator)
		case c == '&':
			p.joins, p.out.givesText = true, true
			i++
		case c == '@':
			p.out.unsupported = true
			i++
		default:
			i++
		}
	}
	if len(p.calls) > 0 {
		p.unknown()
	}
	if p.equals {
		p.out.exact = p.out.exact[:0]
		for i := range p.out.ranges {
			p.out.exact = append(p.out.exact, i)
		}
		p.out.unsupported = p.out.unsupported || p.out.inexact || p.joins
		// An empty cell equals an empty text and FALSE too.
		p.out.blanksFail = true
		if bare := quoted.ReplaceAllString(s, ""); inexactNumbers.MatchString(bare) {
			p.out.decimalsFail = arithmetic.MatchString(bare) || strings.Contains(bare, "/")
			p.out.unsupported = p.out.unsupported || p.out.decimalsFail
		} else {
			p.out.decimalsFail = arithmetic.MatchString(bare)
		}
	}
	if p.joins || p.measures {
		// It shows every digit, where Excel keeps 15.
		p.out.unsupported = p.out.unsupported || p.out.inexact
		p.out.exact = p.out.exact[:0]
		for i := range p.out.ranges {
			p.out.exact = append(p.out.exact, i)
		}
	}
	if p.copied > 0 {
		p.out.calc = p.calc.String() + s[p.copied:]
	}
}

var (
	comparisonBefore = regexp.MustCompile(`(<>|[<>]=?|=)\s*$`)
	comparisonAfter  = regexp.MustCompile(`^\s*(<>|[<>]=?|=)`)
	// What a number that is off by one bit still compares right with: a
	// text, and 0.
	harmlessBefore = regexp.MustCompile(`("|(^|[^\w.])0)\s*$`)
	harmlessAfter  = regexp.MustCompile(`^\s*("|0\s*($|[^\w.\s]))`)
	booleanBefore  = regexp.MustCompile(`(?i)(^|\W)(TRUE|FALSE)\s*$`)
	booleanAfter   = regexp.MustCompile(`(?i)^\s*(TRUE|FALSE)(\W|$)`)
	arithmetic     = regexp.MustCompile(`[-+*^%]`)
	inexactNumbers = regexp.MustCompile(`/|\d?\.\d`)
	quoted         = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	// The last argument of a rounding function that gives whole numbers.
	wholeDigits = regexp.MustCompile(`,\s*(0|-\d+)\s*$`)
	wholeStep   = regexp.MustCompile(`,\s*-?\d+\s*$`)
	emptyTest   = regexp.MustCompile(`^\s*(=|<>)\s*""\s*($|[,)])`)
)

// literal looks at the quoted text s[from:to], for what excelize takes for
// something else beside a comparison, or as a criterion.
func (p *readsParser) literal(s string, from, to int) {
	text := s[from+1 : to-1]
	p.out.emptyText = p.out.emptyText || text == ""
	p.out.givesText = p.out.givesText || kindOfText(text) == numericText
	if slices.ContainsFunc(p.calls, func(c readsCall) bool { return slices.Contains(criteriaFunctions, c.function) }) {
		if isCriterion(text) {
			// Only what it is compared with counts, where that is plain.
			call := p.calls[len(p.calls)-1]
			key, _ := keyArgument(call.function, len(call.args)-1)
			var compared []sheetRange
			if key {
				compared = call.args[len(call.args)-2]
			}
			for i, r := range p.out.ranges {
				if len(compared) == 0 || slices.Contains(compared, r) {
					p.out.compared = append(p.out.compared, i)
				}
			}
			p.out.textsFail = p.out.textsFail || len(compared) == 0
		}
		p.out.emptyFails = p.out.emptyFails || text == ""
		p.out.blanksFail = p.out.blanksFail || text == "" || text == "*" || text[0] == '=' || strings.HasPrefix(text, "<>")
	}
	operator, before := "", comparisonBefore.FindStringSubmatchIndex(s[:from])
	if before != nil {
		operator = s[before[2]:before[3]]
	} else if after := comparisonAfter.FindStringSubmatch(s[to:]); after != nil {
		operator = after[1]
	}
	switch kind := kindOfText(text); {
	case operator == "":
	case operator != "=" && operator != "<>":
		p.out.unsupported = true // it puts "a" after "B"
	case kind == emptyText:
		p.out.blanksFail = true
	case kind == numericText && (before == nil || !p.endsWithText(s[:before[2]])):
		p.out.unsupported = true // a number would equal it
	}
}

// endsWithText reports whether what a comparison after s compares is one
// call that gives a text.
func (p *readsParser) endsWithText(s string) bool {
	if s = strings.TrimRight(s, " \t\r\n"); p.lastCall == "" || len(s) != p.lastEnd {
		return false
	}
	start := strings.TrimRight(s[:p.lastStart], " \t\r\n")
	return start == "" || start[len(start)-1] == '(' || start[len(start)-1] == ','
}

// argument looks at the reference s[from:to] and what follows it, when it
// starts an argument, and returns where to read on. before is how many
// ranges came before it.
func (p *readsParser) argument(s string, from, to, before int) int {
	start := strings.TrimRight(s[:from], " \t\r\n")
	if p.named || len(p.out.ranges) != before+1 || start != "" && start[len(start)-1] != '(' && start[len(start)-1] != ',' {
		return to
	}
	r := p.out.ranges[before]
	single := r.c1 == r.c2 && r.r1 == r.r2
	if m := emptyTest.FindStringSubmatchIndex(s[to:]); m != nil && single {
		p.out.functions, p.out.emptyText = true, true
		p.out.textsOK, p.out.booleansOK = append(p.out.textsOK, before), append(p.out.booleansOK, before)
		p.testsEmpty(s, r, s[to+m[2]:to+m[3]] == "=")
		if n := len(p.calls); n > 0 {
			p.calls[n-1].logical = true
		}
		p.calc.WriteString(s[p.copied:from] + "(LEN(" + s[from:to] + ")" + s[to+m[2]:to+m[3]] + "0)")
		p.copied = to + strings.Index(s[to:], `""`) + 2
		return p.copied
	}
	rest := strings.TrimLeft(s[to:], " \t\r\n")
	if n := len(p.calls); n > 0 && rest != "" && (rest[0] == ',' || rest[0] == ')') {
		call := p.calls[n-1]
		if slices.Contains(textFunctions, call.function) {
			p.out.textsOK = append(p.out.textsOK, before)
		}
		if slices.Contains(countingFunctions, call.function) {
			p.out.counted = append(p.out.counted, before)
		}
		if slices.Contains(booleanFunctions, call.function) {
			p.out.booleansOK = append(p.out.booleansOK, before)
		}
		if !single {
			return to
		}
		if slices.Contains(errorFunctions, call.function) {
			p.out.guarded = append(p.out.guarded, before)
		}
		if call.function == "IFERROR" || call.function == "IFNA" || call.function == "IF" && len(call.args) > 1 {
			p.out.textsOK = append(p.out.textsOK, before)
		}
	}
	return to
}

// testsEmpty notes that the argument being read is r="" when equal is set,
// or else r<>"". Where that alone, or in OR and AND, is what an IF tests, one
// of the IF's other arguments is read only when r is not empty.
func (p *readsParser) testsEmpty(s string, r sheetRange, equal bool) {
	n := len(p.calls)
	function, filled := "AND", 1
	if equal {
		function, filled = "OR", 2
	}
	if n > 1 && p.calls[n-1].function == function && strings.HasSuffix(strings.TrimRight(s[:p.calls[n-1].start], " \t\r\n"), "(") {
		n--
	}
	if n == 0 || p.calls[n-1].function != "IF" || len(p.calls[n-1].args) != 1 {
		return
	}
	call := &p.calls[n-1]
	if call.filled == nil {
		call.filled = map[int][]sheetRange{}
	}
	call.filled[filled] = append(call.filled[filled], r)
}

// keyArgument says whether argument number arg of function is what it looks
// for, or where it looks.
func keyArgument(function string, arg int) (key, table bool) {
	switch function {
	case "HLOOKUP", "MATCH", "VLOOKUP", "XLOOKUP", "XMATCH":
		return arg == 0, arg == 1
	case "AVERAGEIF", "COUNTIF", "SUMIF":
		return arg == 1, false
	case "COUNTIFS":
		return arg%2 == 1, false
	case "AVERAGEIFS", "MAXIFS", "MINIFS", "SUMIFS":
		return arg > 0 && arg%2 == 0, false
	}
	return false, false
}

// endArgument looks at the argument just read of the innermost call.
func (p *readsParser) endArgument() {
	call := &p.calls[len(p.calls)-1]
	arg := len(call.args) - 1
	if !call.logical && (call.function == "IF" && arg == 0 || call.function == "IFS" && arg%2 == 0) {
		p.out.unsupported = true
	}
	if call.logical && call.function == "IF" && arg > 0 {
		p.out.unsupported = true // it gives 1 for TRUE
	}
	call.logical = false
}

// endCall takes the innermost call off, whose last argument s ends with.
func (p *readsParser) endCall(s string) {
	p.endArgument()
	call := p.calls[len(p.calls)-1]
	p.calls = p.calls[:len(p.calls)-1]
	if n := len(p.calls); n > 0 && slices.Contains(logicalFunctions, call.function) {
		p.calls[n-1].logical = true
	}
	p.out.givesText = p.out.givesText || slices.Contains(textResults, call.function)
	p.measures = p.measures || call.function == "LEN" || call.function != "TEXT" && slices.Contains(textResults, call.function)
	p.lastCall, p.lastStart, p.lastEnd = "", call.start, len(s)+1
	if slices.Contains(textResults, call.function) {
		p.lastCall = call.function
	}
	if slices.Contains(roundingFunctions, call.function) && len(call.args) > 1 {
		whole := wholeDigits
		if strings.HasPrefix(call.function, "CEILING") || strings.HasPrefix(call.function, "FLOOR") || call.function == "MROUND" {
			whole = wholeStep
		}
		p.out.inexact = p.out.inexact || !whole.MatchString(s)
	}
	switch call.function {
	case "SUMIF", "AVERAGEIF":
		// Excel reads as many cells of the third argument as of the first;
		// excelize, only those named.
		if len(call.args) < 3 {
			return
		}
		test, sum := call.args[0], call.args[2]
		if len(test) != 1 || len(sum) != 1 || test[0].c2-test[0].c1 != sum[0].c2-sum[0].c1 || test[0].r2-test[0].r1 != sum[0].r2-sum[0].r1 {
			p.unknown()
		}
	}
}

// word reads the word s starts with and what belongs to it. ref says it
// was a reference.
func (p *readsParser) word(s string) (n int, ref bool) {
	n = wordLen(s)
	word, rest := s[:n], s[n:]
	if strings.HasPrefix(rest, "(") {
		p.function(word)
		return n + 1, false
	}
	if strings.HasPrefix(rest, "!") {
		return n + 1 + p.onSheet(word, s[n+1:]), true
	}
	if strings.HasPrefix(rest, "[") {
		m := bracketLen(rest)
		if m < 0 {
			p.unknown()
			return len(s), false
		}
		p.table(word, rest[:m])
		return n + m, true
	}
	if strings.HasPrefix(rest, ":") {
		m := wordLen(rest[1:])
		if strings.HasPrefix(rest[1+m:], "!") { // Sheet1:Sheet3!A1
			sheets := n + 1 + m
			return sheets + 1 + p.onSheet(s[:sheets], s[sheets+1:]), true
		}
	}
	if m := rangeLen(s); m > 0 {
		p.reference(s[:m], []int{p.sheet}, p.named)
		return m, true
	}
	if strings.EqualFold(word, "TRUE") || strings.EqualFold(word, "FALSE") {
		if c := len(p.calls); c > 0 {
			p.calls[c-1].logical = true
		}
		return n, false
	}
	if word[0] >= '0' && word[0] <= '9' || word[0] == '.' {
		return n, false
	}
	p.name(word)
	return n, true
}

func (p *readsParser) function(name string) {
	name = functionName(name)
	p.out.functions = true
	p.out.criteria = p.out.criteria || slices.Contains(criteriaFunctions, name)
	p.out.textsFail = p.out.textsFail || name == "AVERAGEA" || name == "MAXA" || name == "MINA"
	p.out.emptyFails = p.out.emptyFails || name == "COUNTBLANK"
	p.out.volatile = p.out.volatile || slices.Contains(volatileFunctions, name)
	p.out.dynamic = p.out.dynamic || slices.Contains(dynamicFunctions, name)
	p.out.unsupported = p.out.unsupported || slices.Contains(unsupportedFunctions, name)
	p.calls = append(p.calls, readsCall{function: name, args: make([][]sheetRange, 1)})
}

// functionName is the name Excel shows for the function written as name.
func functionName(name string) string {
	name = strings.ToUpper(name)
	for _, prefix := range []string{"_XLFN.", "_XLWS."} {
		name = strings.TrimPrefix(name, prefix)
	}
	return name
}

// onSheet reads the reference s starts with, which follows a sheet prefix
// naming sheet, or two sheets and those between them, and returns its
// length.
func (p *readsParser) onSheet(sheet, s string) int {
	n := rangeLen(s)
	if n == 0 {
		p.unknown() // a name of that sheet, or #REF!
		return wordLen(s)
	}
	if strings.HasPrefix(sheet, "[") {
		p.out.unsupported = true // another workbook, see parse
		return n
	}
	sheets := p.sheetsNamed(sheet)
	if sheets == nil {
		p.unknown()
		return n
	}
	p.reference(s[:n], sheets, p.named)
	return n
}

func (p *readsParser) sheetsNamed(name string) []int {
	index := func(name string) int {
		return slices.IndexFunc(p.book.sheets, func(s string) bool { return strings.EqualFold(s, name) })
	}
	if i := index(name); i >= 0 {
		return []int{i}
	}
	first, last, ok := strings.Cut(name, ":") // no sheet's name holds one
	a, z := index(first), index(last)
	if !ok || a < 0 || z < 0 {
		return nil
	}
	var sheets []int
	for i := min(a, z); i <= max(a, z); i++ {
		sheets = append(sheets, i)
	}
	return sheets
}

// reference records text, a cell or range as rangeLen measured it. A
// defined name's must be absolute: Excel moves a relative one with the cell
// that uses the name.
func (p *readsParser) reference(text string, sheets []int, absolute bool) {
	first, last, isRange := strings.Cut(text, ":")
	if !isRange {
		last = first
	}
	a, z := parseRef(first), parseRef(last)
	relative := a.kind != rowRef && (!a.absCol || !z.absCol) || a.kind != colRef && (!a.absRow || !z.absRow)
	if absolute && relative {
		p.unknown()
	}
	r := cellRange{min(a.col, z.col), min(a.row, z.row), max(a.col, z.col), max(a.row, z.row)}
	switch a.kind {
	case colRef:
		r.r1, r.r2 = 1, maxRow
	case rowRef:
		r.c1, r.c2 = 1, maxCol
	}
	for _, sheet := range sheets {
		p.add(sheetRange{sheet, r})
	}
}

// rangeLen is the length of the plain reference s starts with (A1, A1:B2,
// A:A, 1:1), or 0.
func rangeLen(s string) int {
	n := wordLen(s)
	first := parseRef(s[:n])
	if first.kind == notRef {
		return 0
	}
	if strings.HasPrefix(s[n:], ":") {
		m := wordLen(s[n+1:])
		rest := s[n+1+m:]
		if parseRef(s[n+1:n+1+m]).kind == first.kind && (rest == "" || strings.IndexByte("(![", rest[0]) < 0) {
			return n + 1 + m
		}
	}
	if first.kind != cellRef {
		return 0
	}
	return n
}

// name records what a defined name reads, or a table's cells.
func (p *readsParser) name(word string) {
	key := strings.ToLower(word)
	var found *definedName
	for i, d := range p.book.defined[key] {
		if d.sheet == p.sheet || d.sheet < 0 && found == nil {
			found = &p.book.defined[key][i]
		}
	}
	switch {
	case found == nil:
		if _, ok := p.book.tables[key]; ok {
			p.table(word, "")
			return
		}
		p.unknown()
	case p.named:
		p.unknown() // a name made of names
	default:
		q := readsParser{book: p.book, sheet: p.sheet, at: p.at, named: true}
		text := strings.TrimPrefix(found.text, "=")
		q.parse(text)
		p.out.volatile = p.out.volatile || q.out.volatile
		p.out.dynamic = p.out.dynamic || q.out.dynamic
		// excelize takes a name for a reference, and nothing else.
		p.out.unsupported = p.out.unsupported || q.out.unsupported || len(q.out.ranges) != 1 || !isReference(text)
		for _, r := range q.out.ranges {
			p.add(r)
		}
	}
}

func isReference(s string) bool {
	if strings.HasPrefix(s, "'") {
		if n := quotedLen(s); n > 0 {
			s = s[n:]
		}
	} else {
		n := wordLen(s)
		if strings.HasPrefix(s[n:], "!") {
			s = s[n:]
		}
	}
	s = strings.TrimPrefix(s, "!")
	n := rangeLen(s)
	return n > 0 && n == len(s)
}

// table records the cells of the table named name: all of them, or those
// in the formula's row when columns, the [...] after the name, says so.
// excelize can't read such a reference.
func (p *readsParser) table(name, columns string) {
	p.out.unsupported = true
	r, ok := p.book.tables[strings.ToLower(name)]
	if !ok {
		p.unknown()
		return
	}
	columns = strings.ToLower(columns)
	if r.sheet == p.sheet && p.at.row >= r.r1 && p.at.row <= r.r2 &&
		(strings.HasPrefix(columns, "[[#this row]") || strings.HasPrefix(columns, "[@")) {
		r.r1, r.r2 = p.at.row, p.at.row
	}
	p.add(r)
}
