package layout

import (
	"fmt"
	"math"
	"os"

	"github.com/fuyaoai/megrez/internal/content"
)

// splitByGutter partitions glyphs into two columns using a coverage profile.
// Glyphs are short, so a gutter stays visible even when full-width captions
// would merge whole lines together.
func splitByGutter(gs []content.Glyph) (left, right, spanning []content.Glyph, ok bool) {
	lines := buildLines(gs)
	if len(lines) < 10 {
		return nil, nil, nil, false
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		minX = math.Min(minX, l.X)
		maxX = math.Max(maxX, l.X+l.W)
	}
	contentW := maxX - minX
	if contentW < 240 {
		return nil, nil, nil, false
	}

	// gate: a real two-column page has few full-width lines; a page with a
	// sidebar or a wide table has many
	full := 0
	for _, l := range lines {
		if l.W > 0.75*contentW {
			full++
		}
	}
	if float64(full)/float64(len(lines)) > 0.18 {
		return nil, nil, nil, false
	}

	// cluster line left edges; a two-column page has two dominant margins
	type mode struct {
		x     float64
		count int
	}
	var modes []mode
	for _, l := range lines {
		found := false
		for i := range modes {
			if math.Abs(modes[i].x-l.X) <= 3 {
				modes[i].count++
				found = true
				break
			}
		}
		if !found {
			modes = append(modes, mode{l.X, 1})
		}
	}
	if len(modes) < 2 {
		return nil, nil, nil, false
	}
	// keep the two heaviest, with a real separation
	for i := 1; i < len(modes); i++ {
		for j := i; j > 0 && modes[j].count > modes[j-1].count; j-- {
			modes[j], modes[j-1] = modes[j-1], modes[j]
		}
	}
	var m1, m2 = modes[0], modes[1]
	if os.Getenv("MEGREZ_DEBUG") != "" {
		n := 5
		if len(modes) < n {
			n = len(modes)
		}
		for i := 0; i < n; i++ {
			fmt.Fprintf(os.Stderr, "mode %.0f x%d\n", modes[i].x, modes[i].count)
		}
	}
	sep := math.Abs(m2.x - m1.x)
	if sep < 0.22*contentW || m2.count < 3 || m1.count < 3 {
		return nil, nil, nil, false
	}
	if os.Getenv("MEGREZ_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "gutter: margins %.0f(%d) %.0f(%d) W=%.0f lines=%d\n", m1.x, m1.count, m2.x, m2.count, contentW, len(lines))
	}
	gut := (m1.x + m2.x) / 2
	fullW := 0.62 * contentW
	for _, g := range gs {
		if g.Invisible || g.S == "" || g.W <= 0 {
			continue
		}
		mid := g.X + g.W
		if g.X < gut && mid > gut && (mid-g.X) > fullW {
			spanning = append(spanning, g)
			continue
		}
		if g.X+g.W/2 < gut {
			left = append(left, g)
		} else {
			right = append(right, g)
		}
	}
	if len(left) < 30 || len(right) < 30 {
		return nil, nil, nil, false
	}
	return left, right, spanning, true
}

