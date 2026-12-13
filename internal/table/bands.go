package table

import (
	"fmt"
	"regexp"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/fuyaoai/megrez/internal/layout"
)

// DetectBanded reconstructs borderless tables (academic/Excel-style) from column
// alignment. It works on unsplit rows so a table row keeps all of its cells.
func DetectBanded(rows []layout.Line, pageH, pageW float64) []layout.Table {
	rows = mergeRows(rows)
	if len(rows) < 3 {
		return nil
	}

	// Column discovery: cluster fragment left edges and right edges separately;
	// left edges catch text columns, right edges catch right-aligned numbers.
	type edgeCluster struct {
		x     float64
		rows  map[int]bool
	}
	cluster := func(get func(layout.Frag) (float64, float64)) []edgeCluster {
		var cl []edgeCluster
		for ri, l := range rows {
			for _, f := range l.Frags {
				x, w := get(f)
				if w <= 0 {
					continue
				}
				placed := false
				for i := range cl {
					if math.Abs(cl[i].x-x) <= 10 {
						cl[i].rows[ri] = true
						placed = true
						break
					}
				}
				if !placed {
					cl = append(cl, edgeCluster{x, map[int]bool{ri: true}})
				}
			}
		}
		return cl
	}
	leftC := cluster(func(f layout.Frag) (float64, float64) { return f.X, f.W })
	rightC := cluster(func(f layout.Frag) (float64, float64) { return f.X + f.W, f.W })
	var xs []float64
	for _, c := range leftC {
		if len(c.rows) >= 3 {
			xs = append(xs, c.x)
		}
	}
	for _, c := range rightC {
		if len(c.rows) >= 3 {
			xs = append(xs, c.x)
		}
	}
	sort.Float64s(xs)
	var cols []colIV
	for _, x := range xs {
		if n := len(cols); n > 0 && x-cols[n-1].x1 < 14 {
			continue
		}
		cols = append(cols, colIV{x1: x, x2: x})
	}
	if os.Getenv("MEGREZ_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "bands: rows=%d cols=%d\n", len(rows), len(cols))
	}
	if len(cols) < 3 || len(cols) > 9 {
		return nil
	}
	// a caption right above the band is strong evidence ("Table 1", "表 2")
	hasCaption := false
	for _, l := range rows {
		t := strings.TrimSpace(l.Text())
		if captionRe.MatchString(t) {
			hasCaption = true
			break
		}
	}

	var out []layout.Table
	i := 0
	for i < len(rows) {
		j := i + 1
		for j < len(rows) {
			gap := rows[j-1].Y - rows[j].Y
			if gap > math.Max(rows[j-1].Size, rows[j].Size)*1.9 {
				break
			}
			j++
		}
		if t := bandTable(rows[i:j], cols, pageH, pageW); t != nil && ((hasCaption && t.Rows >= 3) || t.Rows >= 8) {
			out = append(out, *t)
			i = j
			continue
		}
		i++
	}
	return out
}

// mergeRows recombines lines that share a baseline band: table cells are often
// drawn with slightly different baselines, so a row arrives as several lines.
func mergeRows(rows []layout.Line) []layout.Line {
	if len(rows) == 0 {
		return nil
	}
	sorted := append([]layout.Line(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if math.Abs(sorted[i].Y-sorted[j].Y) > 0.5 {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})
	var out []layout.Line
	var cur []layout.Line
	flush := func() {
		if len(cur) == 0 {
			return
		}
		var frags []layout.Frag
		for _, l := range cur {
			frags = append(frags, l.Frags...)
		}
		sort.SliceStable(frags, func(i, j int) bool { return frags[i].X < frags[j].X })
		l := layout.Line{Frags: frags}
		l.X = frags[0].X
		l.Y = frags[0].Y
		right, top := frags[0].X+frags[0].W, frags[0].Y+frags[0].H
		var sizes []float64
		for _, f := range frags {
			right = math.Max(right, f.X+f.W)
			top = math.Max(top, f.Y+f.H)
			sizes = append(sizes, f.Size)
		}
		l.W = right - l.X
		l.H = top - l.Y
		l.Size = medF(sizes)
		out = append(out, l)
		cur = nil
	}
	for _, l := range sorted {
		if len(cur) > 0 {
			tol := math.Max(3, medF([]float64{cur[0].Size, l.Size})*0.75)
			if cur[0].Y-l.Y > tol {
				flush()
			}
		}
		cur = append(cur, l)
	}
	flush()
	return out
}

func medF(v []float64) float64 {
	if len(v) == 0 {
		return 10
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	return c[len(c)/2]
}

type rowCand struct {
	line   layout.Line
	cols   []int
	anchor []float64
}

var captionRe = regexp.MustCompile(`(?i)^(table|tab\.?|表)\s*\d+`)

type colIV struct {
	x1, x2 float64
	rows   map[int]bool
}

func bandTable(band []layout.Line, cols []colIV, pageH, pageW float64) *layout.Table {
	if len(band) < 3 {
		return nil
	}
	// a table band needs most rows to hit at least two columns
	type rowCells struct {
		y     float64
		h     float64
		texts []string
		hits  int
	}
	var acc []rowCells
	for _, l := range band {
		cells := make([]string, len(cols))
		hits := 0
		for _, f := range l.Frags {
			c := -1
			bestD := math.Inf(1)
			for i := range cols {
				if d := math.Abs(f.X - cols[i].x1); d < bestD {
					c, bestD = i, d
				}
				if d := math.Abs(f.X + f.W - cols[i].x1); d < bestD {
					c, bestD = i, d
				}
			}
			if c < 0 || bestD > 12 {
				continue
			}
			if cells[c] != "" {
				cells[c] += " "
			}
			cells[c] += f.Text
			hits++
		}
		if hits < 2 && len(acc) > 0 {
			prev := &acc[len(acc)-1]
			if prev.y-l.Y < l.Size*2.2 {
				for i := range cells {
					if cells[i] != "" {
						if prev.texts[i] != "" {
							prev.texts[i] += " "
						}
						prev.texts[i] += cells[i]
					}
				}
				prev.h = math.Max(prev.h, prev.y-(l.Y-l.H))
				continue
			}
		}
		acc = append(acc, rowCells{y: l.Y, h: l.H, texts: cells, hits: hits})
	}
	if len(acc) < 3 {
		return nil
	}
	good := 0
	for _, r := range acc {
		if r.hits >= 2 {
			good++
		}
	}
	if good < 3 || float64(good) < 0.4*float64(len(acc)) {
		return nil
	}
	// drop columns that ended up empty
	var keepCols []int
	for c := range cols {
		for _, a := range acc {
			if strings.TrimSpace(a.texts[c]) != "" {
				keepCols = append(keepCols, c)
				break
			}
		}
	}
	if len(keepCols) < 3 {
		return nil
	}
	cols = func() []colIV {
		var out []colIV
		for _, c := range keepCols {
			out = append(out, cols[c])
		}
		return out
	}()
	for i := range acc {
		var nt []string
		for _, c := range keepCols {
			nt = append(nt, acc[i].texts[c])
		}
		acc[i].texts = nt
	}
	t := &layout.Table{Rows: len(acc), Cols: len(cols)}
	t.X = cols[0].x1
	top := acc[0].y + acc[0].h
	bottom := acc[len(acc)-1].y - acc[len(acc)-1].h
	t.Y = bottom
	t.H = top - bottom
	t.W = cols[len(cols)-1].x2 - cols[0].x1
	if t.W <= 0 || t.H <= 0 {
		return nil
	}
	with, long := 0, false
	for r, a := range acc {
		for c := range cols {
			txt := strings.TrimSpace(a.texts[c])
			if txt != "" {
				with++
				if len([]rune(txt)) > 70 {
					long = true
				}
			}
			t.Cells = append(t.Cells, layout.Cell{Row: r, Col: c, RowSpan: 1, ColSpan: 1, X: cols[c].x1, Y: a.y - a.h, W: cols[c].x2 - cols[c].x1, H: a.h, Text: txt})
		}
	}
	// table cells are labels/numbers, not prose
	totalChars := 0
	for _, c := range t.Cells {
		totalChars += len([]rune(c.Text))
	}
	if with > 0 && totalChars/with > 28 {
		return nil
	}
	t.Score = float64(with) / float64(len(t.Cells))
	if t.Score < 0.55 || long {
		return nil
	}
	if pageH > 0 && t.H > 0.55*pageH {
		return nil
	}
	if pageW > 0 && t.W > 0.95*pageW {
		return nil
	}
	// each of the first three columns must appear in most rows
	for c := 0; c < 3 && c < t.Cols; c++ {
		n := 0
		for r := 0; r < t.Rows; r++ {
			if t.CellAt(r, c) != "" {
				n++
			}
		}
		if n < t.Rows/2 {
			return nil
		}
	}
	return t
}
