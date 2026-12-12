package layout

import "math"

// Region is a layout-model text region (one column or one text block).
type Region struct {
	Box   [4]float64 // image space: origin top-left, points
	Label string
}

// SplitByRegions cuts lines that straddle two layout regions. Without this a
// line whose left part is in one column and whose right part is in the next
// column is emitted as one merged run ("PhilWieppconscientiously"), which
// destroys both the reading order and the words themselves.
func SplitByRegions(p *Page, regions []Region) int {
	if len(regions) < 2 || len(p.Blocks) == 0 {
		return 0
	}
	cut := 0
	for bi := range p.Blocks {
		b := &p.Blocks[bi]
		var out []Line
		for _, l := range b.Lines {
			parts := splitLineByRegions(l, regions, p.Height)
			if len(parts) > 1 {
				cut++
			}
			out = append(out, parts...)
		}
		b.Lines = out
	}
	// rebuild block geometry after cutting
	for bi := range p.Blocks {
		if len(p.Blocks[bi].Lines) == 0 {
			continue
		}
		p.Blocks[bi] = makeBlock(p.Blocks[bi].Lines)
	}
	return cut
}

// splitLineByRegions splits one visual line at every region boundary it crosses.
func splitLineByRegions(l Line, regions []Region, pageH float64) []Line {
	if len(l.Frags) < 2 {
		return []Line{l}
	}
	top := pageH - l.Y
	// which region does each fragment belong to?
	owner := make([]int, len(l.Frags))
	for i, f := range l.Frags {
		cx := f.X + f.W/2
		best, bestD := -1, math.Inf(1)
		for ri, r := range regions {
			x1, y1, x2, y2 := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
			if top < y1-4 || top > y2+4 {
				continue
			}
			if cx < x1-4 || cx > x2+4 {
				continue
			}
			d := math.Abs(cx - (x1+x2)/2)
			if d < bestD {
				best, bestD = ri, d
			}
		}
		owner[i] = best
	}
	// group consecutive fragments by owner
	var groups [][]Frag
	last := owner[0] - 1
	for i, f := range l.Frags {
		if owner[i] != last || len(groups) == 0 {
			groups = append(groups, nil)
			last = owner[i]
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], f)
	}
	if len(groups) < 2 {
		return []Line{l}
	}
	var out []Line
	for _, g := range groups {
		if len(g) == 0 {
			continue
		}
		nl := makeLine(g)
		if nl.Text() == "" {
			continue
		}
		out = append(out, nl)
	}
	if len(out) < 2 {
		return []Line{l}
	}
	return out
}
