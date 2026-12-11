package layout

import (
	"fmt"
	"math"
	"os"
)

func dbg(format string, a ...any) {
	if os.Getenv("MEGREZ_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "cols: "+format+"\n", a...)
	}
}

// detectColumns finds a page-level vertical gutter that splits the text into two
// columns. It tolerates a few lines that cross the gutter (full-width captions),
// which is exactly what defeats the plain XY-Cut recursion.
func detectColumns(lines []Line) (left, right, spanning []Line, ok bool) {
	if len(lines) < 6 {
		dbg("too few lines: %d", len(lines))
		return nil, nil, nil, false
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		minX = math.Min(minX, l.X)
		maxX = math.Max(maxX, l.X+l.W)
	}
	contentW := maxX - minX
	if contentW < 240 {
		dbg("content too narrow: %.0f", contentW)
		return nil, nil, nil, false
	}

	// full-width elements (titles, captions, rules) must not vote on the gutter
	var narrow []Line
	for _, l := range lines {
		if l.W >= 0.60*contentW {
			spanning = append(spanning, l)
		} else {
			narrow = append(narrow, l)
		}
	}
	if len(narrow) < 6 || len(spanning) > len(lines)/3 {
		dbg("narrow=%d spanning=%d total=%d", len(narrow), len(spanning), len(lines))
		return nil, nil, nil, false
	}

	// cluster line centres; a real gutter shows up as a wide gap
	type c struct{ v float64 }
	cs := make([]float64, 0, len(narrow))
	for _, l := range narrow {
		cs = append(cs, l.X+l.W/2)
	}
	sortFloats(cs)
	bestGap, bestAt := 0.0, 0.0
	for i := 1; i < len(cs); i++ {
		g := cs[i] - cs[i-1]
		if g > bestGap {
			bestGap, bestAt = g, (cs[i-1]+cs[i])/2
		}
	}
	if bestGap < 0.22*contentW {
		dbg("best gap %.0f < %.0f (contentW %.0f, narrow %d)", bestGap, 0.22*contentW, contentW, len(narrow))
		return nil, nil, nil, false
	}

	for _, l := range narrow {
		if l.X+l.W/2 < bestAt {
			left = append(left, l)
		} else {
			right = append(right, l)
		}
	}
	if len(left) < 3 || len(right) < 3 {
		return nil, nil, nil, false
	}
	// both sides must overlap vertically (true columns, not a sidebar)
	if !verticalOverlap(left, right) {
		return nil, nil, nil, false
	}
	return left, right, spanning, true
}

func verticalOverlap(a, b []Line) bool {
	amin, amax := math.Inf(1), math.Inf(-1)
	bmin, bmax := math.Inf(1), math.Inf(-1)
	for _, l := range a {
		amin = math.Min(amin, l.Y-l.H)
		amax = math.Max(amax, l.Y)
	}
	for _, l := range b {
		bmin = math.Min(bmin, l.Y-l.H)
		bmax = math.Max(bmax, l.Y)
	}
	ov := math.Min(amax, bmax) - math.Max(amin, bmin)
	h := math.Max(amax-amin, bmax-bmin)
	return h > 0 && ov > 0.4*h
}

func sortFloats(v []float64) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

func medianLineSize(lines []Line) float64 {
	var v []float64
	for _, l := range lines {
		if l.Size > 0.5 {
			v = append(v, l.Size)
		}
	}
	if len(v) == 0 {
		return 10
	}
	return median(v)
}
