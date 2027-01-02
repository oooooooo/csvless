package csvindex

import (
	"bytes"
	"testing"
)

func TestDetectDelimiter_Comma(t *testing.T) {
	data := []byte("a,b,c\n1,2,3\n4,5,6\n")
	if got := DetectDelimiter(data); got != ',' {
		t.Errorf("DetectDelimiter = %q, want ','", got)
	}
}

func TestDetectDelimiter_Tab(t *testing.T) {
	data := []byte("a\tb\tc\n1\t2\t3\n4\t5\t6\n")
	if got := DetectDelimiter(data); got != '\t' {
		t.Errorf("DetectDelimiter = %q, want tab", got)
	}
}

func TestDetectDelimiter_Semicolon(t *testing.T) {
	data := []byte("a;b;c\n1;2;3\n4;5;6\n")
	if got := DetectDelimiter(data); got != ';' {
		t.Errorf("DetectDelimiter = %q, want ';'", got)
	}
}

func TestDetectDelimiter_Pipe(t *testing.T) {
	data := []byte("a|b|c\n1|2|3\n4|5|6\n")
	if got := DetectDelimiter(data); got != '|' {
		t.Errorf("DetectDelimiter = %q, want '|'", got)
	}
}

func TestDetectDelimiter_EmptyDataFallsBackToComma(t *testing.T) {
	if got := DetectDelimiter(nil); got != ',' {
		t.Errorf("DetectDelimiter(nil) = %q, want ',' (fallback)", got)
	}
}

func TestDetectDelimiter_SingleColumnFallsBackToComma(t *testing.T) {
	data := []byte("onlyfield\nvalue1\nvalue2\n")
	if got := DetectDelimiter(data); got != ',' {
		t.Errorf("DetectDelimiter = %q, want ',' (fallback, no delimiter present at all)", got)
	}
}

func TestDetectDelimiter_SemicolonWithStrayCommaInData(t *testing.T) {
	// The real delimiter is ';', but one field's text data contains a
	// comma incidentally (e.g. a name like "Doe, John"). Semicolon must
	// still win since it's the one consistently present on every line.
	data := []byte("name;age\n\"Doe, John\";30\n\"Smith, Jane\";25\n")
	if got := DetectDelimiter(data); got != ';' {
		t.Errorf("DetectDelimiter = %q, want ';' (stray comma in data shouldn't win)", got)
	}
}

func TestDetectDelimiter_RaggedRowsBeatIncidentalDelimiter(t *testing.T) {
	// The exact per-line delimiter counts of a call detail record (CDR)
	// export: a banner line with no delimiter at all, then records whose
	// field count genuinely varies by record type, so no single comma count
	// repeats on many lines. Semicolons appear incidentally inside SIP data
	// and happen to hit the same count of 5 on more lines than any one comma
	// count manages. Scoring on line agreement alone let ';' win here — 4
	// lines to comma's 3 — after which every data row failed to parse and
	// only the banner line was left on screen.
	commas := []int{1, 368, 347, 376, 347, 492, 513, 368, 368, 397}
	semis := []int{0, 8, 4, 9, 4, 5, 5, 9, 5, 5}

	var data []byte
	for i := range commas {
		data = append(data, bytes.Repeat([]byte{','}, commas[i])...)
		data = append(data, bytes.Repeat([]byte{';'}, semis[i])...)
		data = append(data, '\n')
	}
	if got := DetectDelimiter(data); got != ',' {
		t.Errorf("DetectDelimiter = %q, want ',' (ragged rows shouldn't lose to an incidental ';')", got)
	}
}

func TestDetectDelimiter_ConsistencyStillBeatsRawFrequency(t *testing.T) {
	// The counterpart to the ragged case: tab is the real delimiter and is
	// perfectly consistent, while free-text fields contain many more commas
	// than there are tabs. Weighting by magnitude must not go so far that
	// sheer comma volume overturns tab's consistency.
	data := []byte(
		"note\tid\n" +
			"a,b,c,d,e,f,g,h\t1\n" +
			"i,j,k,l,m\t2\n" +
			"n,o,p,q,r,s,t\t3\n" +
			"u,v,w,x,y,z,a,b,c\t4\n",
	)
	if got := DetectDelimiter(data); got != '\t' {
		t.Errorf("DetectDelimiter = %q, want tab (consistency should still outrank raw comma volume)", got)
	}
}

func TestDetectDelimiter_OnlySniffsLeadingLines(t *testing.T) {
	// The first SniffLines lines are comma-delimited; a huge run of
	// semicolon-only "noise" after that must not affect the result, since
	// DetectDelimiter is meant to be O(sample), not O(file).
	var data []byte
	for range SniffLines + 5 {
		data = append(data, []byte("a,b,c\n")...)
	}
	for range 100000 {
		data = append(data, []byte("x;y;z;w\n")...)
	}
	if got := DetectDelimiter(data); got != ',' {
		t.Errorf("DetectDelimiter = %q, want ',' (later semicolon-heavy content shouldn't matter)", got)
	}
}

// A delimiter inside quotes separates nothing, and a quote that opens no
// cell hides nothing.
func TestDetectDelimiter_Quotes(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		want       byte
	}{
		{"only inside quotes", "a\n\"x;y;z\"\nc\n", ','},
		{"more inside than outside", "a,b\n\"x;y;z;w;v\",2\n", ','},
		{"line breaks inside", "a,b\n\"x;y\nz;w\nv;u\",2\n", ','},
		{"doubled quotes inside", "a,b\n\"x\"\";y;z;w;v\",2\n", ','},
		{"at the end without a line break", "\"x;y;z\"", ','},
		{"CRLF after", "a\r\n\"x;y;z\"\r\n", ','},
		{"the real one around", "\"a,b,c,d\";2\n\"e,f,g,h\";4\n", ';'},
		{"inches", "5\" pipe;1\n6\" pipe;2\n", ';'},
		{"never closed", "\"a;1\nb;2\nc;3\n", ';'},
		{"closed in the middle of a cell", "\"a\" x;1\n\"b\" y;2\n", ';'},
	} {
		if got := DetectDelimiter([]byte(tc.data)); got != tc.want {
			t.Errorf("%s: DetectDelimiter(%q) = %q, want %q", tc.name, tc.data, got, tc.want)
		}
	}
}
