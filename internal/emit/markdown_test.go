package emit

import "testing"

func TestParagraphJoinsWrappedLines(t *testing.T) {
	got := paragraph("申请人系某村村民，\n住湖北省某市。")
	if got != "申请人系某村村民，住湖北省某市。" {
		t.Fatalf("wrapped CJK lines should join without spaces, got %q", got)
	}
	got = paragraph("hello\nworld")
	if got != "hello world" {
		t.Fatalf("latin lines should join with a space, got %q", got)
	}
}

func TestRenderTable(t *testing.T) {
	tb := Table{Rows: 2, Cols: 2, Cells: []Cell{
		{Row: 0, Col: 0, Text: "项目"}, {Row: 0, Col: 1, Text: "金额"},
		{Row: 1, Col: 0, Text: "合计"}, {Row: 1, Col: 1, Text: "133028"},
	}}
	got := renderTable(tb)
	want := "| 项目 | 金额 |\n|---|---|\n| 合计 | 133028 |\n"
	if got != want {
		t.Fatalf("md table:\n%q\nwant:\n%q", got, want)
	}
}

func TestIsSectionMarker(t *testing.T) {
	for _, s := range []string{"一、申请事项", "第二章 总则", "第5条 定义", "（一）事实与理由"} {
		if !isSectionMarker(s) {
			t.Fatalf("%q should be a section marker", s)
		}
	}
	for _, s := range []string{"申请人系某村村民", "12345", "（此处为空白）"} {
		if isSectionMarker(s) {
			t.Fatalf("%q should not be a section marker", s)
		}
	}
}
