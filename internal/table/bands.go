package table

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/fuyao/megrez/internal/layout"
)

// DetectBanded reconstructs borderless tables whose cells wrap over several
// visual lines: rows are grouped into bands by vertical spacing, columns are
// inferred from stable x anchors across the whole page.
func DetectBanded(rows []layout.Line) []layout.Table {
	if len(rows) < 4 {
		return nil
	}
	// page-level column anchors
	type anchor struct {
		x     float64
		count int
	}
	var anchors []anchor
	for _, l := range rows {
		for _, f := range l.Frags {
			hit := false
			for i := range anchors {
				if math.Abs(anchors[i].x-f.X) <= 8 {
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
	var xs []float64
	for _, a := range anchors {
		if a.count >= maxInt(4, len(rows)/25) {
			xs = append(xs, a.x)
		}
	}
	sort.Float64s(xs)
	var cols []float64
	for _, x := range xs {
		if len(cols) == 0 || x-cols[len(cols)-1] > 12 {
			cols = append(cols, x)
		}
	}
	if os.Getenv("MEGREZ_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "bands: rows=%d anchors=%d cols=%d\n", len(rows), len(anchors), len(cols))
	}
	if len(cols) < 3 || len(cols) > 12 {
		return nil
	}

	// walk consecutive rows, grouping into bands
	i := 0
	var out []layout.Table
	for i < len(rows) {
		j := i + 1
		for j < len(rows) {
			gap := rows[j-1].Y - rows[j].Y
			if gap > math.Max(rows[j-1].Size, rows[j].Size)*1.6 {
				break
			}
			j++
		}
		if t := bandTable(rows[i:j], cols); t != nil {
			out = append(out, *t)
		}
		i = j
	}
	return out
}

func bandTable(band []layout.Line, cols []float64) *layout.Table {
	if len(band) < 3 {
		return nil
	}
	// how many band lines actually align with the anchors?
	aligned := 0
	for _, l := range band {
		hit := 0
		for _, f := range l.Frags {
			for _, x := range cols {
				if math.Abs(f.X-x) <= 8 {
					hit++
					break
				}
			}
		}
		if hit >= 2 {
			aligned++
		}
	}
	if aligned < len(band)-1 || aligned < 3 {
		return nil
	}
	t := &layout.Table{Rows: len(band), Cols: len(cols)}
	t.X = cols[0]
	top := band[0].Y + band[0].H
	bottom := band[len(band)-1].Y - band[len(band)-1].H
	t.Y = bottom
	t.H = top - bottom
	t.W = cols[len(cols)-1] - cols[0]
	if t.W <= 0 || t.H <= 0 {
		return nil
	}
	for r, l := range band {
		cells := make([]string, len(cols))
		for _, f := range l.Frags {
			best, bestD := 0, math.Inf(1)
			for c, x := range cols {
				if d := math.Abs(f.X - x); d < bestD {
					best, bestD = c, d
				}
			}
			if bestD > 60 {
				continue
			}
			if cells[best] != "" {
				cells[best] += " "
			}
			cells[best] += f.Text
		}
		y0 := l.Y - l.H
		for c := range cols {
			t.Cells = append(t.Cells, layout.Cell{Row: r, Col: c, RowSpan: 1, ColSpan: 1, X: cols[c], Y: y0, W: 40, H: l.H, Text: strings.TrimSpace(cells[c])})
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
	return t
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
