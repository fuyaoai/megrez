// Package emit assembles the evidence JSON and the markdown rendering.
package emit

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/fuyaoai/megrez/internal/layout"
)

// Block types.
const (
	TypeHeading   = "heading"
	TypeParagraph = "paragraph"
	TypeList      = "list"
	TypeTable     = "table"
	TypeHeader    = "page_header"
	TypeFooter    = "page_footer"
	TypeFigure    = "figure"
)

// Block is one emitted content unit.
type Block struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	BBox       [4]float64 `json:"bbox"` // x, y (top-left, pt, origin bottom-left page space), w, h
	Text       string     `json:"text,omitempty"`
	Level      int        `json:"level,omitempty"`
	Confidence float64    `json:"confidence"`
	Engine     string     `json:"engine"`
	Lines      int        `json:"lines,omitempty"`
}

// Page is the emitted page.
type Page struct {
	Number  int       `json:"page"`
	Width   float64   `json:"width"`
	Height  float64   `json:"height"`
	Rotate  int       `json:"rotate"`
	Route   Route     `json:"route"`
	Blocks  []Block   `json:"blocks"`
	Tables  []Table   `json:"tables,omitempty"`
	Signals Signals   `json:"signals"`
	Suspect []Suspect `json:"suspects,omitempty"`
}

// Route records the routing decision for a page.
type Route struct {
	Decision   string   `json:"decision"` // extract | ocr_system | enhance
	Confidence float64  `json:"confidence"`
	Reasons    []string `json:"reasons"`
	Engine     string   `json:"engine"`
	// Escalations records every time a page was handed to a more expensive
	// layer, why, and what it cost. A product that shows a progress bar needs to
	// explain why one page took four seconds and its neighbour took nine
	// milliseconds.
	Escalations []Escalation `json:"escalations,omitempty"`
}

// Escalation is one hop up the ladder.
type Escalation struct {
	Layer    string `json:"layer"`             // L1 | L2 | L3
	Backend  string `json:"backend,omitempty"` // which model / engine served it
	Regions  int    `json:"regions,omitempty"` // how many regions were re-read
	Resolved int    `json:"resolved,omitempty"`
	CostMS   int64  `json:"cost_ms,omitempty"`
}

// Signals are the raw page measurements used for routing and verification.
type Signals struct {
	Chars        int     `json:"chars"`
	Invisible    int     `json:"invisible_chars"`
	Unmapped     int     `json:"unmapped"`
	TextOps      int     `json:"text_ops"`
	ImageOps     int     `json:"image_ops"`
	PathOps      int     `json:"path_ops"`
	Glyphs       int     `json:"glyphs"`
	CharDensity  float64 `json:"chars_per_pt2"`
	GarbageRatio float64 `json:"garbage_ratio"`
	InvisiblePct float64 `json:"invisible_pct"`
}

// Suspect is a structured finding: what looks wrong, how sure we are, where it
// is, and which layer could fix it. The routing decides what to do from this —
// a bare string would force every consumer to re-parse prose.
type Suspect struct {
	// Kind is a stable identifier so a product can filter or style by type.
	// missing_text | unmapped_glyphs | garbage | embedded_ocr_layer |
	// table_quality | reading_order | duplicate | vertical_text |
	// low_confidence | inconsistent | empty_page
	Kind       string     `json:"kind"`
	Severity   float64    `json:"severity"` // 0..1, how likely this is a real defect
	BBox       [4]float64 `json:"bbox,omitempty"`
	Reason     string     `json:"reason"`
	Detail     string     `json:"detail"`
	Suggestion string     `json:"suggestion"` // reocr | enhance | review | agent
	// Fixable names the cheapest layer that could resolve this:
	// L1 system OCR, L2 OCR model, L3 agent/vision LLM, none = not recoverable.
	Fixable    string `json:"fixable"`
	Unresolved bool   `json:"unresolved,omitempty"`
}

// Table is the emitted table.
type Table struct {
	HTML  string     `json:"html,omitempty"` // set when a table model produced the markup
	BBox  [4]float64 `json:"bbox"`
	Rows  int        `json:"rows"`
	Cols  int        `json:"cols"`
	Score float64    `json:"score"`
	Cells []Cell     `json:"cells"`
}

// Cell is one table cell.
type Cell struct {
	Row, Col   int        `json:"-"`
	RowSpan    int        `json:"row_span"`
	ColSpan    int        `json:"col_span"`
	BBox       [4]float64 `json:"bbox"`
	Text       string     `json:"text"`
}

// FromLayout converts a laid-out page into emitted blocks and tables.
// mergeHeadings joins consecutive heading blocks of the same level that sit on
// adjacent lines. A Chinese title often wraps onto a second line, and each line
// arrives as its own block ("# 关于…包庇纵" / "# 容、致使…"); emitting two
// headings invents structure the document does not have.
func mergeHeadings(blocks []Block, pageWidth float64) []Block {
	if len(blocks) < 2 {
		return blocks
	}
	out := make([]Block, 0, len(blocks))
	for _, b := range blocks {
		if n := len(out); n > 0 {
			prev := &out[n-1]
			if prev.Type == TypeHeading && b.Type == TypeHeading && prev.Level == b.Level {
				gap := prev.BBox[1] - (b.BBox[1] + b.BBox[3])
				// same column, next line, no paragraph gap. Titles in Chinese
				// documents are often set with 1.5 line spacing, so allow a
				// generous gap; a paragraph break would be much larger.
				sameCol := math.Abs(prev.BBox[0]-b.BBox[0]) < 40
				// A wrapped title fills its line; a table-of-contents entry is a
				// short line followed by another short line, and merging those
				// invents "第一节第二节".
				longLine := prev.BBox[2] > 0.45*pageWidth
				if sameCol && longLine && gap > -2 && gap < math.Max(prev.BBox[3], b.BBox[3])*1.2+6 {
					prev.Text = joinWrapped(prev.Text, b.Text)
					prev.Lines += b.Lines
					prev.BBox[3] = b.BBox[1] + b.BBox[3] - prev.BBox[1]
					continue
				}
			}
		}
		out = append(out, b)
	}
	return out
}

// joinWrapped concatenates two lines of one wrapped run without inserting a
// space: Chinese does not use one, and a Latin word broken at the hyphen keeps
// its hyphen.
func joinWrapped(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	la, lb := a[len(a)-1], b[0]
	if la < 0x80 && lb < 0x80 && la != '-' {
		return a + " " + b
	}
	return a + b
}

func FromLayout(p *layout.Page, pageNo int, engine string) ([]Block, []Table) {
	// blocks is always a non-nil slice: consumers index it without a nil check,
	// and `null` vs `[]` in JSON is a schema lie about "no blocks on this page".
	blocks := make([]Block, 0, len(p.Blocks))
	idx := 0
	for _, b := range p.Blocks {
		groups := splitParagraphs(b)
		if p.ModelTitles {
			// the layout model already told us where paragraphs start; keep each
			// block as one unit so a title that was split out stays its own block
			groups = []layout.Block{b}
		}
		for _, grp := range groups {
			txt := strings.TrimSpace(grp.Text())
			if txt == "" {
				continue
			}
			if py := grp.Ruby; py != "" {
				txt = txt + "（" + py + "）"
			}
			conf := groupConfidence(grp, engine)
			// Uncertainty belongs in the evidence, not in the prose. An agent
			// reading the markdown cannot act on "⟪?…?⟫(置信度 0.30)" — it just
			// sees noise 4600 times. The confidence is already on the block, so
			// the marker is only for a human reading with --mark-uncertain.
			_ = conf
			level := 0
			switch {
			case grp.Level > 0:
				level = grp.Level
			case p.ModelTitles:
				// the layout model already labelled every title on this page
			case grp.Kind == "":
				level = headingLevel(grp, p)
			}
			if engine == "system-ocr" && level > 0 {
				// OCR text has no font weight/size we can trust: only explicit
				// section numbering counts as a heading, otherwise the model
				// flags ledger lines and totals as headings.
				t := strings.TrimSpace(grp.Text())
				if numberedLevel(t) == 0 && !isSectionMarker(t) && !isAllCapsHeading(t) {
					level = 0
				}
			}
			typ := classify(grp)
			if grp.Kind == layout.KindPageHeader {
				typ = TypeHeader
			} else if grp.Kind == layout.KindPageFooter {
				typ = TypeFooter
			}
			if level > 0 {
				typ = TypeHeading
			}
			blocks = append(blocks, Block{
				ID:         blockID(pageNo, idx),
				Type:       typ,
				BBox:       [4]float64{grp.X, grp.Y - grp.H, grp.W, grp.H},
				Text:       txt,
				Level:      level,
				Confidence: conf,
				Engine:     engine,
				Lines:      len(grp.Lines),
			})
			idx++
		}
	}
	blocks = mergeHeadings(blocks, p.Width)

	var tables []Table
	for i := range p.Tables {
		t := &p.Tables[i]
		// A rule-extracted table that scores badly is worse than no table: on
		// financial statements it splits numbers mid-digit ("92,918,9"). Keep
		// the content as plain text instead of publishing a corrupted table.
		if q := layout.TableQuality(t); q < 0.55 {
			// The lines that make up this table are still in blocks, so skipping
			// the table keeps the text intact (as paragraphs) without a second copy.
			continue
		}
		tt := Table{
			BBox:  [4]float64{t.X, t.Y, t.W, t.H},
			Rows:  t.Rows,
			Cols:  t.Cols,
			Score: t.Score,
		}
		for _, c := range t.Cells {
			tt.Cells = append(tt.Cells, Cell{
				Row: c.Row, Col: c.Col, RowSpan: c.RowSpan, ColSpan: c.ColSpan,
				BBox: [4]float64{c.X, c.Y, c.W, c.H},
				Text: strings.TrimSpace(c.Text),
			})
		}
		tables = append(tables, tt)
	}
	return blocks, tables
}

// tableAsText renders a low-confidence table as one paragraph per row, so no
// text is lost when the table markup is withheld.
func tableAsText(t *layout.Table, pageNo, idx int) Block {
	rows := make([]string, 0, t.Rows)
	for r := 0; r < t.Rows; r++ {
		var cells []string
		for c := 0; c < t.Cols; c++ {
			if txt := strings.TrimSpace(t.CellAt(r, c)); txt != "" {
				cells = append(cells, txt)
			}
		}
		if len(cells) > 0 {
			rows = append(rows, strings.Join(cells, " "))
		}
	}
	return Block{
		ID:     blockID(pageNo, idx),
		Type:   TypeParagraph,
		BBox:   [4]float64{t.X, t.Y, t.W, t.H},
		Text:   strings.Join(rows, "\n"),
		Engine: "rules-table-fallback",
		Lines:  t.Rows,
	}
}

// headingPattern matches Chinese section markers that always start a paragraph.
func isParaStart(line layout.Line, left, bodySize float64) bool {
	txt := strings.TrimSpace(line.Text())
	if txt == "" {
		return false
	}
	if line.X-left > bodySize*1.1 {
		return true // first-line indent
	}
	r := []rune(txt)
	if len(r) >= 2 {
		// 一、 二、（一） 1、 1. 第X条
		if unicode.Is(unicode.Han, r[0]) && r[1] == '、' {
			return true
		}
		if (r[0] == '(' || r[0] == '（') && len(r) >= 3 {
			return true
		}
		if r[0] == '第' {
			return true
		}
	}
	if isListStart(txt) {
		return true
	}
	return false
}

// splitParagraphs breaks a block into paragraphs using indentation and
// Chinese section markers; list continuations stay with their bullet.
func splitParagraphs(b layout.Block) []layout.Block {
	if len(b.Lines) == 0 {
		return nil
	}
	left := b.Lines[0].X
	for _, l := range b.Lines {
		if l.X < left {
			left = l.X
		}
	}
	body := medianSize(b.Lines)
	var groups []layout.Block
	cur := []layout.Line{b.Lines[0]}
	prevList := isListStart(strings.TrimSpace(b.Lines[0].Text()))
	for i := 1; i < len(b.Lines); i++ {
		l := b.Lines[i]
		start := isParaStart(l, left, body)
		if !start && i > 0 {
			pv := b.Lines[i-1]
			if pv.Size > 0 && l.Size > 0 {
				diff := pv.Size - l.Size
				if diff < 0 {
					diff = -diff
				}
				if diff > 0.15*math.Max(pv.Size, l.Size) {
					start = true
				}
			}
		}
		// a bullet line always starts a new paragraph unless the previous line is
		// an unfinished bullet (very short continuation)
		if start {
			groups = append(groups, blockFrom(cur))
			cur = nil
		}
		cur = append(cur, l)
		prevList = isListStart(strings.TrimSpace(l.Text()))
		_ = prevList
		if isSectionMarker(strings.TrimSpace(l.Text())) {
			groups = append(groups, blockFrom(cur))
			cur = nil
		}
	}
	if len(cur) > 0 {
		groups = append(groups, blockFrom(cur))
	}
	return groups
}

func blockFrom(lines []layout.Line) layout.Block {
	bb := layout.Block{Lines: lines}
	if len(lines) == 0 {
		return bb
	}
	// carry the pinyin annotation (注音) onto the paragraph it belongs to
	for _, l := range lines {
		if l.Ruby != "" {
			bb.Ruby = l.Ruby
			break
		}
	}
	bb.X = lines[0].X
	bb.Y = lines[0].Y
	right := lines[0].X + lines[0].W
	bottom := lines[0].Y - lines[0].H
	for _, l := range lines[1:] {
		if l.X < bb.X {
			bb.X = l.X
		}
		if l.Y > bb.Y {
			bb.Y = l.Y
		}
		if l.X+l.W > right {
			right = l.X + l.W
		}
		if l.Y-l.H < bottom {
			bottom = l.Y - l.H
		}
	}
	bb.W = right - bb.X
	bb.H = bb.Y - bottom
	return bb
}

func medianSize(lines []layout.Line) float64 {
	var v []float64
	for _, l := range lines {
		v = append(v, l.Size)
	}
	sort.Float64s(v)
	if len(v) == 0 {
		return 12
	}
	return v[len(v)/2]
}

func blockID(page, i int) string {
	return "p" + itoa(page) + "-b" + itoa(i)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func classify(b layout.Block) string {
	if len(b.Lines) == 0 {
		return TypeParagraph
	}
	first := strings.TrimSpace(b.Lines[0].Text())
	if isSectionMarker(first) && len([]rune(first)) <= 30 {
		return TypeHeading
	}
	if isListStart(first) {
		return TypeList
	}
	return TypeParagraph
}

// numberedLevel parses "1", "2.3", "4.1.2" prefixes into a heading level.
func numberedLevel(s string) int {
	i := 0
	dots := 0
	// "A", "B.1", "C.2.3" style appendix numbering
	if len(s) > 1 && s[0] >= 'A' && s[0] <= 'Z' && (s[1] == '.' || s[1] == ' ') {
		i = 1
		for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
			if s[i] == '.' {
				dots++
			}
			i++
		}
		if i < len(s) && s[i] == ' ' {
			return dots + 1
		}
		i = 0
		dots = 0
	}
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0
	}
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		if s[i] == '.' {
			dots++
		}
		i++
	}
	if i >= len(s) || s[i] != ' ' {
		return 0
	}
	rest := strings.TrimSpace(s[i:])
	if rest == "" || len([]rune(rest)) > 80 {
		return 0
	}
	return dots + 1
}

// isAllCapsHeading reports short ALL-CAPS lines (latin only).
func isAllCapsHeading(s string) bool {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) < 3 || len(runes) > 80 {
		return false
	}
	letters, upper := 0, 0
	for _, r := range runes {
		if r >= 'A' && r <= 'Z' {
			letters++
			upper++
		} else if r >= 'a' && r <= 'z' {
			letters++
		}
	}
	return letters >= 3 && float64(upper)/float64(letters) > 0.9
}

// isSectionMarker reports Chinese legal section headers (一、/第二章/第5条).
func isSectionMarker(s string) bool {
	r := []rune(s)
	if len(r) < 2 || len(r) > 40 {
		return false
	}
	if r[0] == '第' {
		for i := 1; i < len(r) && i < 12; i++ {
			if r[i] == '条' || r[i] == '章' || r[i] == '节' {
				return true
			}
		}
	}
	if unicode.Is(unicode.Han, r[0]) && r[1] == '、' {
		return true
	}
	if (r[0] == '（' || r[0] == '(') && len(r) >= 3 && (r[2] == '）' || r[2] == ')') {
		return true
	}
	return false
}

// sizeRanks maps a font size to a heading level for the page: the largest
// distinct size above body text becomes level 1, the next level 2, and so on.
func sizeRanks(p *layout.Page) map[float64]int {
	counts := map[float64]int{}
	for _, b := range p.Blocks {
		for _, l := range b.Lines {
			if l.Size > 0 {
				counts[round1(l.Size)] += len([]rune(l.Text()))
			}
		}
	}
	if len(counts) == 0 {
		return nil
	}
	// body size = size with the most characters
	body, best := 0.0, -1
	for sz, n := range counts {
		if n > best {
			body, best = sz, n
		}
	}
	var sizes []float64
	for sz := range counts {
		if sz > body*1.06 {
			sizes = append(sizes, sz)
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(sizes)))
	// keep at most 4 heading sizes, require each to occur at least twice
	var keep []float64
	for _, sz := range sizes {
		if counts[sz] >= 2 {
			keep = append(keep, sz)
		}
	}
	ranks := map[float64]int{}
	for i, sz := range keep {
		if i >= 4 {
			break
		}
		ranks[sz] = i + 1
	}
	return ranks
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// labelWithProse reports "标签：后面还有一长串正文" — bold labels in Chinese
// official documents.
func labelWithProse(r []rune) bool {
	for i, c := range r {
		if c == '：' || c == ':' {
			if i > 0 && i <= 12 && len(r)-i > 14 {
				return true
			}
			return false
		}
		if i > 12 {
			break
		}
	}
	return false
}

func headingLevel(b layout.Block, p *layout.Page) int {
	body := bodySize(p)
	if len(b.Lines) == 0 || body <= 0 {
		return 0
	}
	txt := strings.TrimSpace(b.Text())
	if b.Lines[0].Size <= body*1.05 && isSectionMarker(txt) {
		return 2
	}
	if len(b.Lines) > 2 || len([]rune(txt)) > 90 {
		return 0
	}
	// numbered section headings: "1 Introduction", "2.3.1 Details"
	if lvl := numberedLevel(txt); lvl > 0 && len(b.Lines) == 1 {
		return lvl
	}
	sz0 := b.Lines[0].Size
	strict := false
	if strict {
		// only strong evidence: clearly larger text, or bold + larger
		if len(b.Lines) == 1 && sz0 >= body*1.45 && len([]rune(txt)) <= 80 {
			return 1
		}
		if b.Lines[0].Bold && len(b.Lines) == 1 && sz0 >= body*1.12 && len([]rune(txt)) <= 70 {
			return 2
		}
		if isAllCapsHeading(txt) && len(b.Lines) == 1 && sz0 >= body*1.05 && len([]rune(txt)) <= 60 {
			return 2
		}
		return 0
	}
	// ALL CAPS short lines are headings in academic/legal layouts
	if isAllCapsHeading(txt) && len(b.Lines) == 1 {
		return 1
	}
	// bold, short, at least body size
	if b.Lines[0].Bold && len(b.Lines) == 1 && sz0 >= body*0.98 && len([]rune(txt)) <= 70 {
		// Chinese official documents bold the label of a field ("被举报人：张三，
		// 原…党委书记"). That is a body paragraph, not a heading: the bold run
		// ends at the colon and prose follows.
		if r := []rune(txt); labelWithProse(r) {
			return 0
		}
		return 2
	}
	// size-rank fallback: largest size on the page is level 1, next level 2 …
	if true {
		if lvl, ok := sizeRanks(p)[round1(sz0)]; ok && len([]rune(txt)) <= 90 {
			return lvl
		}
	}
	sz := b.Lines[0].Size
	ratio := sz / body
	switch {
	case ratio >= 2.0:
		return 1
	case ratio >= 1.55:
		return 2
	case ratio >= 1.25:
		return 3
	}
	return 0
}

func bodySize(p *layout.Page) float64 {
	// character-weighted median size: body text dominates by count
	type sz struct {
		size  float64
		chars int
	}
	var all []sz
	for _, b := range p.Blocks {
		for _, l := range b.Lines {
			n := 0
			for _, f := range l.Frags {
				n += len([]rune(f.Text))
			}
			all = append(all, sz{l.Size, n})
		}
	}
	if len(all) == 0 {
		return 0
	}
	sort.Slice(all, func(i, j int) bool { return all[i].size < all[j].size })
	total := 0
	for _, a := range all {
		total += a.chars
	}
	acc := 0
	for _, a := range all {
		acc += a.chars
		if acc >= total/2 {
			return a.size
		}
	}
	return all[len(all)-1].size
}

func isListStart(s string) bool {
	if s == "" {
		return false
	}
	r := []rune(s)
	switch r[0] {
	case '•', '·', '●', '○', '▪', '■', '□', '–', '—', '-', '*':
		return true
	}
	// 1. / 1、 / (1) / （1） / 一、/ ①
	if len(r) >= 3 {
		if r[0] >= '0' && r[0] <= '9' {
			for i := 1; i < len(r) && i < 3; i++ {
				if r[i] == '.' || r[i] == '、' || r[i] == ')' || r[i] == '）' {
					return true
				}
			}
		}
		if r[0] == '(' || r[0] == '（' {
			if r[2] == ')' || r[2] == '）' {
				return true
			}
		}
	}
	if len(r) >= 2 && r[1] == '、' && unicode.Is(unicode.Han, r[0]) {
		return true
	}
	return false
}

// groupConfidence averages OCR confidences in a group. Text-layer text is 0.95;
// OCR without a measured confidence (WinRT exposes none) is reported as 0.75,
// never as certainty.
func groupConfidence(b layout.Block, engine string) float64 {
	sum, n := 0.0, 0
	for _, l := range b.Lines {
		if l.Conf > 0 {
			sum += l.Conf
			n++
		}
	}
	if n == 0 {
		if engine == "system-ocr" {
			return 0.75
		}
		return 0.95
	}
	return sum / float64(n)
}

// pageBodySize returns the size with the most characters on the page.
func pageBodySize(p *layout.Page) float64 {
	counts := map[float64]int{}
	for _, b := range p.Blocks {
		for _, l := range b.Lines {
			counts[round1(l.Size)] += len([]rune(l.Text()))
		}
	}
	best, n := 0.0, -1
	for sz, c := range counts {
		if c > n {
			best, n = sz, c
		}
	}
	if best <= 0 {
		return 10
	}
	return best
}

// mergeSuperscripts folds standalone superscript numbers into the previous line.
func mergeSuperscripts(groups []layout.Block, body float64) []layout.Block {
	var out []layout.Block
	for _, g := range groups {
		txt := strings.TrimSpace(g.Text())
		if isSupMarker(txt) && len(g.Lines) == 1 && g.Lines[0].Size < body*0.82 && len(out) > 0 {
			prev := &out[len(out)-1]
			if len(prev.Lines) > 0 {
				last := &prev.Lines[len(prev.Lines)-1]
				if len(last.Frags) > 0 {
					last.Frags[len(last.Frags)-1].Text += txt
					last.W += g.Lines[0].W
					continue
				}
			}
		}
		out = append(out, g)
	}
	return out
}

func isSupMarker(s string) bool {
	if s == "" || len(s) > 2 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
