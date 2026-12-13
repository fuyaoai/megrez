package table

import (
	"testing"

	"github.com/fuyaoai/megrez/internal/content"
)

// build a 2x2 lattice from vector segments and check cell text assignment
func TestDetectLattice(t *testing.T) {
	var segs []content.Segment
	addH := func(y, x1, x2 float64) { segs = append(segs, content.Segment{X1: x1, Y1: y, X2: x2, Y2: y}) }
	addV := func(x, y1, y2 float64) { segs = append(segs, content.Segment{X1: x, Y1: y1, X2: x, Y2: y2}) }
	addH(700, 100, 300)
	addH(660, 100, 300)
	addH(620, 100, 300)
	addV(100, 620, 700)
	addV(200, 620, 700)
	addV(300, 620, 700)

	text := func(s string, x, y float64) content.Glyph {
		return content.Glyph{S: s, X: x, Y: y, W: float64(len([]rune(s))) * 10, H: 10, Size: 10}
	}
	gs := []content.Glyph{
		text("甲", 120, 675), text("乙", 220, 675),
		text("丙", 120, 635), text("丁", 220, 635),
	}
	ts := Detect(gs, segs, nil, 595, 842)
	if len(ts) != 1 {
		t.Fatalf("expected 1 table, got %d", len(ts))
	}
	tb := ts[0]
	if tb.Rows != 2 || tb.Cols != 2 {
		t.Fatalf("grid = %dx%d, want 2x2", tb.Rows, tb.Cols)
	}
	want := map[[2]int]string{{0, 0}: "甲", {0, 1}: "乙", {1, 0}: "丙", {1, 1}: "丁"}
	for _, c := range tb.Cells {
		if got := c.Text; got != want[[2]int{c.Row, c.Col}] {
			t.Fatalf("cell %d,%d = %q, want %q", c.Row, c.Col, got, want[[2]int{c.Row, c.Col}])
		}
	}
}
