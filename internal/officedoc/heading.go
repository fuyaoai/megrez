package officedoc

import (
	"regexp"
	"strings"
)

// Chinese official documents (公文) and statutes are almost never formatted with
// Word's heading styles: the document is one flat run of "Normal" paragraphs and
// the hierarchy lives in the text — 第一编 / 第二章 / 第三节. Reading only
// w:pStyle therefore returns a 2400-paragraph wall for 民法典.
//
// These patterns recover the structure from the text itself. They are
// deliberately conservative: every one of them requires the marker to be the
// first thing on the line and the line to be short, because a body sentence that
// merely mentions "第三章" must not become a heading.
var (
	rePlan = regexp.MustCompile(`^第[一二三四五六七八九十百千零〇0-9]+编`)
	reChap = regexp.MustCompile(`^第[一二三四五六七八九十百千零〇0-9]+章`)
	reSect = regexp.MustCompile(`^第[一二三四五六七八九十百千零〇0-9]+节`)
	reCnNum = regexp.MustCompile(`^[一二三四五六七八九十]+、`)
	reParen = regexp.MustCompile(`^（[一二三四五六七八九十]+）`)
)

// headingLevelFromText returns the heading level implied by the numbering
// convention, or 0 when the line is ordinary prose.
func headingLevelFromText(text string) int {
	t := strings.TrimSpace(text)
	if t == "" {
		return 0
	}
	n := len([]rune(t))
	// A heading line is a label, not a sentence. A body paragraph that merely
	// starts with 第三章 ends in punctuation; a heading almost never does.
	if strings.ContainsAny(t[n-1:], "。；，！？") {
		return 0
	}
	switch {
	case rePlan.MatchString(t) && n <= 40:
		return 1
	case reChap.MatchString(t) && n <= 40:
		return 2
	case reSect.MatchString(t) && n <= 40:
		return 3
	case reCnNum.MatchString(t) && n <= 30:
		return 3
	case reParen.MatchString(t) && n <= 30:
		return 4
	}
	return 0
}

// ApplyTextHeadings upgrades flat paragraphs to headings when the document
// carries no style information at all. It is a no-op for documents that already
// have styled headings: the file's own formatting wins over a guess.
func ApplyTextHeadings(d *Document) {
	styled := false
	for _, b := range d.Blocks {
		if b.Kind == "heading" {
			styled = true
			break
		}
	}
	if styled {
		return
	}
	for i := range d.Blocks {
		b := &d.Blocks[i]
		if b.Kind != "paragraph" {
			continue
		}
		if lvl := headingLevelFromText(b.Text); lvl > 0 {
			b.Kind = "heading"
			b.Level = lvl
		}
	}
}
