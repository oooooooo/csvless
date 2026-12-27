package xlsxindex

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestReads pins which cells a formula in C5 of sheet "one" reads, and when
// that can't be told or excelize can't be trusted with it. A cell left out
// here would keep its result from before an edit.
func TestReads(t *testing.T) {
	book := &bookNames{
		sheets: []string{"one", "two", "My 'x'", "last"},
		defined: map[string][]definedName{
			"rate":  {{-1, "one!$A$1"}, {1, "two!$B$1"}},
			"local": {{1, "two!$B$1"}},
			"rel":   {{-1, "one!A1"}},
			"calc":  {{-1, "one!$A$1*2"}},
			"names": {{-1, "rate"}},
			"cols":  {{-1, "'My ''x'''!$A:$B"}},
			"clock": {{-1, "NOW()"}},
			"off":   {{-1, "OFFSET(one!$A$1,1,1)"}},
		},
		tables: map[string]sheetRange{"sales": {1, cellRange{1, 1, 3, 9}}, "here": {0, cellRange{1, 4, 2, 8}}},
	}
	const all, wide = maxRow, maxCol
	for _, tc := range []struct{ formula, want string }{
		{"A1", "0:1,1,1,1"},
		{"$A$1+b2", "0:1,1,1,1 0:2,2,2,2"},
		{"SUM(B9:A2)", "0:1,2,2,9"},
		{"SUM(A:A,2:3)", fmt.Sprintf("0:1,1,1,%d 0:1,2,%d,3", all, wide)},
		{"two!A1", "1:1,1,1,1"},
		{"TWO!A1", "1:1,1,1,1"},
		{"'My ''x'''!A1", "2:1,1,1,1"},
		{"SUM(one:two!A1)", "0:1,1,1,1 1:1,1,1,1"},
		{"SUM('two:My ''x'''!A1:B2)", "1:1,1,2,2 2:1,1,2,2"},
		{`"A1"&"say ""B1"""`, ""},
		{"1.5E+3+TRUE+LOG10(A1)", "0:1,1,1,1"},
		{"SUM({1,2;3,4},A1)", "0:1,1,1,1"},
		{"IF(A1>0,B1,\n  C1)", "0:1,1,1,1 0:2,1,2,1 0:3,1,3,1"},
		{"A1 + B1", "0:1,1,1,1 0:2,1,2,1"},
		{"NOW()+A1", "0:1,1,1,1 volatile"},
		// Names, those of the formula's own sheet first.
		{"Rate*2", "0:1,1,1,1"},
		{"SUM(cols)", fmt.Sprintf("2:1,1,2,%d", all)},
		{"clock", "volatile unsupported"},
		{"off", "0:1,1,1,1 dynamic unsupported"},
		{"calc", "0:1,1,1,1 unsupported"},
		{"local", "dynamic unsupported"},
		{"rel", "0:1,1,1,1 dynamic unsupported"},
		{"names", "dynamic unsupported"},
		{"nosuch+A1", "0:1,1,1,1 dynamic unsupported"},
		{"one!rate", "dynamic unsupported"},
		{"nosuch!A1", "dynamic unsupported"},
		// Tables.
		{"SUM(Sales[Amount])", "1:1,1,3,9 unsupported"},
		{"SUM(Sales)", "1:1,1,3,9 unsupported"},
		{"Here[[#This Row],[a'[b]]]*2", "0:1,5,2,5 unsupported"},
		{"SUM(Gone[x])", "dynamic unsupported"},
		{"[x]", "dynamic unsupported"},
		// Reads the text doesn't show, or not all of them.
		{`INDIRECT("A1")`, "dynamic"},
		{"OFFSET(A1,1,1)", "0:1,1,1,1 dynamic"},
		{"SUM(A1:INDEX(B:B,3))", fmt.Sprintf("0:1,1,1,1 0:2,1,2,%d dynamic unsupported", all)},
		{"SUM(INDEX(B:B,3):A1)", fmt.Sprintf("0:2,1,2,%d 0:1,1,1,1 dynamic unsupported", all)},
		{"SUM(A1:A2:A3)", "0:1,1,1,2 0:1,3,1,3 dynamic unsupported"},
		{"SUM(A1#)", "0:1,1,1,1 dynamic unsupported"},
		{"SUM(#REF!)", "dynamic unsupported"},
		{"A1+one!#REF!", "0:1,1,1,1 dynamic unsupported"},
		{`"open`, "dynamic unsupported"},
		{"SUM(A1", "0:1,1,1,1 dynamic unsupported"},
		// What excelize gets wrong without an error.
		{"ISFORMULA(A1)", "0:1,1,1,1 unsupported"},
		{"_xlfn.FORMULATEXT(A1)", "0:1,1,1,1 unsupported"},
		{"SUBTOTAL(9,A1:A3)", "0:1,1,1,3 unsupported"},
		{"[1]Sheet1!A1+A2", "0:1,2,1,2 unsupported"},
		{"'[1]She et1'!A1:B2", "unsupported"},
		{"A1:A3*2", "0:1,1,1,3 unsupported"},
		{"SUM(A1:B2 B2:C3)", "0:1,1,2,2 0:2,2,3,3 unsupported"},
		{"SUM((A1,B2))", "0:1,1,1,1 0:2,2,2,2 unsupported"},
		{"@A1:A3", "0:1,1,1,3 unsupported"},
		{"SUMIF(A1:A3,1,B1:B3)", "0:1,1,1,3 0:2,1,2,3"},
		{"LEFT(A1,1)=B1", "0:1,1,1,1 0:2,1,2,1 unsupported"},
		{`LEFT(A1,1)="1"`, "0:1,1,1,1"},
		{"A1&B1=C1", "0:1,1,1,1 0:2,1,2,1 0:3,1,3,1 unsupported"},
		{`A1="1"`, "0:1,1,1,1 unsupported"},
		{`A1+0="0"`, "0:1,1,1,1 unsupported"},
		{`(A1)="0"`, "0:1,1,1,1 unsupported"},
		{`SUM(A1)="0"`, "0:1,1,1,1 unsupported"},
		{`IF(A1+LEFT(A1,1)="1",1,2)`, "0:1,1,1,1 0:1,1,1,1 unsupported"},
		{`IF(MID(A1,1,1) = "1",1,2)`, "0:1,1,1,1"},
		{`A1<"b"`, "0:1,1,1,1 unsupported"},
		{"IF(A1,1,2)", "0:1,1,1,1 unsupported"},
		{"IF(LEN(A1),1,2)", "0:1,1,1,1 unsupported"},
		{"IF(NOT(ISBLANK(A1)),1,2)", "0:1,1,1,1"},
		{"IF(A1>1,TRUE,2)", "0:1,1,1,1 unsupported"},
		{"IF(A1>1,IF(A1>2,1,2),2)", "0:1,1,1,1 0:1,1,1,1"},
		{"CONCATENATE(A1:A3)", "0:1,1,1,3 unsupported"},
		{"HARMEAN(A1:A3)", "0:1,1,1,3 unsupported"},
		{"SUMIF(A1:A3,1)", "0:1,1,1,3"},
		{"SUMIF(A1:A3,1,B1)", "0:1,1,1,3 0:2,1,2,1 dynamic unsupported"},
		{"AVERAGEIF(A1:A3,D1,B1:B2)", "0:1,1,1,3 0:4,1,4,1 0:2,1,2,2 dynamic unsupported"},
	} {
		if got := readsString(book.reads(tc.formula, 0, gridCell{3, 5})); got != tc.want {
			t.Errorf("%s reads %q, want %q", tc.formula, got, tc.want)
		}
	}
	if got := readsString(book.reads("rate", 1, gridCell{1, 1})); got != "1:2,1,2,1" {
		t.Errorf("on sheet two, rate reads %q, want that sheet's own", got)
	}
}

func readsString(r formulaReads) string {
	var s []string
	for _, x := range r.ranges {
		s = append(s, fmt.Sprintf("%d:%d,%d,%d,%d", x.sheet, x.c1, x.r1, x.c2, x.r2))
	}
	for _, f := range []struct {
		on   bool
		name string
	}{{r.volatile, "volatile"}, {r.dynamic, "dynamic"}, {r.unsupported, "unsupported"}} {
		if f.on {
			s = append(s, f.name)
		}
	}
	return strings.Join(slices.Clip(s), " ")
}
