package officedoc

import "testing"

func TestHeadingLevelFromText(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"第一编　总　　则", 1},   // full-width space after 编
		{"第二章　自然人", 2},
		{"第三节 宣告失踪和宣告死亡", 3},
		{"一、总则", 3},
		{"（一）一般规定", 4},
		// a body sentence that happens to begin with a chapter number is not a
		// heading: it ends in punctuation and is long
		{"第三章规定了合同的订立、履行、变更和解除等各项内容。", 0},
		{"第一编　总　　则。", 0},
		{"这是一个普通段落。", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := headingLevelFromText(c.in); got != c.want {
			t.Errorf("headingLevelFromText(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// A document that already has styled headings must keep them: the file's own
// formatting is better evidence than a text convention.
func TestApplyTextHeadingsRespectsStyledDocument(t *testing.T) {
	d := &Document{Blocks: []Block{
		{Kind: "heading", Level: 2, Text: "已有标题"},
		{Kind: "paragraph", Text: "第一章　总则"},
	}}
	ApplyTextHeadings(d)
	if d.Blocks[1].Kind != "paragraph" {
		t.Fatalf("styled document was rewritten: %+v", d.Blocks[1])
	}
}

func TestApplyTextHeadingsUpgradesFlatDocument(t *testing.T) {
	d := &Document{Blocks: []Block{
		{Kind: "paragraph", Text: "第一编　总　　则"},
		{Kind: "paragraph", Text: "第一条　为了保护民事主体的合法权益……"},
	}}
	ApplyTextHeadings(d)
	if d.Blocks[0].Kind != "heading" || d.Blocks[0].Level != 1 {
		t.Fatalf("编 not upgraded: %+v", d.Blocks[0])
	}
	if d.Blocks[1].Kind != "paragraph" {
		t.Fatalf("条文 must stay a paragraph (there are thousands of them): %+v", d.Blocks[1])
	}
}
