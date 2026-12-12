package layout

import (
	"fmt"
	"math"
	"os"
	"sort"
)

// taggedLine keeps the layout model's labels attached to a line while it moves.
type taggedLine struct {
	Line
	level int
	kind  string
}

// OrderByRegions rebuilds the reading order from the layout model's text
// regions. The model already separates columns even when the gutter is only a
// few points wide, which defeats geometric gutter detection.
//
// Order: full-width regions act as separators (they split the page into bands);
// inside a band, regions are grouped into columns left→right, and each column
// runs top→bottom.
func OrderByRegions(p *Page, regions []Region) bool {
	if len(regions) < 2 || len(p.Blocks) == 0 {
		return false
	}
	var lines []taggedLine
	for _, b := range p.Blocks {
		for _, l := range b.Lines {
			lines = append(lines, taggedLine{Line: l, level: b.Level, kind: b.Kind})
		}
	}
	if len(lines) < 4 {
		return false
	}
	// assign each line to a region; bail out if any line is unassigned
	owner := make([]int, len(lines))
	for i, l := range lines {
		o := regionOf(l.Line, regions, p.Height)
		if o < 0 {
			if os.Getenv("MEGREZ_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "regionorder: unassigned line x=%.0f y=%.0f %q\n", l.X, l.Y, l.Text())
			}
			return false
		}
		owner[i] = o
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, r := range regions {
		minX = math.Min(minX, r.Box[0])
		maxX = math.Max(maxX, r.Box[2])
	}
	contentW := maxX - minX
	if contentW < 100 {
		return false
	}
	// band index per region: regions that overlap vertically share a band
	type band struct{ y1, y2 float64 }
	var bands []band
	bandOf := make([]int, len(regions))
	rs := make([]int, len(regions))
	for i := range rs {
		rs[i] = i
	}
	sort.Slice(rs, func(a, b int) bool { return regions[rs[a]].Box[1] < regions[rs[b]].Box[1] })
	for _, ri := range rs {
		r := regions[ri]
		placed := false
		for bi := range bands {
			ov := math.Min(bands[bi].y2, r.Box[3]) - math.Max(bands[bi].y1, r.Box[1])
			if ov > 0.4*math.Min(bands[bi].y2-bands[bi].y1, r.Box[3]-r.Box[1]) {
				bands[bi].y1 = math.Min(bands[bi].y1, r.Box[1])
				bands[bi].y2 = math.Max(bands[bi].y2, r.Box[3])
				bandOf[ri] = bi
				placed = true
				break
			}
		}
		if !placed {
			bands = append(bands, band{r.Box[1], r.Box[3]})
			bandOf[ri] = len(bands) - 1
		}
	}
	// lines per region, top→bottom
	byRegion := make([][]taggedLine, len(regions))
	for i, l := range lines {
		byRegion[owner[i]] = append(byRegion[owner[i]], l)
	}
	for ri := range byRegion {
		ls := byRegion[ri]
		sort.SliceStable(ls, func(a, b int) bool {
			if math.Abs(ls[a].Y-ls[b].Y) > 2 {
				return ls[a].Y > ls[b].Y
			}
			return ls[a].X < ls[b].X
		})
		byRegion[ri] = ls
	}
	// order regions: band by band, columns left→right inside a band
	order := make([]int, 0, len(regions))
	bandIdx := make([]int, len(bands))
	for i := range bandIdx {
		bandIdx[i] = i
	}
	sort.Slice(bandIdx, func(a, b int) bool { return bands[bandIdx[a]].y1 < bands[bandIdx[b]].y1 })
	for _, bi := range bandIdx {
		var members []int
		for ri := range regions {
			if bandOf[ri] == bi && len(byRegion[ri]) > 0 {
				members = append(members, ri)
			}
		}
		if len(members) == 0 {
			continue
		}
		// a full-width region is a separator: emit it alone
		if len(members) == 1 && regions[members[0]].Box[2]-regions[members[0]].Box[0] > 0.72*contentW {
			order = append(order, members[0])
			continue
		}
		sort.Slice(members, func(a, b int) bool {
			return regions[members[a]].Box[0] < regions[members[b]].Box[0]
		})
		order = append(order, members...)
	}
	var sorted []taggedLine
	for _, ri := range order {
		sorted = append(sorted, byRegion[ri]...)
	}
	if len(sorted) != len(lines) {
		return false
	}
	if os.Getenv("MEGREZ_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "regionorder: ok regions=%d bands=%d\n", len(regions), len(bands))
	}
	p.Blocks = groupTagged(sorted)
	return true
}

// groupTagged rebuilds blocks from reordered lines, keeping the layout model's
// title level and the header/footer kind on each line.
func groupTagged(lines []taggedLine) []Block {
	var out []Block
	var cur []Line
	curLvl, curKind := 0, ""
	flush := func() {
		if len(cur) == 0 {
			return
		}
		nb := makeBlock(cur)
		nb.Level = curLvl
		nb.Kind = curKind
		out = append(out, nb)
		cur = nil
	}
	for _, t := range lines {
		if len(cur) > 0 {
			p := cur[len(cur)-1]
			gap := p.Y - t.Y
			dx := math.Abs(p.X - t.X)
			if gap > math.Max(p.Size, t.Size)*2.2 || gap < -2 || dx > math.Max(12, 0.1*(p.W+t.W)) ||
				t.level != curLvl || t.kind != curKind {
				flush()
			}
		}
		if len(cur) == 0 {
			curLvl, curKind = t.level, t.kind
		}
		cur = append(cur, t.Line)
	}
	flush()
	return out
}

func regionOf(l Line, regions []Region, pageH float64) int {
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
	if best >= 0 {
		return best
	}
	// The model misses some text (running heads, reference lists). Attach such a
	// line to the region in the same column with the smallest vertical distance;
	// reject the page when it is too far from everything.
	bestD = math.Inf(1)
	for ri, r := range regions {
		x1, y1, x2, y2 := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
		if cx < x1-12 || cx > x2+12 {
			continue
		}
		var d float64
		switch {
		case top < y1:
			d = y1 - top
		case top > y2:
			d = top - y2
		default:
			d = 0
		}
		if d < bestD {
			best, bestD = ri, d
		}
	}
	if best >= 0 && bestD <= 60 {
		return best
	}
	// Last resort: nearest region by vertical distance in the same half of the
	// page. A line the model missed (reference lists, running heads) still
	// belongs to the column it sits in.
	bestD = math.Inf(1)
	for ri, r := range regions {
		x1, y1, x2, y2 := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
		// horizontal distance to the region, large when the region is in the other column
		var hd float64
		switch {
		case cx < x1:
			hd = x1 - cx
		case cx > x2:
			hd = cx - x2
		}
		var vd float64
		switch {
		case top < y1:
			vd = y1 - top
		case top > y2:
			vd = top - y2
		}
		d := vd + hd*4 // a different column is far worse than a different paragraph
		if d < bestD {
			best, bestD = ri, d
		}
	}
	if best >= 0 && bestD <= 300 {
		return best
	}
	return -1
}
