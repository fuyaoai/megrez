package layout

import (
	"math"
	"regexp"
	"strings"
)

// SplitEdgeLines isolates lines that sit in the page's top/bottom margin into
// their own blocks, so running headers/footers never contaminate paragraphs.
func SplitEdgeLines(p *Page) {
	if p.Height <= 0 {
		return
	}
	band := math.Max(24, math.Min(72, p.Height*0.055))
	var out []Block
	for _, b := range p.Blocks {
		var head, body, foot []Line
		for _, l := range b.Lines {
			switch {
			case l.Y > p.Height-band:
				head = append(head, l)
			case l.Y < band:
				foot = append(foot, l)
			default:
				body = append(body, l)
			}
		}
		if len(head) > 0 {
			out = append(out, makeBlock(head))
			out[len(out)-1].Kind = KindPageHeader
		}
		if len(body) > 0 {
			out = append(out, makeBlock(body))
		}
		if len(foot) > 0 {
			out = append(out, makeBlock(foot))
			out[len(out)-1].Kind = KindPageFooter
		}
	}
	p.Blocks = out
}

var (
	pageNumRe  = regexp.MustCompile(`^\s*(?:[-–—]\s*)?(?:\d{1,4}|[ivxlcdmIVXLCDM]{1,6})(?:\s*[-–—])?\s*$`)
	pageWordRe = regexp.MustCompile(`(?i)^\s*(?:page|p\.|第)?\s*\d{1,4}\s*(?:/|of|页|共)\s*\d{0,4}\s*(?:页)?\s*$`)
)

func normRunning(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteByte('#')
			continue
		}
		if r == ' ' || r == '\t' || r == '\u00a0' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// MarkRunningHeaders flags repeated edge text (running titles) and page-number
// patterns across pages. Single-page documents only get the page-number rule.
func MarkRunningHeaders(pages []*Page) {
	counts := map[string]int{}
	kind := map[string]int{} // 1 header, 2 footer
	for _, p := range pages {
		seen := map[string]bool{}
		for _, b := range p.Blocks {
			if b.Kind == "" {
				continue
			}
			k := normRunning(strings.TrimSpace(b.Text()))
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			counts[k]++
			if b.Kind == KindPageHeader {
				kind[k] = 1
			} else {
				kind[k] = 2
			}
		}
	}
	threshold := len(pages) * 3 / 10
	if threshold < 3 {
		threshold = 3
	}
	for _, p := range pages {
		for i := range p.Blocks {
			b := &p.Blocks[i]
			if b.Kind == "" {
				continue
			}
			txt := strings.TrimSpace(b.Text())
			k := normRunning(txt)
			repeat := counts[k] >= threshold && len(pages) >= 3
			number := pageNumRe.MatchString(txt) || pageWordRe.MatchString(txt)
			if !repeat && !number {
				// edge text that is not repeated and not a page number: treat as body
				b.Kind = ""
			}
			_ = kind[k]
		}
	}
}
