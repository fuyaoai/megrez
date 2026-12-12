package layout

import (
	"math"
	"sort"
)

// orderLines builds blocks in reading order using the "band → column" model:
// full-width elements split the page into horizontal bands; inside a band,
// lines are clustered into columns and emitted left-to-right.
func orderLines(lines []Line) []Block {
	if len(lines) == 0 {
		return nil
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		minX = math.Min(minX, l.X)
		maxX = math.Max(maxX, l.X+l.W)
	}
	contentW := maxX - minX
	if contentW < 120 {
		return xyCut(lines, 0)
	}
	sorted := append([]Line(nil), lines...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if math.Abs(sorted[i].Y-sorted[j].Y) > 0.5 {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	var blocks []Block
	var band []Line
	flush := func() {
		if len(band) == 0 {
			return
		}
		blocks = append(blocks, bandBlocks(band, contentW)...)
		band = nil
	}
	for _, l := range sorted {
		if l.W >= 0.72*contentW {
			flush()
			blocks = append(blocks, makeBlock([]Line{l}))
			continue
		}
		band = append(band, l)
	}
	flush()
	return blocks
}

// bandBlocks emits a horizontal band: columns left→right when the band is
// genuinely multi-column, otherwise top→bottom.
func bandBlocks(band []Line, contentW float64) []Block {
	cols := clusterColumns(band, contentW)
	if len(cols) < 2 {
		return xyCut(band, 0)
	}
	// a real multi-column band needs at least two populated columns with
	// vertical overlap
	if cols[0].count < 3 || cols[1].count < 3 || !colsOverlap(cols[0], cols[1]) {
		return xyCut(band, 0)
	}
	var out []Block
	for _, c := range cols {
		out = append(out, xyCut(c.lines, 0)...)
	}
	return out
}

type colCluster struct {
	x1, x2 float64
	lines  []Line
	count  int
}

func clusterColumns(band []Line, contentW float64) []colCluster {
	var cols []colCluster
	sorted := append([]Line(nil), band...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].X < sorted[j].X })
	for _, l := range sorted {
		placed := false
		for i := range cols {
			// overlap or near-touch: same column
			if l.X <= cols[i].x2+math.Max(6, 0.02*contentW) && l.X+l.W >= cols[i].x1-math.Max(6, 0.02*contentW) {
				cols[i].x1 = math.Min(cols[i].x1, l.X)
				cols[i].x2 = math.Max(cols[i].x2, l.X+l.W)
				cols[i].lines = append(cols[i].lines, l)
				cols[i].count++
				placed = true
				break
			}
		}
		if !placed {
			cols = append(cols, colCluster{x1: l.X, x2: l.X + l.W, lines: []Line{l}, count: 1})
		}
	}
	sort.SliceStable(cols, func(i, j int) bool { return cols[i].x1 < cols[j].x1 })
	// merge columns whose gap is tiny (they were split by a stray wide line)
	var merged []colCluster
	for _, c := range cols {
		if n := len(merged); n > 0 && c.x1-merged[n-1].x2 < 10 {
			merged[n-1].x2 = math.Max(merged[n-1].x2, c.x2)
			merged[n-1].lines = append(merged[n-1].lines, c.lines...)
			merged[n-1].count += c.count
			continue
		}
		merged = append(merged, c)
	}
	return merged
}

func colsOverlap(a, b colCluster) bool {
	amin, amax := math.Inf(1), math.Inf(-1)
	bmin, bmax := math.Inf(1), math.Inf(-1)
	for _, l := range a.lines {
		amin = math.Min(amin, l.Y-l.H)
		amax = math.Max(amax, l.Y)
	}
	for _, l := range b.lines {
		bmin = math.Min(bmin, l.Y-l.H)
		bmax = math.Max(bmax, l.Y)
	}
	ov := math.Min(amax, bmax) - math.Max(amin, bmin)
	h := math.Max(amax-amin, bmax-bmin)
	return h > 0 && ov > 0.35*h
}
