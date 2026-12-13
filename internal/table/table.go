// Package table reconstructs tables from vector lines and rects (the pdfplumber
// "lattice" strategy): collinear strokes become grid lines, their intersections
// become cells, and text is assigned by geometric containment.
package table

import (
	"math"
	"sort"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/layout"
)

type hline struct{ y, x1, x2 float64 }
type vline struct{ x, y1, y2 float64 }

const (
	tolLine    = 1.5 // pts: strokes within this distance are the same grid line
	tolSnap    = 3.0 // pts: gaps smaller than this are snapped shut
	minSpan    = 8.0 // pts: shortest acceptable cell edge
	minCellTxt = 1   // a table must contain text
)

// Detect finds lattice tables on a page.
func Detect(gs []content.Glyph, segs []content.Segment, rects []content.Rect, pageW, pageH float64) []layout.Table {
	hs, vs := strokes(segs, rects)
	if len(hs) < 2 || len(vs) < 2 {
		return nil
	}
	hs = mergeH(hs)
	vs = mergeV(vs)

	// group candidate coordinates
	ys := clusterH(hs)
	xs := clusterV(vs)
	if len(ys) < 2 || len(xs) < 2 {
		return nil
	}
	if len(xs) > 40 || len(ys) > 80 {
		return nil // not a table, probably page furniture
	}

	var out []layout.Table
	for _, band := range yBands(ys) {
		if band[1]-band[0] < 1 {
			continue
		}
		rows := pick(hs, band[0], band[1])
		if len(rows) < 2 {
			continue
		}
		t := buildGrid(hs, vs, rows, xs, gs)
		if t != nil && sane(t, pageW, pageH) {
			out = append(out, *t)
		}
	}
	// fall back: treat the whole page as one lattice when the band split found nothing
	if len(out) == 0 {
		if t := buildGrid(hs, vs, hs, xs, gs); t != nil && sane(t, pageW, pageH) {
			out = append(out, *t)
		}
	}
	return out
}

func strokes(segs []content.Segment, rects []content.Rect) ([]hline, []vline) {
	var hs []hline
	var vs []vline
	for _, s := range segs {
		if math.Abs(s.Y1-s.Y2) <= 0.6 && math.Abs(s.X2-s.X1) > minSpan {
			hs = append(hs, hline{y: (s.Y1 + s.Y2) / 2, x1: math.Min(s.X1, s.X2), x2: math.Max(s.X1, s.X2)})
		} else if math.Abs(s.X1-s.X2) <= 0.6 && math.Abs(s.Y2-s.Y1) > minSpan {
			vs = append(vs, vline{x: (s.X1 + s.X2) / 2, y1: math.Min(s.Y1, s.Y2), y2: math.Max(s.Y1, s.Y2)})
		}
	}
	for _, r := range rects {
		if r.W > 400 || r.H > 400 {
			continue
		}
		hs = append(hs,
			hline{y: r.Y, x1: r.X, x2: r.X + r.W},
			hline{y: r.Y + r.H, x1: r.X, x2: r.X + r.W})
		vs = append(vs,
			vline{x: r.X, y1: r.Y, y2: r.Y + r.H},
			vline{x: r.X + r.W, y1: r.Y, y2: r.Y + r.H})
	}
	return hs, vs
}

func mergeH(in []hline) []hline {
	sort.Slice(in, func(i, j int) bool {
		if math.Abs(in[i].y-in[j].y) > 0.01 {
			return in[i].y > in[j].y
		}
		return in[i].x1 < in[j].x1
	})
	var out []hline
	for _, s := range in {
		merged := false
		for i := range out {
			if math.Abs(out[i].y-s.y) <= tolLine && s.x1 <= out[i].x2+tolSnap && s.x2 >= out[i].x1-tolSnap {
				out[i].x1 = math.Min(out[i].x1, s.x1)
				out[i].x2 = math.Max(out[i].x2, s.x2)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, s)
		}
	}
	return out
}

func mergeV(in []vline) []vline {
	sort.Slice(in, func(i, j int) bool {
		if math.Abs(in[i].x-in[j].x) > 0.01 {
			return in[i].x < in[j].x
		}
		return in[i].y1 > in[j].y1
	})
	var out []vline
	for _, s := range in {
		merged := false
		for i := range out {
			if math.Abs(out[i].x-s.x) <= tolLine && s.y1 <= out[i].y2+tolSnap && s.y2 >= out[i].y1-tolSnap {
				out[i].y1 = math.Min(out[i].y1, s.y1)
				out[i].y2 = math.Max(out[i].y2, s.y2)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, s)
		}
	}
	return out
}

func clusterH(items []hline) []float64 {
	var out []float64
	for i := range items {
		v := items[i].y
		if len(out) == 0 || math.Abs(out[len(out)-1]-v) > tolLine {
			out = append(out, v)
		}
	}
	sort.Float64s(out)
	return out
}

func clusterV(items []vline) []float64 {
	var out []float64
	for _, it := range items {
		if len(out) == 0 || math.Abs(out[len(out)-1]-it.x) > tolLine {
			out = append(out, it.x)
		}
	}
	sort.Float64s(out)
	return out
}

// yBands splits horizontal lines into vertical bands where at least two lines
// share a similar x-range (a table region rather than scattered rules).
func yBands(ys []float64) [][2]float64 {
	if len(ys) < 2 {
		return nil
	}
	var out [][2]float64
	lo, hi := ys[0], ys[0]
	for _, y := range ys[1:] {
		if hi-y > 200 {
			out = append(out, [2]float64{lo, hi})
			lo, hi = y, y
			continue
		}
		lo = y
	}
	out = append(out, [2]float64{lo, hi})
	return out
}

func pick(hs []hline, lo, hi float64) []hline {
	var out []hline
	for _, h := range hs {
		if h.y >= lo-tolLine && h.y <= hi+tolLine {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].y > out[j].y })
	return out
}

func buildGrid(hs []hline, vs []vline, rows []hline, xs []float64, gs []content.Glyph) *layout.Table {
	// distinct row lines
	var ys []float64
	for _, h := range rows {
		if len(ys) == 0 || math.Abs(ys[len(ys)-1]-h.y) > tolLine {
			ys = append(ys, h.y)
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(ys)))
	if len(ys) < 2 || len(xs) < 2 {
		return nil
	}
	t := &layout.Table{Rows: len(ys) - 1, Cols: len(xs) - 1}
	t.X = xs[0]
	t.Y = ys[len(ys)-1] // bottom edge (PDF origin is bottom-left)
	t.W = xs[len(xs)-1] - xs[0]
	t.H = ys[0] - t.Y

	// internal vertical borders that are missing => merged cells (colspan)
	hasV := func(x, yTop, yBot float64) bool {
		for _, v := range vs {
			if math.Abs(v.x-x) <= tolLine && v.y1 <= yBot+tolSnap*2 && v.y2 >= yTop-tolSnap*2 {
				return true
			}
		}
		return false
	}
	hasH := func(y, xL, xR float64) bool {
		for _, h := range hs {
			if math.Abs(h.y-y) <= tolLine && h.x1 <= xL+tolSnap*2 && h.x2 >= xR-tolSnap*2 {
				return true
			}
		}
		return false
	}

	// outer border check: table must be closed on all four sides
	if !hasH(ys[0], xs[0], xs[len(xs)-1]) || !hasH(ys[len(ys)-1], xs[0], xs[len(xs)-1]) {
		return nil
	}
	outerV := 0
	if hasV(xs[0], ys[len(ys)-1], ys[0]) {
		outerV++
	}
	if hasV(xs[len(xs)-1], ys[len(ys)-1], ys[0]) {
		outerV++
	}
	if outerV < 2 {
		return nil
	}

	// cell occupancy
	used := make([][]bool, t.Rows)
	for i := range used {
		used[i] = make([]bool, t.Cols)
	}
	for r := 0; r < t.Rows; r++ {
		for c := 0; c < t.Cols; c++ {
			if used[r][c] {
				continue
			}
			x0, x1 := xs[c], xs[c+1]
			y0, y1 := ys[r+1], ys[r]
			if x1-x0 < minSpan || y1-y0 < minSpan {
				continue
			}
			// extend right while the internal border is missing
			cSpan := 1
			for c+cSpan < t.Cols && !hasV(xs[c+cSpan], y0, y1) {
				cSpan++
			}
			// extend down while the internal border is missing
			rSpan := 1
			for r+rSpan < t.Rows && !hasH(ys[r+rSpan], x0, x1) {
				rSpan++
			}
			cell := layout.Cell{Row: r, Col: c, RowSpan: rSpan, ColSpan: cSpan, X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			for rr := r; rr < r+rSpan && rr < t.Rows; rr++ {
				for cc := c; cc < c+cSpan && cc < t.Cols; cc++ {
					used[rr][cc] = true
				}
			}
			cell.Text = textIn(gs, cell)
			t.Cells = append(t.Cells, cell)
		}
	}
	if len(t.Cells) < 4 {
		return nil
	}
	// score: share of cells with text + grid regularity
	withText := 0
	for _, c := range t.Cells {
		if c.Text != "" {
			withText++
		}
	}
	t.Score = float64(withText) / float64(len(t.Cells))
	if withText < minCellTxt {
		return nil
	}
	return t
}

// sane rejects chart grids and page frames that look like tables to a lattice
// detector but are not tabular data.
func sane(t *layout.Table, pageW, pageH float64) bool {
	if t.Cols < 2 || t.Rows < 2 || t.Cols > 20 || t.Rows > 60 {
		return false
	}
	if t.Score < 0.5 {
		return false
	}
	if pageW > 0 && pageH > 0 && t.W > pageW*0.92 && t.H > pageH*0.75 {
		return false // full-page frame or chart plot area
	}
	withText, totalChars := 0, 0
	for _, c := range t.Cells {
		if c.Text != "" {
			withText++
			totalChars += len([]rune(c.Text))
		}
	}
	if withText < 2 {
		return false
	}
	// a real table cell is short; a swallowed paragraph is not
	if totalChars/withText > 160 {
		return false
	}
	// median cell size must be plausible
	var ws, hs []float64
	for _, c := range t.Cells {
		ws = append(ws, c.W)
		hs = append(hs, c.H)
	}
	if medianF(ws) < 10 || medianF(hs) < 6 {
		return false
	}
	return true
}

func medianF(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	return c[len(c)/2]
}

func textIn(gs []content.Glyph, c layout.Cell) string {
	type piece struct {
		x, y float64
		s    string
	}
	var ps []piece
	for _, g := range gs {
		if g.Invisible || g.S == "" {
			continue
		}
		cx, cy := g.X+g.W/2, g.Y+g.H*0.35
		if cx >= c.X-1 && cx <= c.X+c.W+1 && cy >= c.Y-1 && cy <= c.Y+c.H+1 {
			ps = append(ps, piece{g.X, g.Y, g.S})
		}
	}
	if len(ps) == 0 {
		return ""
	}
	sort.SliceStable(ps, func(i, j int) bool {
		if math.Abs(ps[i].y-ps[j].y) > 1.5 {
			return ps[i].y > ps[j].y
		}
		return ps[i].x < ps[j].x
	})
	var b []byte
	lastY := ps[0].y
	for _, p := range ps {
		if math.Abs(p.y-lastY) > 1.5 {
			b = append(b, '\n')
			lastY = p.y
		}
		b = append(b, p.s...)
	}
	return string(b)
}
