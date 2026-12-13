package layout

import (
	"math"
	"sort"

	"github.com/fuyaoai/megrez/internal/content"
)

// OrderByStream reorders a page's lines by the position of their first glyph in
// the PDF content stream. Producers (LaTeX, Word, InDesign) usually write text
// in reading order, so this recovers order that geometry alone cannot — for
// two-column pages above all. It is only applied when the result is
// self-consistent (see streamTrusted); otherwise the geometric order stands.
func OrderByStream(p *Page, glyphs []content.Glyph, regions []Region) bool {
	if len(p.Blocks) == 0 || len(glyphs) == 0 {
		return false
	}
	// index glyphs by approximate (x,y) → stream position
	type key struct{ x, y int }
	pos := make(map[key]int, len(glyphs))
	for i, g := range glyphs {
		if g.Invisible || g.S == "" {
			continue
		}
		k := key{int(math.Round(g.X)), int(math.Round(g.Y))}
		if _, ok := pos[k]; !ok {
			pos[k] = i
		}
	}
	var lines []Line
	for _, b := range p.Blocks {
		lines = append(lines, b.Lines...)
	}
	if len(lines) < 4 {
		return false
	}
	order := make([]int, len(lines))
	for i, l := range lines {
		best, bestD := -1, math.Inf(1)
		for dx := 0; dx <= 8; dx++ {
			k := key{int(math.Round(l.X)) + dx, int(math.Round(l.Y))}
			if p, ok := pos[k]; ok {
				d := float64(dx)
				if d < bestD {
					best, bestD = p, d
				}
			}
		}
		if best < 0 {
			return false // a line we cannot place: do not trust the stream
		}
		order[i] = best
	}
	if !streamTrusted(lines, order, regions, p.Height) {
		return false
	}
	idx := make([]int, len(lines))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		if order[idx[a]] != order[idx[b]] {
			return order[idx[a]] < order[idx[b]]
		}
		return lines[idx[a]].X < lines[idx[b]].X
	})
	sorted := make([]Line, len(lines))
	for i, j := range idx {
		sorted[i] = lines[j]
	}
	p.Blocks = groupRuns(sorted)
	return true
}

// streamTrusted checks that the stream order is monotone in y within each
// column: a line that jumps back up inside its own column means the producer
// did not write in reading order (scanned or tool-generated PDFs).
func streamTrusted(lines []Line, order []int, regions []Region, pageH float64) bool {
	idx := make([]int, len(lines))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return order[idx[a]] < order[idx[b]] })
	// Columns come from the layout model's text regions when available: a page
	// whose gutter is only a few points wide defeats geometric gutter detection,
	// but the model still separates the columns.
	colOf := func(l Line) int {
		if len(regions) == 0 {
			return 0
		}
		cx := l.X + l.W/2
		top := pageH - l.Y
		best, bestD := -1, math.Inf(1)
		for ri, r := range regions {
			x1, y1, x2, y2 := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
			if top < y1-6 || top > y2+6 || cx < x1-6 || cx > x2+6 {
				continue
			}
			if d := math.Abs(cx - (x1 + x2) / 2); d < bestD {
				best, bestD = ri, d
			}
		}
		if best < 0 {
			return -1
		}
		return best
	}
	lastCol, lastY := -1, 0.0
	switches := 0
	for _, i := range idx {
		c := colOf(lines[i])
		if c < 0 {
			return false // a line outside every region: we cannot verify the order
		}
		if c != lastCol {
			switches++
		}
		if c == lastCol && lines[i].Y > lastY+2 {
			return false // jumps back up inside one column
		}
		lastCol, lastY = c, lines[i].Y
	}
	// a real column layout switches a handful of times, not dozens
	if switches > len(regions)+2 {
		return false
	}
	// With regions the model returns one box per paragraph, so column identity
	// is lost. Fall back to x: a line that jumps back up *and* keeps its x
	// position is a genuine out-of-order write.
	lastX, lastY2 := math.NaN(), 0.0
	for _, i := range idx {
		l := lines[i]
		if !math.IsNaN(lastX) && math.Abs(l.X-lastX) < 20 && l.Y > lastY2+2 {
			return false
		}
		lastX, lastY2 = l.X, l.Y
	}
	return true

}

// groupRuns turns a flat, ordered line list back into blocks: consecutive lines
// that belong together (same column, small vertical gap) form one block.
func groupRuns(lines []Line) []Block {
	var out []Block
	var cur []Line
	flush := func() {
		if len(cur) > 0 {
			out = append(out, makeBlock(cur))
		}
		cur = nil
	}
	for i, l := range lines {
		if len(cur) > 0 {
			p := cur[len(cur)-1]
			gap := p.Y - l.Y
			dx := math.Abs(p.X - l.X)
			if gap > math.Max(p.Size, l.Size)*2.2 || gap < -2 || dx > math.Max(12, 0.1*(p.W+l.W)) {
				flush()
			}
		}
		cur = append(cur, l)
		_ = i
	}
	flush()
	return out
}
