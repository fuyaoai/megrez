package layout

import (
	"math"
	"regexp"
)

// captionRe matches table/figure captions, which the layout model often labels
// as paragraph_title but which are not headings in the document structure.
var captionRe = regexp.MustCompile(`(?i)^(table|tab\.?|figure|fig\.?|chart|表|图)\s*[:：.\d]`)

// TitleBox is a layout-model region labelled as a title. Coordinates use the
// image convention: origin top-left, units PDF points.
type TitleBox struct {
	Box   [4]float64
	Level int
}

// ApplyTitleBoxes splits lines that a layout model marked as titles out of their
// block, so a heading that got glued to body text by the XY-Cut still comes out
// as a heading. Block order is untouched: reading order must not change.
func ApplyTitleBoxes(p *Page, boxes []TitleBox) {
	p.ModelTitles = true
	if len(boxes) == 0 || len(p.Blocks) == 0 {
		return
	}
	var out []Block
	for _, b := range p.Blocks {
		cur := make([]Line, 0, len(b.Lines))
		curLvl := 0
		flush := func() {
			if len(cur) == 0 {
				return
			}
			nb := makeBlock(cur)
			nb.Level = curLvl
			out = append(out, nb)
			cur = cur[:0]
			curLvl = 0
		}
		for _, l := range b.Lines {
			lvl := titleLevelOf(l, boxes, p.Height)
			if lvl > 0 && len([]rune(l.Text())) <= 120 {
				if lvl != curLvl {
					flush()
					curLvl = lvl
				}
				cur = append(cur, l)
				continue
			}
			if curLvl != 0 {
				flush()
				curLvl = 0
			}
			cur = append(cur, l)
		}
		flush()
	}
	p.Blocks = out
}

func titleLevelOf(l Line, boxes []TitleBox, pageH float64) int {
	top := pageH - l.Y
	for _, tb := range boxes {
		x1, y1, x2, y2 := tb.Box[0], tb.Box[1], tb.Box[2], tb.Box[3]
		ix := math.Max(0, math.Min(l.X+l.W, x2)-math.Max(l.X, x1))
		// the line's centre must sit inside the title box, and most of the line
		// must be covered horizontally. Area ratios are unreliable here: the box
		// is usually taller than the glyphs.
		cy := top - l.H/2
		if cy >= y1-1 && cy <= y2+1 && ix > 0.5*math.Max(l.W, 1) {
			return tb.Level
		}
	}
	return 0
}
