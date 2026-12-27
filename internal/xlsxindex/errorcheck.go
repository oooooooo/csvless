package xlsxindex

import (
	"slices"
	"strconv"
	"strings"
)

// errorCheck returns a formula that is FALSE when no function in formula is
// given an error, or "" when none can be. excelize drops such an error in
// many functions, so that ROUND(10/A1,2) is 0 for an empty A1, and IF gives
// the message of one instead of its value. Only the arguments Excel would
// calculate count: those of an IF's other branch don't.
func errorCheck(formula string) string {
	type call struct {
		function string
		start    int // of the argument being read
		args     []string
	}
	var calls []call
	var checks []string
	end := func(i int) {
		c := &calls[len(calls)-1]
		arg := strings.TrimSpace(formula[c.start:i])
		c.args = append(c.args, arg)
		c.start = i + 1
		n := len(c.args) - 1
		if !strings.ContainsAny(arg, "(+-*/^%&<>=") {
			return
		}
		if _, err := strconv.ParseFloat(arg, 64); err == nil {
			return
		}
		if c.function == "" || c.function == "SUM" || n == 0 && (c.function == "IF" || slices.Contains(errorFunctions, c.function)) {
			return
		}
		check := "ISERROR(" + arg + ")"
		for j := len(calls) - 1; j >= 0; j-- {
			o := calls[j]
			at := len(o.args)
			if j == len(calls)-1 {
				at-- // the argument just ended
			}
			switch {
			case o.function == "IF" && at == 1:
				check = "IF(" + o.args[0] + "," + check + ",FALSE)"
			case o.function == "IF" && at == 2:
				check = "IF(" + o.args[0] + ",FALSE," + check + ")"
			case o.function == "IFNA" && at == 1:
				check = "IF(ISNA(" + o.args[0] + ")," + check + ",FALSE)"
			case o.function == "IFERROR" && at == 1:
				check = "IF(ISERROR(" + o.args[0] + ")," + check + ",FALSE)"
			}
		}
		checks = append(checks, check)
	}
	braces := 0
	for i := 0; i < len(formula); {
		switch c := formula[i]; {
		case c == '"' || c == '\'':
			n := quotedLen(formula[i:])
			if n < 0 {
				return ""
			}
			i += n
			continue
		case isWordByte(c):
			n := wordLen(formula[i:])
			if strings.HasPrefix(formula[i+n:], "(") {
				calls = append(calls, call{function: functionName(formula[i : i+n]), start: i + n + 1})
				n++
			}
			i += n
			continue
		case c == '{':
			braces++
		case c == '}':
			braces--
		case c == '(':
			calls = append(calls, call{start: i + 1})
		case c == ')' && len(calls) > 0:
			end(i)
			calls = calls[:len(calls)-1]
		case c == ',' && braces == 0 && len(calls) > 0:
			end(i)
		}
		i++
	}
	if len(checks) == 0 {
		return ""
	}
	check := checks[len(checks)-1]
	for _, c := range slices.Backward(checks[:len(checks)-1]) {
		check = "IF(" + c + ",TRUE," + check + ")"
	}
	return check
}
