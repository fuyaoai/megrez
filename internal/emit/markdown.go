package emit

import (
	"os"
	"strings"
)

// Markdown renders the whole document.
func Markdown(pages []Page) string { return MarkdownWithAnchors(pages, false) }

// MarkdownWithAnchors renders the document, optionally prefixing every page with
// an HTML comment anchor (`<!-- page 3 -->`). Consumers that cite a passage need
// to know which page it came from, and page-level evaluation needs the same
// boundary. An HTML comment is invisible in every markdown renderer.
func MarkdownWithAnchors(pages []Page, anchors bool) string {
	var out strings.Builder
	for _, p := range pages {
		md := strings.TrimSpace(pageMarkdown(p))
		if md == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		if anchors {
			out.WriteString("<!-- page ")
			out.WriteString(itoa(p.Number))
			out.WriteString(" -->\n\n")
		}
		out.WriteString(md)
	}
	return out.String()
}

func pageMarkdown(p Page) string {
	type item struct {
		y    float64
		text string
	}
	var items []item
	// keep the reading order produced by layout; tables are merged in by position
	ti := 0
	_ = ti
	flushTablesBefore := func(top float64) {
		for ti < len(p.Tables) {
			t := p.Tables[ti]
			tTop := t.BBox[1] + t.BBox[3]
			if tTop >= top && ti < len(p.Tables) {
				if md := renderTable(t); md != "" {
					items = append(items, item{tTop, md})
				}
				ti++
				continue
			}
			break
		}
	}
	for _, b := range p.Blocks {
		if os.Getenv("MEGREZ_KEEP_TEXT") == "" && insideTable(b.BBox, p.Tables) {
			continue
		}
		txt := strings.TrimSpace(b.Text)
		if txt == "" {
			continue
		}
		flushTablesBefore(b.BBox[1] + b.BBox[3])
		switch b.Type {
		case TypeHeading:
			if b.Level < 1 {
				b.Level = 1
			}
			if b.Level > 6 {
				b.Level = 6
			}
			// a heading is one line: "A\nContributions" must render as one
			items = append(items, item{b.BBox[1] + b.BBox[3], strings.Repeat("#", b.Level) + " " + oneLine(txt)})
		case TypeList:
			items = append(items, item{b.BBox[1] + b.BBox[3], listMarkdown(txt)})
		default:
			items = append(items, item{b.BBox[1] + b.BBox[3], paragraph(txt)})
		}
	}
	for ; ti < len(p.Tables); ti++ {
		if md := renderTable(p.Tables[ti]); md != "" {
			items = append(items, item{p.Tables[ti].BBox[1] + p.Tables[ti].BBox[3], md})
		}
	}
	var b strings.Builder
	for i, it := range items {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(it.text)
	}
	return b.String()
}

func insideTable(bb [4]float64, tables []Table) bool {
	for _, t := range tables {
		if overlapRatio(bb, t.BBox) > 0.55 {
			return true
		}
	}
	return false
}

func overlapRatio(a, b [4]float64) float64 {
	ax1, ay1, ax2, ay2 := a[0], a[1], a[0]+a[2], a[1]+a[3]
	bx1, by1, bx2, by2 := b[0], b[1], b[0]+b[2], b[1]+b[3]
	x1, y1 := maxf(ax1, bx1), maxf(ay1, by1)
	x2, y2 := minf(ax2, bx2), minf(ay2, by2)
	if x2 <= x1 || y2 <= y1 {
		return 0
	}
	inter := (x2 - x1) * (y2 - y1)
	area := (ax2 - ax1) * (ay2 - ay1)
	if area <= 0 {
		return 0
	}
	return inter / area
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// paragraph turns hard-wrapped lines into a single paragraph.
func paragraph(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) == 1 {
		return strings.TrimSpace(lines[0])
	}
	var b strings.Builder
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if b.Len() > 0 {
			cur := b.String()
			// de-hyphenate hard-wrapped words: "intercul-" + "turation"
			if strings.HasSuffix(cur, "-") && startsLower(l) {
				s := strings.TrimSuffix(cur, "-")
				b.Reset()
				b.WriteString(s)
			} else if needsSpace(cur, l) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(l)
	}
	return b.String()
}

func listMarkdown(s string) string {
	// a list item is one paragraph: its hard-wrapped continuation lines are
	// joined, and only the leading marker is converted to a dash
	joined := paragraph(s)
	if joined == "" {
		return ""
	}
	return "- " + stripBullet(joined)
}

func stripBullet(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	switch r[0] {
	case '•', '·', '●', '○', '▪', '■', '□', '–', '—', '-', '*':
		return strings.TrimSpace(string(r[1:]))
	}
	if len(r) >= 3 && r[1] == '.' && r[0] >= '0' && r[0] <= '9' {
		return strings.TrimSpace(string(r[2:]))
	}
	return s
}

func startsLower(s string) bool {
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 0x00E0 && r <= 0x00FF {
			return true
		}
		return false
	}
	return false
}

func needsSpace(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	pr := []rune(prev)[len([]rune(prev))-1]
	nr := []rune(next)[0]
	if isCJKr(pr) || isCJKr(nr) {
		return false
	}
	if strings.ContainsRune("，。、；：！？）】》”’%,.;:!?)]}", nr) {
		return false
	}
	return true
}

func isCJKr(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}

func renderTable(t Table) string {
	if t.HTML != "" {
		return t.HTML + "\n\n"
	}
	if os.Getenv("MEGREZ_FLATTEN") == "1" {
		var b strings.Builder
		grid := map[[2]int]string{}
		for _, c := range t.Cells {
			if c.Text != "" {
				grid[[2]int{c.Row, c.Col}] = c.Text
			}
		}
		for r := 0; r < t.Rows; r++ {
			var cells []string
			for c := 0; c < t.Cols; c++ {
				if v := grid[[2]int{r, c}]; v != "" {
					cells = append(cells, v)
				}
			}
			if len(cells) > 0 {
				b.WriteString(strings.Join(cells, " "))
				b.WriteString("\n\n")
			}
		}
		return b.String()
	}
	if t.Rows < 1 || t.Cols < 1 {
		return ""
	}
	anchor := make(map[[2]int]*Cell, len(t.Cells))
	for i := range t.Cells {
		c := &t.Cells[i]
		anchor[[2]int{c.Row, c.Col}] = c
	}
	var b strings.Builder
	for r := 0; r < t.Rows; r++ {
		b.WriteString("|")
		for c := 0; c < t.Cols; c++ {
			txt := ""
			if a, ok := anchor[[2]int{r, c}]; ok {
				txt = strings.ReplaceAll(strings.ReplaceAll(a.Text, "|", "\\|"), "\n", " ")
			}
			b.WriteString(" ")
			b.WriteString(strings.TrimSpace(txt))
			b.WriteString(" |")
		}
		b.WriteString("\n")
		if r == 0 {
			b.WriteString("|")
			for c := 0; c < t.Cols; c++ {
				b.WriteString("---|")
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
