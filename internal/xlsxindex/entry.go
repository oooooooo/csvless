package xlsxindex

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xuri/excelize/v2"
	"github.com/xuri/nfp"
)

// What is typed into a cell with a number format is taken as Excel,
// LibreOffice and IronCalc take it: "60%", "¥1,600" and a date are numbers.
// Saved as texts, they were left out of SUM without a word. An edit is kept
// as the number a save writes (see EnteredValue), shown in the cell's format
// (see ShownEdit) and edited again as EditText gives it.

// entryKind is what the number format of a cell makes of a number.
type entryKind uint8

const (
	generalEntry entryKind = iota // none, or a format excelize doesn't know
	numberEntry
	percentEntry
	dateEntry // a date, a time or both
)

// entryFormat is the number format of a cell, as far as it decides what is
// typed there.
type entryFormat struct {
	kind entryKind
	// elapsed marks a time that counts past a day ("[h]:mm").
	elapsed bool
	// before and after are what the format puts around a number, such as a
	// currency.
	before, after string
	style         int // in entryFormats.xf
}

// entryFormats are the number formats of a workbook's styles. Its xf, a
// workbook of one cell, shows a number in any of them.
type entryFormats struct {
	mu       sync.Mutex
	xf       *excelize.File
	date1904 bool
	byStyle  map[int]entryFormat
}

// entryOf is the format of an edited cell at ref that a number can be saved
// in. ok is false for a cell that holds, or is formatted as, text.
func (wb *Workbook) entryOf(sheet, dr, col, headerRows int) (format entryFormat, ref string, ok bool) {
	if sheet < 0 || sheet >= len(wb.names) {
		return entryFormat{}, "", false
	}
	dr, col = wb.MergeHome(sheet, dr, col, headerRows)
	ref, err := CellRef(col, dr, headerRows)
	if err != nil {
		return entryFormat{}, "", false
	}
	name := wb.names[sheet]
	// A save takes a formula's result away before it looks at the cell.
	if f, err := wb.xf.GetCellFormula(name, ref); err != nil || f == "" {
		if text, err := holdsText(wb.xf, name, ref); err != nil || text {
			return entryFormat{}, ref, false
		}
	}
	style, _, err := cellStyle(wb.xf, name, ref)
	if err != nil || isTextStyle(wb.xf, style) {
		return entryFormat{}, ref, false
	}
	return wb.entries.of(wb.xf, style), ref, true
}

// EnteredValue is what an edit that typed typed into the cell at data row
// dr, column col of sheet holds: the number it means in the cell's number
// format, as a plain one, or typed itself.
func (wb *Workbook) EnteredValue(sheet, dr, col, headerRows int, typed string) string {
	if strings.HasPrefix(typed, "=") || !strings.ContainsAny(typed, "0123456789") {
		return typed
	}
	format, _, ok := wb.entryOf(sheet, dr, col, headerRows)
	if !ok || format.kind == generalEntry {
		return typed
	}
	if n, ok := wb.entries.parse(format, strings.TrimSpace(typed)); ok && isNumberEdit(n, false, false) {
		return n
	}
	return typed
}

// ShownEdit is what a cell edited to value shows: value, or if it is saved
// as a number, that in the cell's number format.
func (wb *Workbook) ShownEdit(sheet, dr, col, headerRows int, value string) string {
	if !isNumberEdit(value, false, false) {
		return value
	}
	format, _, ok := wb.entryOf(sheet, dr, col, headerRows)
	if !ok {
		return value
	}
	return wb.entries.show(format, value)
}

// EditText is what an editor starts with for a cell that holds a number in
// a number format: all its digits, where the cell may show it rounded, a
// percentage with its sign, and a date as 2024-01-31, which can't be taken
// for another day. value is the cell's edit, or if edited is false the one
// in the file is read. ok is false for any other cell, whose text is as it
// is shown.
func (wb *Workbook) EditText(sheet, dr, col, headerRows int, value string, edited bool) (text string, ok bool) {
	format, ref, ok := wb.entryOf(sheet, dr, col, headerRows)
	if !ok || format.kind == generalEntry {
		return "", false
	}
	if !edited {
		kind, err := wb.xf.GetCellType(wb.names[sheet], ref)
		if err != nil || kind != excelize.CellTypeUnset && kind != excelize.CellTypeNumber {
			return "", false
		}
		if value, err = wb.xf.GetCellValue(wb.names[sheet], ref, excelize.Options{RawCellValue: true}); err != nil {
			return "", false
		}
	} else if !isNumberEdit(value, false, false) {
		return "", false
	}
	v, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		return "", false
	}
	switch format.kind {
	case percentEntry:
		return shiftPoint(v, 2) + "%", true
	case dateEntry:
		if s, ok := wb.entries.dateText(format, v); ok {
			return s, true
		}
	}
	return plainDigits(v), true
}

// plainDigits is v without an exponent, in the 15 digits Excel keeps.
func plainDigits(v float64) string {
	v, _ = strconv.ParseFloat(strconv.FormatFloat(v, 'g', 15, 64), 64)
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// shiftPoint is v times ten to the power of places, its decimal point moved
// rather than multiplied: 0.07 times 100 is 7.000000000000001.
func shiftPoint(v float64, places int) string {
	digits, exponent, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, 64), "e")
	e, _ := strconv.Atoi(exponent)
	v, _ = strconv.ParseFloat(digits+"e"+strconv.Itoa(e+places), 64)
	return plainDigits(v)
}

// of is the format of a style of xf.
func (e *entryFormats) of(xf *excelize.File, style int) entryFormat {
	e.mu.Lock()
	defer e.mu.Unlock()
	if format, ok := e.byStyle[style]; ok {
		return format
	}
	if e.xf == nil {
		e.xf, e.byStyle = excelize.NewFile(), map[int]entryFormat{}
		if props, err := xf.GetWorkbookProps(); err == nil && props.Date1904 != nil {
			e.date1904 = *props.Date1904
			_ = e.xf.SetWorkbookProps(&excelize.WorkbookPropsOptions{Date1904: props.Date1904})
		}
	}
	format := entryFormat{}
	if s, err := xf.GetStyle(style); err == nil && style != 0 {
		own := &excelize.Style{NumFmt: s.NumFmt, CustomNumFmt: s.CustomNumFmt}
		if format.style, err = e.xf.NewStyle(own); err == nil {
			format.kind, format.elapsed = entryKindOf(s)
		}
	}
	if format.kind == numberEntry || format.kind == percentEntry {
		one := e.showLocked(format, "1")
		if first := strings.IndexAny(one, "0123456789"); first >= 0 {
			last := strings.LastIndexAny(one, "0123456789")
			format.before = strings.TrimSpace(one[:first])
			format.after = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(one[last+1:]), "%"))
		}
	}
	e.byStyle[style] = format
	return format
}

// entryKindOf tells what style's number format, one of its own or one built
// in, shows.
func entryKindOf(style *excelize.Style) (kind entryKind, elapsed bool) {
	if style.CustomNumFmt == nil {
		switch id := style.NumFmt; {
		case id == 9 || id == 10:
			return percentEntry, false
		case id >= 14 && id <= 22 || id >= 45 && id <= 47:
			return dateEntry, id == 46
		case id >= 1 && id <= 13 || id >= 37 && id <= 44 || id == 48:
			return numberEntry, false
		}
		return generalEntry, false
	}
	p := nfp.NumberFormatParser()
	sections := p.Parse(*style.CustomNumFmt)
	if len(sections) == 0 {
		return generalEntry, false
	}
	// The other sections are for negative numbers, zero and text.
	for _, token := range sections[0].Items {
		switch token.TType {
		case nfp.TokenTypeElapsedDateTimes:
			return dateEntry, true
		case nfp.TokenTypeDateTimes:
			kind = dateEntry
		case nfp.TokenTypePercent:
			kind = percentEntry
		case nfp.TokenTypeZeroPlaceHolder, nfp.TokenTypeHashPlaceHolder, nfp.TokenTypeDigitalPlaceHolder:
			if kind == generalEntry {
				kind = numberEntry
			}
		}
	}
	return kind, false
}

// show is the number n, as a cell holds it, in format.
func (e *entryFormats) show(format entryFormat, n string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.showLocked(format, n)
}

func (e *entryFormats) showLocked(format entryFormat, n string) string {
	if e.xf.SetCellDefault("Sheet1", "A1", n) != nil || e.xf.SetCellStyle("Sheet1", "A1", "A1", format.style) != nil {
		return n
	}
	shown, err := e.xf.GetCellValue("Sheet1", "A1")
	if err != nil {
		return n
	}
	return shown
}

// parse is the number typed means in format, as a cell holds it.
func (e *entryFormats) parse(format entryFormat, typed string) (number string, ok bool) {
	if format.kind == dateEntry {
		if isNumberEdit(typed, false, false) {
			return typed, true // the day's number
		}
		v, ok := e.parseDate(format, typed)
		return plainDigits(v), ok
	}
	s, percent := strings.CutSuffix(typed, "%")
	if s, ok = withoutAffixes(format, strings.TrimSpace(s)); !ok {
		return "", false
	}
	if percent || format.kind == percentEntry {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return "", false
		}
		if !percent && math.Abs(v) < 1 { // 10 and 0.1 are both 10%, as in Excel
			return plainDigits(v), true
		}
		return shiftPoint(v, -2), true
	}
	if isNumberEdit(s, false, false) {
		return s, true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return "", false
	}
	if strings.ContainsAny(s, "eE") || e.show(format, plainDigits(v)) == typed {
		return plainDigits(v), true
	}
	return "", false // a zero in front: a code
}

var (
	groupedNumber = regexp.MustCompile(`^[0-9]{1,3}(,[0-9]{3})+(\.[0-9]*)?$`)
	typedNumber   = regexp.MustCompile(`^([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][-+]?[0-9]+)?$`)
)

// halfWidthYen is s with a yen sign as a Japanese input method types it
// (U+FFE5) as the one in number formats.
func halfWidthYen(s string) string { return strings.ReplaceAll(s, "\uffe5", "\u00a5") }

// withoutAffixes is the plain number in s, which may have the signs format
// puts around one, commas between thousands, and parentheses for a minus.
func withoutAffixes(format entryFormat, s string) (string, bool) {
	s = halfWidthYen(s)
	before := halfWidthYen(format.before)
	minus := false
	if inner, ok := strings.CutPrefix(s, "("); ok {
		if s, ok = strings.CutSuffix(inner, ")"); !ok {
			return "", false
		}
		minus = true
	}
	sign := func() {
		if rest, ok := strings.CutPrefix(s, "-"); ok && !minus {
			s, minus = rest, true
		} else if rest, ok := strings.CutPrefix(s, "+"); ok && !minus {
			s = rest
		}
	}
	sign()
	if before != "" {
		if rest, ok := strings.CutPrefix(s, before); ok {
			s = strings.TrimSpace(rest)
			sign()
		}
	}
	if format.after != "" {
		s = strings.TrimSpace(strings.TrimSuffix(s, halfWidthYen(format.after)))
	}
	if groupedNumber.MatchString(s) {
		s = strings.ReplaceAll(s, ",", "")
	}
	if !typedNumber.MatchString(s) {
		return "", false
	}
	s = strings.TrimSuffix(s, ".")
	if s[0] == '.' {
		s = "0" + s
	}
	if minus {
		s = "-" + s
	}
	return s, true
}

var (
	isoDate   = regexp.MustCompile(`^([0-9]{4})[-/]([0-9]{1,2})[-/]([0-9]{1,2})$`)
	typedTime = regexp.MustCompile(`^([0-9]{1,4}):([0-9]{1,2})(?::([0-9]{1,2})(\.[0-9]+)?)?(?: *([AaPp])[Mm])?$`)
	// dateAndTime splits a time off the end of a date, if there is one.
	dateAndTime = regexp.MustCompile(`^(.*?)(?:[ T]+([0-9]{1,2}:[0-9]{2}.*))?$`)
	datePart    = regexp.MustCompile(`[0-9]+|[A-Za-z]{3,}`)
	digits      = regexp.MustCompile(`[0-9]+`)
)

// parseDate is the number of the date, the time or both that typed means: a
// date as 2024-01-31 or 2024/1/31, or written as the cell shows one. Any
// other could mean another day than the one the user has in mind.
func (e *entryFormats) parseDate(format entryFormat, typed string) (float64, bool) {
	asShown := func(v float64) bool {
		return sameDigits(e.show(format, plainDigits(v)), typed)
	}
	if m := typedTime.FindStringSubmatch(typed); m != nil {
		v, ok := timeOf(m, format.elapsed)
		if short := m[3] == "" && m[5] == ""; short && !(ok && asShown(v)) {
			// Minutes and seconds, if that is what the cell shows.
			if ms, valid := timeOf([]string{"", "0", m[1], m[2], "", ""}, false); valid && asShown(ms) {
				return ms, true
			}
		}
		return v, ok
	}
	m := dateAndTime.FindStringSubmatch(typed)
	if m == nil { // more than one line
		return 0, false
	}
	date, timeOfDay := strings.TrimSpace(m[1]), 0.0
	if m[2] != "" {
		clock := typedTime.FindStringSubmatch(m[2])
		if clock == nil {
			return 0, false
		}
		var ok bool
		if timeOfDay, ok = timeOf(clock, false); !ok {
			return 0, false
		}
	}
	if parts := datePart.FindAllString(date, -1); len(parts) == 3 {
		for _, order := range [][3]int{{0, 1, 2}, {2, 0, 1}, {2, 1, 0}} { // where the year, month and day are
			if day, ok := e.dayOf(parts[order[0]], parts[order[1]], parts[order[2]]); ok && asShown(day+timeOfDay) {
				return day + timeOfDay, true
			}
		}
	}
	if m := isoDate.FindStringSubmatch(date); m != nil {
		day, ok := e.dayOf(m[1], m[2], m[3])
		return day + timeOfDay, ok
	}
	return 0, false
}

// sameDigits reports whether a and b are the same but for zeros in front of
// a number and the case of letters.
func sameDigits(a, b string) bool {
	trim := func(s string) string {
		return digits.ReplaceAllStringFunc(strings.TrimSpace(s), func(n string) string {
			return strings.TrimLeft(n[:len(n)-1], "0") + n[len(n)-1:]
		})
	}
	return strings.EqualFold(trim(a), trim(b))
}

// timeOf is the part of a day a match of typedTime is.
func timeOf(m []string, elapsed bool) (float64, bool) {
	hour, _ := strconv.Atoi(m[1])
	minute, _ := strconv.Atoi(m[2])
	second, _ := strconv.ParseFloat("0"+m[3]+m[4], 64)
	if half := strings.ToUpper(m[5]); half != "" {
		if hour < 1 || hour > 12 {
			return 0, false
		}
		hour %= 12
		if half == "P" {
			hour += 12
		}
	}
	if minute > 59 || second >= 60 || hour > 23 && !elapsed {
		return 0, false
	}
	return (float64(hour*3600+minute*60) + second) / 86400, true
}

// dayOf is the number of a day, its month given by number or English name. A
// year of two digits is from 1930 to 2029, as in Excel.
func (e *entryFormats) dayOf(year, month, day string) (float64, bool) {
	y, yearErr := strconv.Atoi(year)
	d, dayErr := strconv.Atoi(day)
	mon, err := strconv.Atoi(month)
	for m := time.January; err != nil && m <= time.December; m++ {
		if strings.EqualFold(month, m.String()) || strings.EqualFold(month, m.String()[:3]) {
			mon, err = int(m), nil
		}
	}
	if yearErr != nil || dayErr != nil || err != nil || len(year) != 2 && len(year) != 4 {
		return 0, false
	}
	if len(year) == 2 {
		y += 1900
		if y < 1930 {
			y += 100
		}
	}
	date := time.Date(y, time.Month(mon), d, 0, 0, 0, 0, time.UTC)
	if date.Year() != y || int(date.Month()) != mon || date.Day() != d || y > 9999 {
		return 0, false
	}
	// Not date.Sub, whose Duration holds no more than 292 years.
	since := func(y int, m time.Month, d int) float64 {
		return float64((date.Unix() - time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()) / 86400)
	}
	if e.date1904 {
		n := since(1904, 1, 1)
		return n, n >= 0
	}
	n := since(1899, 12, 30)
	if n <= 60 {
		n-- // Excel counts a February 29 that 1900 didn't have
	}
	return n, n >= 1
}

// dateText is the day and time v as an editor is given them, if parseDate
// reads v back from that. The seconds have as many decimals as v needs: what
// is left out here is lost from the cell when another part of it is edited.
func (e *entryFormats) dateText(format entryFormat, v float64) (string, bool) {
	if v < 0 {
		return "", false
	}
	days, rest := math.Modf(v)
	hours, day := 0, ""
	switch {
	case format.elapsed && days < 400:
		hours = int(days) * 24
	case days == 0 && rest > 0:
	default:
		date, err := excelize.ExcelDateToTime(days, e.date1904)
		if err != nil {
			return "", false
		}
		day = date.Format("2006-01-02")
	}
	// One in the last of the 15 digits a number is kept to, and what the
	// arithmetic adds.
	near := 1.01 * math.Pow(10, math.Floor(math.Log10(max(v, 1e-9)))-14)
	for decimals, unit := 0, 1; decimals <= 11; decimals, unit = decimals+1, unit*10 {
		units := int(math.Round(rest * 86400 * float64(unit)))
		seconds := units / unit
		text := day
		if day == "" || units > 0 {
			text = strings.TrimSpace(fmt.Sprintf("%s %02d:%02d:%02d", day, hours+seconds/3600, seconds/60%60, seconds%60))
		}
		if decimals > 0 {
			text += fmt.Sprintf(".%0*d", decimals, units%unit)
		}
		if back, ok := e.parseDate(format, text); ok && math.Abs(back-v) <= near {
			return text, true
		}
	}
	return "", false
}
