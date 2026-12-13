package audit

import (
	"strings"
	"testing"

	"github.com/fuyaoai/megrez/internal/layout"
)

func TestParseAmount(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"1,234.56", 1234.56, true},
		{"１２３", 123, true},
		{"(1,000)", -1000, true},
		{"-", 0, true},
		{"—", 0, true},
		{"12.5%", 0, false},
		{"合计", 0, false},
		{"", 0, false},
		{" 42 ", 42, true},
	}
	for _, c := range cases {
		got, ok := parseAmount(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseAmount(%q) = %v,%v want %v,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// A totals row that does not match the column above it is the failure mode that
// hurts most, so it must be caught without any reference text.
func TestTotalMismatchIsReported(t *testing.T) {
	p := &layout.Page{
		Tables: []layout.Table{{
			Rows: 4, Cols: 2,
			Cells: []layout.Cell{
				{Row: 0, Col: 0, RowSpan: 1, ColSpan: 1, Text: "项目"}, {Row: 0, Col: 1, RowSpan: 1, ColSpan: 1, Text: "金额"},
				{Row: 1, Col: 0, RowSpan: 1, ColSpan: 1, Text: "甲"}, {Row: 1, Col: 1, RowSpan: 1, ColSpan: 1, Text: "1,000.00"},
				{Row: 2, Col: 0, RowSpan: 1, ColSpan: 1, Text: "乙"}, {Row: 2, Col: 1, RowSpan: 1, ColSpan: 1, Text: "2,000.00"},
				{Row: 3, Col: 0, RowSpan: 1, ColSpan: 1, Text: "合计"}, {Row: 3, Col: 1, RowSpan: 1, ColSpan: 1, Text: "3,500.00"},
			},
		}},
	}
	got := fromSelfConsistency(p)
	if len(got) != 1 {
		t.Fatalf("want 1 finding, got %d: %+v", len(got), got)
	}
	if got[0].Kind != "inconsistent" || !strings.Contains(got[0].Detail, "3500.00") {
		t.Errorf("unexpected finding: %+v", got[0])
	}
}

// A correct table must stay silent: a false accusation costs trust.
func TestCorrectTotalIsSilent(t *testing.T) {
	p := &layout.Page{
		Tables: []layout.Table{{
			Rows: 4, Cols: 2,
			Cells: []layout.Cell{
				{Row: 0, Col: 0, RowSpan: 1, ColSpan: 1, Text: "项目"}, {Row: 0, Col: 1, RowSpan: 1, ColSpan: 1, Text: "金额"},
				{Row: 1, Col: 0, RowSpan: 1, ColSpan: 1, Text: "甲"}, {Row: 1, Col: 1, RowSpan: 1, ColSpan: 1, Text: "1,000.00"},
				{Row: 2, Col: 0, RowSpan: 1, ColSpan: 1, Text: "乙"}, {Row: 2, Col: 1, RowSpan: 1, ColSpan: 1, Text: "2,000.00"},
				{Row: 3, Col: 0, RowSpan: 1, ColSpan: 1, Text: "合计"}, {Row: 3, Col: 1, RowSpan: 1, ColSpan: 1, Text: "3,000.00"},
			},
		}},
	}
	if got := fromSelfConsistency(p); len(got) != 0 {
		t.Fatalf("correct table produced findings: %+v", got)
	}
}

func TestVerticalTextIsFlagged(t *testing.T) {
	// four lines whose x advances while y barely moves
	var lines []layout.Line
	for i := 0; i < 4; i++ {
		lines = append(lines, layout.Line{X: float64(100 - i*12), Y: 500, W: 10, H: 10, Size: 10})
	}
	p := &layout.Page{Blocks: []layout.Block{{X: 0, Y: 500, W: 20, H: 400, Lines: lines}}}
	got := fromGeometry(p)
	if len(got) != 1 || got[0].Kind != "vertical_text" {
		t.Fatalf("vertical layout not detected: %+v", got)
	}
	if got[0].Fixable != LayerL2 {
		t.Errorf("vertical text should route to L2, got %s", got[0].Fixable)
	}
}

func TestHorizontalTextIsNotFlagged(t *testing.T) {
	var lines []layout.Line
	for i := 0; i < 4; i++ {
		lines = append(lines, layout.Line{X: 100, Y: float64(500 - i*14), W: 200, H: 12, Size: 12})
	}
	p := &layout.Page{Blocks: []layout.Block{{X: 0, Y: 500, W: 300, H: 60, Lines: lines}}}
	if got := fromGeometry(p); len(got) != 0 {
		t.Fatalf("normal text flagged as vertical: %+v", got)
	}
}
