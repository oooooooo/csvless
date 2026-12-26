package xlsxindex

import "testing"

// TestShiftFormula shifts each formula one column right and two rows down.
func TestShiftFormula(t *testing.T) {
	for _, tc := range [][2]string{
		{"A1*2", "B3*2"},
		{"=A1*2", "=B3*2"},
		{"$A1+A$1+$A$1", "$A3+B$1+$A$1"},
		{"a1+$b$2", "B3+$B$2"},
		{"SUM(A1:B2)", "SUM(B3:C4)"},
		{"SUM(A$1:A1)", "SUM(B$1:B3)"},
		{"SUM(A:A,$A:B)", "SUM(B:B,$A:C)"},
		{"SUM(1:1,$1:2)", "SUM(3:3,$1:4)"},
		{"SUM(A1:B2 B1:C2)", "SUM(B3:C4 C3:D4)"},
		{"SUM((A1:B1,A2))", "SUM((B3:C3,B4))"},
		{"INDEX(A1:B2,1,1):B2", "INDEX(B3:C4,1,1):C4"},
		{"A1:INDEX(A:A,3)", "B3:INDEX(B:B,3)"},
		{" A1 + B1", " B3 + C3"},

		// Sheets and other workbooks.
		{"Sheet2!A1*2", "Sheet2!B3*2"},
		{"SUM(Sheet2!A1:B2)", "SUM(Sheet2!B3:C4)"},
		{"Sheet2!$A$1+Sheet2!A$1", "Sheet2!$A$1+Sheet2!B$1"},
		{"Sheet1!A1:Sheet1!B2", "Sheet1!B3:Sheet1!C4"},
		{"A1:Sheet1!B2", "B3:Sheet1!C4"},
		{"SUM(Sheet2!A:A)", "SUM(Sheet2!B:B)"},
		{"'My Sheet'!A1+1", "'My Sheet'!B3+1"},
		{"'It''s A1'!A1", "'It''s A1'!B3"},
		{"SUM(Sheet2:Sheet3!A1)", "SUM(Sheet2:Sheet3!B3)"},
		{"SUM(Jan:Mar!A1)", "SUM(Jan:Mar!B3)"},
		{"SUM(Q1:Total!A1)", "SUM(Q1:Total!B3)"}, // Q1 is a sheet
		{"SUM(Q2:Total!A1)", "SUM(R4:Total!B3)"}, // Q2 is not
		{"SUM(q1:Q4!A1:B1)", "SUM(q1:Q4!B3:C3)"},
		{"SUM('Q1:Q4'!A1:B1)", "SUM('Q1:Q4'!B3:C3)"},
		{"[1]Sheet1!A1+A1", "[1]Sheet1!B3+B3"},
		{"SUM([1]Q1:Q4!A1)", "SUM([1]Q1:Q4!B3)"}, // sheets of the other workbook
		{"SUM([1]Q2:Q4!A1:B2)+[1]Q2!A1", "SUM([1]Q2:Q4!B3:C4)+[1]Q2!B3"},
		{"'[Book A1.xlsx]S'!A1", "'[Book A1.xlsx]S'!B3"},
		{"データ!A1+売上A1", "データ!B3+売上A1"},

		// Text, constants and errors.
		{`IF(A1>1,"A1 is ""big""","A1")`, `IF(B3>1,"A1 is ""big""","A1")`},
		{`A1&"it's"&B1`, `B3&"it's"&C3`},
		{`SUM({1,2;3,4})+A1`, `SUM({1,2;3,4})+B3`},
		{`{"A1",2}`, `{"A1",2}`},
		{"A1>=1E+3", "B3>=1E+3"},
		{"1.5E3*A1%", "1.5E3*B3%"},
		{"#REF!+A1", "#REF!+B3"},
		{"IF(A1,#N/A,#DIV/0!)", "IF(B3,#N/A,#DIV/0!)"},
		{"Sheet2!#REF!+A1", "Sheet2!#REF!+B3"},

		// Names and functions that look like cells.
		{"LOG10(A1)", "LOG10(B3)"},
		{"_xlfn.CONCAT(A1,\"b\")", "_xlfn.CONCAT(B3,\"b\")"},
		{"Rate*A1", "Rate*B3"},
		{"Sheet2!Rate+A1", "Sheet2!Rate+B3"},
		{"_A1+A1.foo+R1C1+A1", "_A1+A1.foo+R1C1+B3"},
		{"XFE1+A1048577+A0+A1", "XFE1+A1048577+A0+B3"},
		{"TAX2024+A1", "TAY2026+B3"}, // a cell: Excel allows no such name
		{"TRUE+A1", "TRUE+B3"},

		// Tables, spilled ranges and implicit intersection.
		{"Table1[[#This Row],[A1]]+A1", "Table1[[#This Row],[A1]]+B3"},
		{"Table1[a']A1]+A1", "Table1[a']A1]+B3"},
		{"SUM(A1#)+@A1", "SUM(B3#)+@B3"},

		// Off the sheet.
		{"XFD1+A1", "#REF!+B3"},
		{"A1048575+1", "#REF!+1"},
		{"SUM(A1:A1048576)", "SUM(#REF!)"},
		{"SUM(Sheet2!XFD:XFD)", "SUM(Sheet2!#REF!)"},
		{"$XFD$1048576", "$XFD$1048576"},
		{"", ""},
	} {
		got, err := shiftFormula(tc[0], 1, 2, []string{"Sheet1", "Q1", "Total"})
		if err != nil || got != tc[1] {
			t.Errorf("shiftFormula(%q) = %q, %v, want %q", tc[0], got, err, tc[1])
		}
	}
	if got, _ := shiftFormula("C3+$A$1", -1, -2, nil); got != "B1+$A$1" {
		t.Errorf("C3 moved up and left = %q, want B1+$A$1", got)
	}
	if got, _ := shiftFormula("A1", -1, 0, nil); got != "#REF!" {
		t.Errorf("A1 moved left = %q, want #REF!", got)
	}
	for _, f := range []string{`A1&"x`, "'My Sheet!A1", "Table1[a+A1"} {
		if got, err := shiftFormula(f, 1, 2, nil); err == nil {
			t.Errorf("shiftFormula(%q) = %q, want an error", f, got)
		}
	}
}
