// Package layout turns positioned glyphs into lines, blocks and markdown.
package layout

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/fuyao/megrez/internal/content"
)

// Frag is a horizontal run of glyphs with no big gap inside.
type Frag struct {
	X, Y, W, H float64
	Text       string
	Size       float64
	Bold       bool
	Conf       float64 // OCR confidence, 0 when the text came from the PDF layer
	Gap        float64 // gap to previous fragment on the same line
}

// Line is one visual line (fragments sharing a baseline).
type Line struct {
	X, Y, W, H float64
	Frags      []Frag
	Size       float64 // median glyph size
	Conf       float64 // mean OCR confidence, 0 for the text layer
	Bold       bool
	Ruby       string // pinyin printed above this line (注音), if any
}

// Text joins fragments, inserting a space only when the gap warrants it.
func (l Line) Text() string {
	var b strings.Builder
	for i, f := range l.Frags {
		if i > 0 && needsSpaceBetween(l.Frags[i-1], f, l.Size) {
			b.WriteByte(' ')
		}
		b.WriteString(f.Text)
	}
	return strings.TrimSpace(b.String())
}

// Block kinds for edge material that must not be merged into paragraphs.
const (
	KindPageHeader = "page_header"
	KindPageFooter = "page_footer"
)

// Block is a vertical group of lines (XY-Cut leaf).
type Block struct {
	Lines []Line
	X, Y  float64
	W, H  float64
	Kind  string // "", KindPageHeader, KindPageFooter
	Level int    // heading level from a layout model (0 = not a heading)
	Ruby  string // pinyin annotation for the block's first line (注音)
}

// Text joins the block's lines into a paragraph-ish string.
func (b Block) Text() string {
	parts := make([]string, 0, len(b.Lines))
	for _, l := range b.Lines {
		parts = append(parts, l.Text())
	}
	return strings.Join(parts, "\n")
}

// Page is the laid-out page.
type Page struct {
	Width, Height float64
	Blocks        []Block
	Tables        []Table
	// Rows are the unsplit visual lines (fragments on one baseline kept
	// together). Borderless table detection needs them: splitting a table row
	// into per-cell lines destroys the row structure.
	Rows []Line
	// ModelTitles is set when a layout model supplied title labels. The
	// size/bold heuristics are then switched off: measured MHS 0.417 → 0.517
	// with model labels, but the heuristics add false positives on top.
	ModelTitles bool
}

// Build lays out one page.
func Build(glyphs []content.Glyph, tables []Table, width, height float64) *Page {
	rows := buildRows(glyphs)
	var blocks []Block
	if lg, rg, sg, ok := splitByGutter(glyphs); ok && os.Getenv("MEGREZ_GUTTER") == "1" {
		if os.Getenv("MEGREZ_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "gutter: left=%d right=%d span=%d\n", len(lg), len(rg), len(sg))
		}
		blocks = append(blocks, xyCut(buildLines(sg), 0)...)
		blocks = append(blocks, xyCut(buildLines(lg), 0)...)
		blocks = append(blocks, xyCut(buildLines(rg), 0)...)
	} else {
		blocks = orderLines(buildLines(glyphs))
	}
	sortBlocks(blocks)
	p := &Page{Width: width, Height: height, Blocks: blocks, Tables: tables, Rows: rows}
	return p
}

// buildRows groups glyphs into unsplit visual lines (fragments kept on the
// same baseline, no gutter splitting).
func buildRows(gs []content.Glyph) []Line { return buildLinesMode(gs, false) }

func buildLines(gs []content.Glyph) []Line { return buildLinesMode(gs, true) }

func buildLinesMode(gs []content.Glyph, split bool) []Line {
	type item struct {
		x, y, w, size float64
		s             string
		bold          bool
		seq           int // position in the content stream
	}
	items := make([]item, 0, len(gs))
	for _, g := range gs {
		if g.Invisible || g.S == "" {
			continue
		}
		items = append(items, item{x: g.X, y: g.Y, w: g.W, size: g.Size, s: g.S, bold: g.Bold, seq: len(items)})
	}
	if len(items) == 0 {
		return nil
	}
	// cluster by baseline, tolerance relative to the font size
	sort.Slice(items, func(i, j int) bool {
		if math.Abs(items[i].y-items[j].y) > 0.01 {
			return items[i].y > items[j].y // PDF y grows upward
		}
		return items[i].x < items[j].x
	})
	var lines []Line
	var cur []item
	flush := func() {
		if len(cur) == 0 {
			return
		}
		sort.SliceStable(cur, func(i, j int) bool {
			if cur[i].x != cur[j].x {
				return cur[i].x < cur[j].x
			}
			return cur[i].seq < cur[j].seq
		})
		// Chinese opening quotes and brackets hang into the preceding character:
		// "：" is drawn before "“" but sits to its right, so a plain x-sort
		// produces 说“：. Where two neighbours are within one glyph width and the
		// stream order disagrees, the stream wins.
		for k := 0; k+1 < len(cur); k++ {
			a, b := cur[k], cur[k+1]
			tol := 0.7 * math.Max(a.size, b.size)
			if a.seq > b.seq && b.x-a.x < tol && b.x-a.x > -tol {
				cur[k], cur[k+1] = b, a
				if k > 0 {
					k -= 2
				}
			}
		}
		l := Line{}
		var frag Frag
		var sizes []float64
		lastRight := math.Inf(-1)
		started := false
		lastGlyph := ""
		for _, it := range cur {
			sz := it.size
			if sz <= 0.5 {
				sz = 1
			}
			sizes = append(sizes, sz)
			gap := it.x - lastRight
			// new fragment on a word space (Latin) or a wide CJK gap
			if started && splitFragment(lastGlyph, it.s, gap, sz) {
				l.Frags = append(l.Frags, frag)
				frag = Frag{Gap: gap}
			}
			if frag.Text == "" {
				frag.X, frag.Y, frag.Size = it.x, it.y, sz
				frag.Bold = it.bold
			}
			frag.Text += it.s
			frag.W = it.x + it.w - frag.X
			frag.H = math.Max(frag.H, sz)
			lastRight = it.x + it.w
			lastGlyph = it.s
			started = true
		}
		if frag.Text != "" {
			l.Frags = append(l.Frags, frag)
		}
		if len(l.Frags) == 0 {
			cur = nil
			return
		}
		l.X = l.Frags[0].X
		l.Y = l.Frags[0].Y
		right, top := l.Frags[0].X+l.Frags[0].W, l.Frags[0].Y+l.Frags[0].H
		for _, f := range l.Frags[1:] {
			right = math.Max(right, f.X+f.W)
			top = math.Max(top, f.Y+f.H)
		}
		l.W = right - l.X
		l.H = top - l.Y
		l.Size = median(sizes)
		if split {
			lines = append(lines, splitWideGaps(l)...)
		} else {
			lines = append(lines, l)
		}
		cur = nil
	}
	for _, it := range items {
		tol := math.Min(math.Max(it.size*0.3, 1.5), 7.0)
		if len(cur) > 0 && math.Abs(cur[0].y-it.y) > tol {
			flush()
		}
		cur = append(cur, it)
	}
	flush()
	if split && os.Getenv("MEGREZ_REJOIN") == "1" {
		lines = rejoinMarkers(lines)
	}
	return lines
}

// rejoinMarkers puts a bare section marker ("B", "2") back together with the
// heading text that follows it on the same baseline.
func rejoinMarkers(lines []Line) []Line {
	var out []Line
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if i+1 < len(lines) {
			n := lines[i+1]
			t := strings.TrimSpace(l.Text())
			if isBareMarker(t) && len(l.Frags) == 1 &&
				math.Abs(l.Y-n.Y) < 2 && math.Abs(l.Size-n.Size) < 1.5 {
				merged := l
				merged.Frags = append(append([]Frag{}, l.Frags...), n.Frags...)
				merged.W = n.X + n.W - merged.X
				out = append(out, merged)
				i++
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

func isBareMarker(s string) bool {
	if s == "" || len(s) > 4 {
		return false
	}
	hasDigit, hasUpper := false, false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r == '.':
		default:
			return false
		}
	}
	return hasDigit || hasUpper
}

// splitWideGaps breaks a visual line at gaps wide enough to be a column gutter
// or a table cell boundary, so layout never treats two columns as one line.
func splitWideGaps(l Line) []Line {
	if len(l.Frags) < 2 {
		return []Line{l}
	}
	var out []Line
	start := 0
	for i := 1; i < len(l.Frags); i++ {
		if l.Frags[i].Gap > math.Max(1.0*l.Size, 9) {
			out = append(out, makeLine(l.Frags[start:i]))
			start = i
		}
	}
	out = append(out, makeLine(l.Frags[start:]))
	// drop empty results
	res := out[:0]
	for _, ln := range out {
		if strings.TrimSpace(ln.Text()) != "" {
			res = append(res, ln)
		}
	}
	return res
}

func makeLine(frags []Frag) Line {
	l := Line{Frags: frags}
	l.X = frags[0].X
	l.Y = frags[0].Y
	right, top := frags[0].X+frags[0].W, frags[0].Y+frags[0].H
	sizes := make([]float64, 0, len(frags))
	for _, f := range frags {
		right = math.Max(right, f.X+f.W)
		top = math.Max(top, f.Y+f.H)
		sizes = append(sizes, f.Size)
	}
	l.W = right - l.X
	l.H = top - l.Y
	l.Size = median(sizes)
	allBold := true
	for _, f := range frags {
		if !f.Bold {
			allBold = false
			break
		}
	}
	l.Bold = allBold
	return l
}

// splitFragment reports whether a gap starts a new fragment (i.e. a word boundary).
func splitFragment(prev, next string, gap, size float64) bool {
	if size <= 0.5 {
		size = 10
	}
	if isCJKEdge(prev, next) {
		return gap > size*1.0
	}
	return gap > size*0.18
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	return c[len(c)/2]
}

// xyCut recursively splits lines by the widest whitespace gutter (vertical cut)
// or the widest horizontal gap (horizontal cut).
func xyCut(lines []Line, depth int) []Block {
	if len(lines) == 0 {
		return nil
	}
	if depth > 12 || len(lines) <= 1 {
		return []Block{makeBlock(lines)}
	}
	// vertical cut: find a gap in x-intervals that splits the lines into >=2 groups
	if groups, ok := splitVertical(lines); ok {
		var out []Block
		for _, g := range groups {
			out = append(out, xyCut(g, depth+1)...)
		}
		return out
	}
	// horizontal cut: gap in y between consecutive line bands
	if groups, ok := splitHorizontal(lines); ok {
		var out []Block
		for _, g := range groups {
			out = append(out, xyCut(g, depth+1)...)
		}
		return out
	}
	return []Block{makeBlock(lines)}
}

func makeBlock(lines []Line) Block {
	b := Block{Lines: append([]Line(nil), lines...)}
	b.X, b.Y = lines[0].X, lines[0].Y
	right, bottom := lines[0].X+lines[0].W, lines[0].Y-lines[0].H
	for _, l := range lines[1:] {
		b.X = math.Min(b.X, l.X)
		b.Y = math.Max(b.Y, l.Y)
		right = math.Max(right, l.X+l.W)
		bottom = math.Min(bottom, l.Y-l.H)
	}
	b.W = right - b.X
	b.H = b.Y - bottom
	for _, l := range lines {
		if l.Ruby != "" {
			b.Ruby = l.Ruby
			break
		}
	}
	return b
}

// splitVertical finds a gutter that divides the lines into two independent columns.
func splitVertical(lines []Line) ([][]Line, bool) {
	if len(lines) < 3 {
		return nil, false
	}
	// candidate gaps: between right edge of one line and left edge of another
	type edge struct{ x float64; open bool }
	var ev []edge
	for _, l := range lines {
		ev = append(ev, edge{l.X, true}, edge{l.X + l.W, false})
	}
	sort.Slice(ev, func(i, j int) bool { return ev[i].x < ev[j].x })
	open := 0
	bestGap, bestX := 0.0, 0.0
	for i := 0; i < len(ev)-1; i++ {
		if ev[i].open {
			open++
		} else {
			open--
		}
		if open == 0 {
			gap := ev[i+1].x - ev[i].x
			if gap > bestGap {
				bestGap, bestX = gap, (ev[i].x+ev[i+1].x)/2
			}
		}
	}
	minGap := 18.0
	for _, l := range lines {
		minGap = math.Max(minGap, l.Size*2.2)
	}
	if bestGap < minGap {
		return nil, false
	}
	var left, right []Line
	for _, l := range lines {
		mid := l.X + l.W/2
		if mid < bestX {
			left = append(left, l)
		} else {
			right = append(right, l)
		}
	}
	if len(left) == 0 || len(right) == 0 {
		return nil, false
	}
	// a real column split needs at least two lines on the narrow side
	if len(left) == 1 && len(right) == 1 {
		return nil, false
	}
	return [][]Line{left, right}, true
}

// splitHorizontal splits where consecutive baselines are far apart (> 1.9 line heights).
func splitHorizontal(lines []Line) ([][]Line, bool) {
	if len(lines) < 3 {
		return nil, false
	}
	sorted := append([]Line(nil), lines...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Y > sorted[j].Y })
	var groups [][]Line
	cur := []Line{sorted[0]}
	split := false
	for i := 1; i < len(sorted); i++ {
		prev, next := sorted[i-1], sorted[i]
		gap := prev.Y - next.Y
		limit := math.Max(prev.Size, next.Size) * 2.6
		if gap > limit && gap > 10 {
			groups = append(groups, cur)
			cur = nil
			split = true
		}
		cur = append(cur, next)
	}
	groups = append(groups, cur)
	if !split {
		return nil, false
	}
	return groups, true
}

func sortBlocks(bs []Block) {
	sort.SliceStable(bs, func(i, j int) bool {
		// top to bottom first, with tolerance so side-by-side blocks stay ordered left→right
		if math.Abs(bs[i].Y-bs[j].Y) > 4 {
			return bs[i].Y > bs[j].Y
		}
		return bs[i].X < bs[j].X
	})
}

// needsSpaceBetween decides whether two adjacent fragments were separated by a
// word space. Latin word spaces are ~0.25em; CJK text needs no space at all.
func needsSpaceBetween(prev, next Frag, size float64) bool {
	if isCJKEdge(prev.Text, next.Text) {
		return false
	}
	if size <= 0 {
		size = next.Size
	}
	em := size
	if em <= 0.5 {
		em = 10
	}
	gap := next.Gap
	// glyph widths can be missing; a gap below 0.18em is never a word space
	if gap < 0.18*em {
		return false
	}
	return true
}

// isCJKEdge reports whether two adjacent fragments are both CJK (no space needed).
func isCJKEdge(a, b string) bool {
	ra := lastRune(a)
	rb := firstRune(b)
	return isCJK(ra) || isCJK(rb)
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || (r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

func lastRune(s string) rune {
	var last rune
	for _, r := range s {
		last = r
	}
	return last
}

// Box is an OCR line with geometry.
type Box struct {
	X, Y, W, H float64
	Text       string
	Conf       float64
}

// BuildFromBoxes lays out pages whose text came from OCR (no glyph-level data).
func BuildFromBoxes(boxes []Box, width, height float64) *Page {
	lines := make([]Line, 0, len(boxes))
	for _, b := range boxes {
		txt := strings.TrimSpace(b.Text)
		if txt == "" {
			continue
		}
		conf := b.Conf
		if conf < 0 {
			conf = 0
		}
		f := Frag{X: b.X, Y: b.Y, W: b.W, H: b.H, Text: txt, Size: b.H, Conf: conf}
		lines = append(lines, Line{X: b.X, Y: b.Y, W: b.W, H: b.H, Frags: []Frag{f}, Size: b.H, Conf: conf})
	}
	blocks := xyCut(lines, 0)
	sortBlocks(blocks)
	return &Page{Width: width, Height: height, Blocks: blocks}
}

