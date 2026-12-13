package layout

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Ruby annotation (注音) — Chinese textbooks print pinyin above the characters.
// Treated as ordinary text it lands in the middle of the prose ("…忘却了它的美。
// suT 那雪白的蓑毛…") and destroys the reading flow.
//
// A ruby line is: ASCII letters only, noticeably smaller than body text, short,
// and sitting just above a CJK line whose horizontal span overlaps it.
const (
	rubyMaxWidthRatio = 0.45 // of the page's text width
	rubyGapPt         = 26.0 // vertical distance to the annotated line
)

// AttachRuby folds ruby lines into the line they annotate, as a trailing
// parenthetical, and removes them from the flow. Returns how many were folded.
func AttachRuby(p *Page) int {
	if len(p.Blocks) == 0 {
		return 0
	}
	var lines []Line
	for _, b := range p.Blocks {
		lines = append(lines, b.Lines...)
	}
	if len(lines) < 3 {
		return 0
	}
	// The body size must not be dragged down by the ruby lines themselves:
	// on a heavily annotated page they can outnumber the text lines.
	body := percentileSize(lines, 0.75)
	if body <= 0 {
		return 0
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		minX = math.Min(minX, l.X)
		maxX = math.Max(maxX, l.X+l.W)
	}
	pageW := maxX - minX

	isRuby := func(l Line) bool {
		t := strings.TrimSpace(l.Text())
		if t == "" || len([]rune(t)) > 40 {
			return false
		}
		if l.Size > body*0.88 || l.W > rubyMaxWidthRatio*pageW {
			return false
		}
		letters := 0
		for _, r := range t {
			if unicode.Is(unicode.Han, r) {
				return false
			}
			if unicode.IsLetter(r) || unicode.Is(unicode.Mn, r) || r == ' ' {
				letters++
			}
		}
		// pinyin is mostly latin letters; a stray digit or tone mark is fine
		return letters >= len([]rune(t))*3/4
	}

	folded := make(map[int]string) // index in lines → pinyin
	drop := make(map[int]bool)
	for i, l := range lines {
		if !isRuby(l) {
			continue
		}
		// the annotated line sits below (larger top = lower on the page)
		best, bestD := -1, math.Inf(1)
		for j, c := range lines {
			if j == i || isRuby(c) || !hasHan(c) {
				continue // pinyin only annotates Chinese text
			}
			below := l.Y - c.Y // positive when c is below l
			if below <= 0 || below > rubyGapPt {
				continue
			}
			// Prefer a line whose span covers the annotation; pinyin often sits
			// in the gap between two fragments of the same visual line, so fall
			// back to horizontal distance.
			// distance between the two spans; 0 when they overlap
			var gap float64
			if c.X > l.X+l.W {
				gap = c.X - (l.X + l.W)
			} else if l.X > c.X+c.W {
				gap = l.X - (c.X + c.W)
			}
			if gap > 60 {
				continue
			}
			score := below + gap*0.5
			if score < bestD {
				best, bestD = j, score
			}
		}
		if best < 0 {
			// No line directly below (annotation for a character inside a figure,
			// or the page's last line): fall back to the nearest line vertically.
			for j, c := range lines {
				if j == i || isRuby(c) || !hasHan(c) {
					continue
				}
				var gap float64
				if c.X > l.X+l.W {
					gap = c.X - (l.X + l.W)
				} else if l.X > c.X+c.W {
					gap = l.X - (c.X + c.W)
				}
				if gap > 60 {
					continue
				}
				dy := math.Abs(l.Y - c.Y)
				if dy > 40 {
					continue
				}
				score := dy + gap*0.5
				if score < bestD {
					best, bestD = j, score
				}
			}
		}
		if best < 0 {
			continue
		}
		if prev, ok := folded[best]; ok {
			folded[best] = prev + " " + strings.TrimSpace(l.Text())
		} else {
			folded[best] = strings.TrimSpace(l.Text())
		}
		drop[i] = true
	}
	if len(folded) == 0 {
		return 0
	}
	for i, py := range folded {
		lines[i].Ruby = py
	}
	var kept []Line
	for i, l := range lines {
		if !drop[i] {
			kept = append(kept, l)
		}
	}
	p.Blocks = groupRubyRuns(kept)
	return len(folded)
}

// groupRubyRuns rebuilds blocks from lines, keeping their order.
func groupRubyRuns(lines []Line) []Block {
	var out []Block
	var cur []Line
	flush := func() {
		if len(cur) > 0 {
			out = append(out, makeBlock(cur))
		}
		cur = nil
	}
	for _, l := range lines {
		if len(cur) > 0 {
			p := cur[len(cur)-1]
			gap := p.Y - l.Y
			dx := math.Abs(p.X - l.X)
			if gap > math.Max(p.Size, l.Size)*2.2 || gap < -2 || dx > math.Max(12, 0.1*(p.W+l.W)) {
				flush()
			}
		}
		cur = append(cur, l)
	}
	flush()
	return out
}

// hasHan reports whether the line contains any Chinese character. Pinyin
// annotation only exists above Chinese text; without this guard an English
// footnote or a small caption gets swallowed as if it were ruby.
func hasHan(l Line) bool {
	for _, r := range l.Text() {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func percentileSize(lines []Line, q float64) float64 {
	sizes := make([]float64, 0, len(lines))
	for _, l := range lines {
		if l.Size > 0 {
			sizes = append(sizes, l.Size)
		}
	}
	if len(sizes) == 0 {
		return 0
	}
	sort.Float64s(sizes)
	i := int(float64(len(sizes)-1) * q)
	return sizes[i]
}
