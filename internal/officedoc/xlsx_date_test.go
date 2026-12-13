package officedoc

import "testing"

// A serial number alone is meaningless; the ISO date is what a reader needs.
func TestExcelSerialToDate(t *testing.T) {
	cases := []struct {
		serial float64
		want   string
	}{
		{46259, "2026-08-25"},
		{1, "1900-01-01"},
		{45000, "2023-03-15"},
	}
	for _, c := range cases {
		got, ok := formatXlsxDate(c.serial, "2006-01-02")
		if !ok || got != c.want {
			t.Errorf("formatXlsxDate(%v) = %q,%v want %q", c.serial, got, ok, c.want)
		}
	}
}

// A count that happens to be styled must stay a count: turning an order id into
// a date would be a fabrication.
func TestCountIsNotADate(t *testing.T) {
	if got, ok := formatXlsxDate(42, ""); ok {
		t.Errorf("unstyled number became a date: %q", got)
	}
	if got, ok := formatXlsxDate(900000, "2006-01-02"); ok {
		t.Errorf("out-of-range serial became a date: %q", got)
	}
}

func TestXlsxDateLayout(t *testing.T) {
	cases := map[string]string{
		`yyyy"年"m"月"d"日"`: "2006-01-02",
		"m/d/yy":            "2006-01-02",
		"h:mm:ss":           "15:04:05",
		"#,##0.00":          "",
		"0.00%":             "",
		"General":           "",
		"[$-404]e/m/d":      "2006-01-02", // East Asian era year, still a date
	}
	for code, want := range cases {
		if got := xlsxDateLayout(code); got != want {
			t.Errorf("xlsxDateLayout(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestParseXlsxStylesResolvesCellXfs(t *testing.T) {
	xml := `<?xml version="1.0"?>
<styleSheet><numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts>
<cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="164"/><xf numFmtId="58"/></cellXfs></styleSheet>`
	fmts := parseXlsxStyles([]byte(xml))
	if len(fmts) != 3 {
		t.Fatalf("got %d formats", len(fmts))
	}
	if fmts[0] != "" || fmts[1] != "2006-01-02" || fmts[2] != "2006-01-02" {
		t.Errorf("unexpected layouts: %#v", fmts)
	}
}
