package table

import (
	"testing"

	"github.com/fuyaoai/megrez/internal/layout"
)

func row(y float64, cells ...string) layout.Line {
	l := layout.Line{Y: y, H: 10, Size: 10}
	for i, c := range cells {
		l.Frags = append(l.Frags, layout.Frag{X: float64(10 + i*200), Y: y, W: 120, H: 10, Text: c})
	}
	return l
}

// A borderless table is a run of rows whose cells start at the same x anchors.
func TestDetectAlignedFindsColumns(t *testing.T) {
	rows := []layout.Line{
		row(700, "证券简称", "广咨国际"),
		row(680, "证券代码", "920892"),
		row(660, "公司中文全称", "广东广咨国际"),
		row(640, "法定代表人", "江婷"),
	}
	tbls := DetectAligned(rows)
	if len(tbls) != 1 {
		t.Fatalf("got %d tables, want 1", len(tbls))
	}
	tb := tbls[0]
	if tb.Rows != 4 || tb.Cols != 2 {
		t.Errorf("shape %dx%d, want 4x2", tb.Rows, tb.Cols)
	}
	if got := tb.CellAt(1, 1); got != "920892" {
		t.Errorf("cell(1,1) = %q, want 920892", got)
	}
	// The last column must keep its own text: a zero table width used to make
	// every cell in it span nothing.
	if got := tb.CellAt(3, 1); got != "江婷" {
		t.Errorf("last column lost its text: %q", got)
	}
}

// Prose must not become a table: the whole point is that only aligned rows count.
func TestDetectAlignedIgnoresProse(t *testing.T) {
	var rows []layout.Line
	for i := 0; i < 6; i++ {
		rows = append(rows, layout.Line{Y: float64(700 - i*20), H: 10,
			Frags: []layout.Frag{{X: 10, Y: float64(700 - i*20), W: 500, H: 10, Text: "这是一整段连续的正文，没有被分成多个单元格"}}})
	}
	if got := DetectAligned(rows); len(got) != 0 {
		t.Fatalf("prose produced %d tables", len(got))
	}
}
