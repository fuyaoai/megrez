package layout

import (
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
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
	if os.Getenv("MEGREZ_MERGE_MARKERS") == "1" {
		return mergeMarkers(blocks)
	}
	return blocks
}

var markerRe = regexp.MustCompile(`^(?:[A-Z]|\d{1,2})(?:\.\d{1,2}){0,3}$`)

// mergeMarkers joins a bare section marker ("B", "2", "A.1") with the heading
// that follows it on the same line. PDFs often draw the marker and the title as
// separate text runs, and splitting them breaks the heading tree.
func mergeMarkers(blocks []Block) []Block {
	var out []Block
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		if i+1 < len(blocks) {
			n := blocks[i+1]
			txt := strings.TrimSpace(b.Text())
			if markerRe.MatchString(txt) && len(b.Lines) == 1 &&
				math.Abs(b.Y-n.Y) < math.Max(b.H, n.H)*0.6 &&
				math.Abs(b.Lines[0].Size-n.Lines[0].Size) < 1.5 {
				merged := b
				merged.Lines = append(append([]Line{}, b.Lines...), n.Lines...)
				// keep the marker line first, then the title lines
				merged.X = math.Min(b.X, n.X)
				merged.Y = math.Max(b.Y, n.Y)
				merged.W = math.Max(b.X+b.W, n.X+n.W) - merged.X
				merged.H = merged.Y - math.Min(b.Y-b.H, n.Y-n.H)
				out = append(out, merged)
				i++
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// bandBlocks emits a horizontal band: columns left→right when the band is
// genuinely multi-column, otherwise top→bottom.
func bandBlocks(band []Line, contentW float64) []Block {
	if len(band) < 4 {
		return xyCut(band, 0)
	}
	var left, right []Line
	ok := false
	if os.Getenv("MEGREZ_COLS") == "profile" {
		left, right, ok = splitByProfile(band)
	} else {
		cols := clusterColumns(band, contentW)
		if len(cols) >= 2 && cols[0].count >= 3 && cols[1].count >= 3 && colsOverlap(cols[0], cols[1]) {
			var out []Block
			for _, c := range cols {
				out = append(out, xyCut(c.lines, 0)...)
			}
			return out
		}
	}
	if !ok {
		return xyCut(band, 0)
	}
	var out []Block
	out = append(out, xyCut(left, 0)...)
	out = append(out, xyCut(right, 0)...)
	return out
}

// splitByProfile finds a vertical whitespace corridor inside the band: a band of
// x where almost no line has ink, running through most of the band's height.
func splitByProfile(band []Line) (left, right []Line, ok bool) {
	minX, maxX := math.Inf(1), math.Inf(-1)
	minY, maxY := math.Inf(1), math.Inf(-1)
	for _, l := range band {
		minX = math.Min(minX, l.X)
		maxX = math.Max(maxX, l.X+l.W)
		minY = math.Min(minY, l.Y-l.H)
		maxY = math.Max(maxY, l.Y)
	}
	w := maxX - minX
	h := maxY - minY
	if w < 160 || h <= 0 {
		return nil, nil, false
	}
	const bin = 2.0
	n := int(w/bin) + 1
	cov := make([]float64, n) // covered height per bin
	for _, l := range band {
		a := int((l.X - minX) / bin)
		b := int((l.X + l.W - minX) / bin)
		if a < 0 {
			a = 0
		}
		if b >= n {
			b = n - 1
		}
		for i := a; i <= b; i++ {
			cov[i] += l.H
		}
	}
	for i := range cov {
		cov[i] /= h
	}
	// longest corridor with coverage below 12%
	bestW, bestI, bestJ := 0.0, 0, 0
	for i := 0; i < n; {
		if cov[i] >= 0.12 {
			i++
			continue
		}
		j := i
		for j < n && cov[j] < 0.12 {
			j++
		}
		gw := float64(j-i) * bin
		if gw > bestW {
			bestW, bestI, bestJ = gw, i, j
		}
		i = j
	}
	if bestW < 10 {
		return nil, nil, false
	}
	gut1 := minX + float64(bestI)*bin
	gut2 := minX + float64(bestJ)*bin
	// corridor must sit inside the page, not at its edge
	if gut1 < minX+0.12*w || gut2 > maxX-0.12*w {
		return nil, nil, false
	}
	// the corridor must be tall: most of the band's lines must be split by it
	split := 0
	for _, l := range band {
		if l.X < gut1-1 && l.X+l.W > gut2+1 {
			// line crosses the corridor: keep it on the wider side
			if l.W > 0.75*w {
				return nil, nil, false // full-width element: not a column layout
			}
		}
		if l.X+l.W <= gut1+1 {
			split++
		} else if l.X >= gut2-1 {
			split++
		}
	}
	if split < len(band)*3/4 {
		return nil, nil, false
	}
	for _, l := range band {
		if l.X+l.W/2 < (gut1+gut2)/2 {
			left = append(left, l)
		} else {
			right = append(right, l)
		}
	}
	if len(left) < 3 || len(right) < 3 {
		return nil, nil, false
	}
	return left, right, true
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
