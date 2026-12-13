package officedoc

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Excel stores a date as a serial number plus a number format: the cell says
// 46259 and only styles.xml knows that means 2026-08-05. Reading <v> without the
// format turns every date column into a run of meaningless integers, which on a
// CRM ledger (添加日期) or a financial table is a real loss.
type xlsxStyles struct {
	NumFmts []struct {
		ID   int    `xml:"numFmtId,attr"`
		Code string `xml:"formatCode,attr"`
	} `xml:"numFmts>numFmt"`
	CellXfs []struct {
		NumFmtID int    `xml:"numFmtId,attr"`
		ApplyNum bool   `xml:"applyNumberFormat,attr"`
	} `xml:"cellXfs>xf"`
}

// xlsxDateFormat holds, per cell style index, the Go layout to use, or "" when
// the style is not a date.
type xlsxDateFormat []string

// parseXlsxStyles resolves each cellXfs entry to a date layout.
func parseXlsxStyles(data []byte) xlsxDateFormat {
	var st xlsxStyles
	if err := xml.Unmarshal(data, &st); err != nil {
		return nil
	}
	custom := make(map[int]string, len(st.NumFmts))
	for _, f := range st.NumFmts {
		custom[f.ID] = f.Code
	}
	out := make(xlsxDateFormat, len(st.CellXfs))
	for i, xf := range st.CellXfs {
		code, ok := custom[xf.NumFmtID]
		if !ok {
			code = builtinXlsxFormat(xf.NumFmtID)
		}
		out[i] = xlsxDateLayout(code)
	}
	return out
}

// builtinXlsxFormat returns the format code for Excel's reserved ids that matter
// here (dates and times); everything else is left to the numeric path.
func builtinXlsxFormat(id int) string {
	switch {
	case id >= 14 && id <= 17:
		return "yyyy-mm-dd" // 14 d/m/yyyy, 15 d-mmm-yy, 16 d-mmm, 17 mmm-yy
	case id == 18 || id == 19 || id == 20 || id == 21 || id == 22:
		return "hh:mm:ss"
	case id >= 27 && id <= 36: // East Asian date formats
		return "yyyy-mm-dd"
	case id >= 45 && id <= 47:
		return "hh:mm:ss"
	case id >= 50 && id <= 58: // East Asian date formats, incl. 58 = yyyy"年"m"月"d"日"
		return "yyyy-mm-dd"
	}
	return ""
}

// xlsxDateLayout decides whether a format code describes a date and, if so,
// which Go layout reproduces it best. Anything ambiguous stays a number: showing
// 46259 as a date when the column is a count would be a fabrication.
func xlsxDateLayout(code string) string {
	if code == "" {
		return ""
	}
	// drop literals in quotes and bracketed sections like [$-404]
	var b strings.Builder
	inQuote, inBracket := false, false
	for _, r := range code {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == '[':
			inBracket = true
		case r == ']':
			inBracket = false
		case !inQuote && !inBracket:
			b.WriteRune(r)
		}
	}
	c := strings.ToLower(b.String())
	hasDate := strings.ContainsAny(c, "yd") || strings.Contains(c, "m") && strings.ContainsAny(c, "d/")
	hasTime := strings.Contains(c, "h") || strings.Contains(c, "s")
	if !hasDate && !hasTime {
		return ""
	}
	switch {
	case hasDate && hasTime:
		return "2006-01-02 15:04"
	case hasDate:
		return "2006-01-02"
	default:
		return "15:04:05"
	}
}

// excelSerialToTime converts a workbook serial number to a time. The epoch is
// 1899-12-30 because Excel treats 1900 as a leap year.
func excelSerialToTime(v float64) time.Time {
	days := int(v)
	frac := v - float64(days)
	// Excel's epoch is 1899-12-30 for dates from 1900-03-01 onward, because it
	// counts a nonexistent 1900-02-29. Before that point the shift is not
	// applied, so serial 1 is 1900-01-01.
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if days < 60 {
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	t := base.AddDate(0, 0, days)
	if frac > 0 {
		t = t.Add(time.Duration(frac * 24 * float64(time.Hour)))
	}
	return t
}

// formatXlsxDate renders a serial number with the style's layout, or returns
// ("", false) when the style is not a date or the value is out of range.
func formatXlsxDate(serial float64, layout string) (string, bool) {
	if layout == "" {
		return "", false
	}
	// Guard against formatting counts and IDs as dates: a plausible calendar
	// range is 1900-2100, i.e. serials 1..73050.
	if serial < 1 || serial > 73050 {
		return "", false
	}
	return excelSerialToTime(serial).Format(layout), true
}

var _ = fmt.Sprintf
var _ = strconv.Itoa
