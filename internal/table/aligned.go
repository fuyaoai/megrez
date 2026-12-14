package table

import (
	"math"
	"sort"
	"strings"

	"github.com/fuyaoai/megrez/internal/layout"
)

// DetectAligned reconstructs borderless tables from column alignment: a run of
// lines whose fragments share two or more stable x anchors is a table.
func DetectAligned(lines []layout.Line) []layout.Table {
	if len(lines) < 2 {
		return nil
	}
	var out []layout.Table
	i := 0
	for i < len(lines) {
		j := i + 1
		for j < len(lines) {
			prev, cur := lines[j-1], lines[j]
			gap := prev.Y - cur.Y
			// Size is the line's type size; H is its box height. OCR lines carry
			// H but not always Size, and a zero here would split every row into
			// its own group.
			size := math.Max(prev.Size, cur.Size)
			if size <= 0 {
				size = math.Max(prev.H, cur.H)
			}
			if gap > size*2.2 {
				break
			}
			j++
		}
		if t := buildAligned(lines[i:j]); t != nil {
			out = append(out, *t)
			i = j
			continue
		}
		i++
	}
	return out
}

func buildAligned(group []layout.Line) *layout.Table {
	if len(group) < 2 {
		return nil
	}
	// candidate anchors: left edge of every fragment
	type anchor struct {
		x     float64
		count int
	}
	var anchors []anchor
	for _, l := range group {
		for _, f := range l.Frags {
			hit := false
			for i := range anchors {
				if math.Abs(anchors[i].x-f.X) <= 14 {
					anchors[i].count++
					hit = true
					break
				}
			}
			if !hit {
				anchors = append(anchors, anchor{f.X, 1})
			}
		}
	}
	minRows := int(math.Ceil(float64(len(group)) * 0.7))
	var cols []float64
	for _, a := range anchors {
		if a.count >= minRows {
			cols = append(cols, a.x)
		}
	}
	if len(cols) < 2 {
		return nil
	}
	sort.Float64s(cols)
	// merge anchors closer than 10pt
	var merged []float64
	for _, x := range cols {
		if len(merged) == 0 || x-merged[len(merged)-1] > 10 {
			merged = append(merged, x)
		}
	}
	cols = merged
	if len(cols) < 2 || len(cols) > 12 {
		return nil
	}

	t := &layout.Table{Rows: len(group), Cols: len(cols)}
	t.X = cols[0]
	top := group[0].Y + group[0].H
	bottom := group[len(group)-1].Y - group[len(group)-1].H
	t.Y = bottom
	t.H = top - bottom
	// The last column's right edge comes from the table width, so it has to be
	// computed before the cell loop. Leaving it 0 made every cell in the last
	// column span zero width and swallow (or drop) its text.
	t.W = cols[len(cols)-1] - cols[0]
	for r, l := range group {
		topR := l.Y + l.H
		botR := l.Y - l.H
		if r > 0 {
			botR = (group[r-1].Y + group[r].Y) / 2
			topR = botR + (group[r-1].Y - group[r].Y)
		}
		for c, x := range cols {
			xEnd := t.X + t.W
			if c+1 < len(cols) {
				xEnd = cols[c+1]
			}
			var parts []string
			for _, f := range l.Frags {
				if f.X >= x-3 && f.X < xEnd-3 || (c == len(cols)-1 && f.X >= x-3) {
					parts = append(parts, f.Text)
				}
			}
			txt := strings.TrimSpace(strings.Join(parts, " "))
			t.Cells = append(t.Cells, layout.Cell{Row: r, Col: c, RowSpan: 1, ColSpan: 1, X: x, Y: botR, W: xEnd - x, H: topR - botR, Text: txt})
		}
	}
	withText := 0
	for _, c := range t.Cells {
		if c.Text != "" {
			withText++
		}
	}
	t.Score = float64(withText) / float64(len(t.Cells))
	if t.Score < 0.6 {
		return nil
	}
	// reject tables whose rows are just prose lines
	for _, c := range t.Cells {
		if len([]rune(c.Text)) > 140 {
			return nil
		}
	}
	return t
}
