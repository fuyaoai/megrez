package officedoc

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The docx fixtures are built here, not stored on disk: a .docx is just a zip
// of XML, so a test can state the exact markup it is testing and stay readable
// about *why* each paragraph is there.

const wNS = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing">`

const testStyles = `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	// styleId "2" says nothing on its own; only styles.xml knows it is 标题 2.
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="Normal"/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="2"><w:name w:val="标题 2"/><w:basedOn w:val="1"/>` +
	`<w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/></w:style>` +
	`</w:styles>`

func p(text string) string { return `<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>` }

// tc builds a cell. span <= 1 means no gridSpan; merge is "", "restart" or
// "continue".
func tc(text string, span int, merge string) string {
	pr := ""
	if span > 1 {
		pr += `<w:gridSpan w:val="` + strconv.Itoa(span) + `"/>`
	}
	switch merge {
	case "restart":
		pr += `<w:vMerge w:val="restart"/>`
	case "continue":
		pr += `<w:vMerge/>`
	}
	if pr != "" {
		pr = `<w:tcPr>` + pr + `</w:tcPr>`
	}
	return `<w:tc>` + pr + p(text) + `</w:tc>`
}

func tr(cells string) string  { return `<w:tr>` + cells + `</w:tr>` }
func trH(cells string) string { return `<w:tr><w:trPr><w:tblHeader/></w:trPr>` + cells + `</w:tr>` }

// sampleDoc covers every structural feature the parser handles, in the exact
// interleaved order a real document uses (block elements are siblings, not
// nested, so the table must not drift to the end).
func sampleDoc() string {
	body := strings.Join([]string{
		// 1. heading by styleId that already encodes the level
		`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>第一章 总则</w:t></w:r></w:p>`,
		// 2. plain paragraph
		p("这是正文第一段。"),
		// 3. list item: w:numPr is the only evidence needed
		`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="5"/></w:numPr></w:pPr>` +
			`<w:r><w:t>列表项一</w:t></w:r></w:p>`,
		// 4. table with a horizontal merge (gridSpan) and a vertical one (vMerge)
		`<w:tbl>` +
			trH(tc("合并表头", 2, "restart")+tc("数值", 1, "")) +
			tr(tc("", 2, "continue")+tc("90", 1, "")) +
			tr(tc("甲", 1, "")+tc("乙", 1, "")+tc("丙", 1, "")) +
			`</w:tbl>`,
		// 5. heading whose level only styles.xml can resolve
		`<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr><w:r><w:t>样式兜底标题</w:t></w:r></w:p>`,
		// 6. heading by English style name
		`<w:p><w:pPr><w:pStyle w:val="Heading3"/></w:pPr><w:r><w:t>小节</w:t></w:r></w:p>`,
		// 7. tab and line break inside one paragraph
		`<w:p><w:r><w:t>甲</w:t><w:tab/><w:t>乙</w:t><w:br/><w:t>丙</w:t></w:r></w:p>`,
		// 8. drawing: the paragraph is empty apart from the image
		`<w:p><w:r><w:drawing><wp:inline><wp:docPr id="1" name="图片 1" descr="架构图"/>` +
			`<a:blip xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" r:embed="rId7"/>` +
			`</wp:inline></w:drawing></w:r></w:p>`,
		// 9. heading from an inline outline level, no style at all
		`<w:p><w:pPr><w:outlineLvl w:val="2"/></w:pPr><w:r><w:t>大纲标题</w:t></w:r></w:p>`,
		// 10. a paragraph after the table proves document order is preserved
		p("表格之后的段落。"),
		// 11. tracked deletion must not appear in the text
		`<w:p><w:r><w:t>保留</w:t></w:r><w:del><w:r><w:delText>删除</w:delText></w:r></w:del></w:p>`,
	}, "")
	return `<?xml version="1.0" encoding="UTF-8"?>` + wNS + `<w:body>` + body + `</w:body></w:document>`
}

// writeDocx builds a minimal but valid-enough .docx zip. parts maps part name
// to content; word/document.xml is supplied by the caller.
func writeDocx(t *testing.T, parts map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return path
}

func parseSample(t *testing.T) *Document {
	t.Helper()
	path := writeDocx(t, map[string]string{
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"word/document.xml":   sampleDoc(),
		"word/styles.xml":     testStyles,
	})
	d, err := ParseDocx(path)
	if err != nil {
		t.Fatalf("ParseDocx: %v", err)
	}
	return d
}

func TestDocxBlockOrderAndKinds(t *testing.T) {
	d := parseSample(t)
	want := []string{"heading", "paragraph", "list", "table", "heading", "heading", "paragraph", "image", "heading", "paragraph", "paragraph"}
	if len(d.Blocks) != len(want) {
		for i, b := range d.Blocks {
			t.Logf("block %d: %s %q", i, b.Kind, b.Text)
		}
		t.Fatalf("got %d blocks, want %d", len(d.Blocks), len(want))
	}
	for i, k := range want {
		if d.Blocks[i].Kind != k {
			t.Errorf("block %d: kind %q, want %q (text %q)", i, d.Blocks[i].Kind, k, d.Blocks[i].Text)
		}
	}
	if len(d.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", d.Warnings)
	}
}

func TestDocxHeadingLevels(t *testing.T) {
	d := parseSample(t)
	cases := []struct {
		idx   int
		level int
		text  string
	}{
		{0, 1, "第一章 总则"},
		{4, 2, "样式兜底标题"}, // styleId "2" resolved through styles.xml
		{5, 3, "小节"},     // "heading 3"
		{8, 3, "大纲标题"},   // outlineLvl 2 -> level 3
	}
	for _, c := range cases {
		b := d.Blocks[c.idx]
		if b.Level != c.level || b.Text != c.text {
			t.Errorf("block %d: got level %d %q, want level %d %q", c.idx, b.Level, b.Text, c.level, c.text)
		}
	}
	// The law-style doc has no styles at all; a short paragraph must stay a
	// paragraph instead of being guessed into a heading.
	if d.Blocks[1].Level != 0 {
		t.Errorf("plain paragraph became a heading: %+v", d.Blocks[1])
	}
}

func TestDocxTableMerges(t *testing.T) {
	d := parseSample(t)
	tbl := d.Blocks[3]
	if tbl.Kind != "table" {
		t.Fatalf("block 3 is %q, want table", tbl.Kind)
	}
	for _, want := range []string{
		`<table>`,
		`<thead>`,
		`<th colspan="2" rowspan="2">合并表头</th>`,
		`<td>90</td>`,
		`<td>丙</td>`,
	} {
		if !strings.Contains(tbl.HTML, want) {
			t.Errorf("table HTML missing %q\n%s", want, tbl.HTML)
		}
	}
	// The continued cell must not produce a second <td> in row 1.
	if n := strings.Count(tbl.HTML, "<td>90</td>"); n != 1 {
		t.Errorf("row 1 rendering wrong (%d matches):\n%s", n, tbl.HTML)
	}
	if got := tbl.Meta["rows"]; got != "3" {
		t.Errorf("rows meta = %q, want 3", got)
	}
	if got := tbl.Meta["cols"]; got != "3" {
		t.Errorf("cols meta = %q, want 3", got)
	}
	if !strings.Contains(tbl.Text, "合并表头\t数值") {
		t.Errorf("plain-text fallback lost the cells: %q", tbl.Text)
	}
}

func TestDocxInlineText(t *testing.T) {
	d := parseSample(t)
	if got := d.Blocks[6].Text; got != "甲\t乙\n丙" {
		t.Errorf("tab/br paragraph = %q, want %q", got, "甲\t乙\n丙")
	}
	if got := d.Blocks[10].Text; got != "保留" {
		t.Errorf("deleted text leaked: %q", got)
	}
	if img := d.Blocks[7]; img.Meta["embed"] != "rId7" || img.Text != "架构图" {
		t.Errorf("image block = %+v", img)
	}
	if got := d.Blocks[2].Meta["numId"]; got != "5" {
		t.Errorf("list numId = %q, want 5", got)
	}
}

func TestDocxMarkdown(t *testing.T) {
	d := parseSample(t)
	md := Markdown(d)
	for _, want := range []string{"# 第一章 总则", "## 样式兜底标题", "### 小节", "- 列表项一", "![image]()"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q\n%s", want, md)
		}
	}
}

func TestDocxMissingStylesIsNotFatal(t *testing.T) {
	path := writeDocx(t, map[string]string{
		"word/document.xml": sampleDoc(), // no word/styles.xml at all
	})
	d, err := ParseDocx(path)
	if err != nil {
		t.Fatalf("ParseDocx without styles.xml: %v", err)
	}
	if len(d.Blocks) == 0 {
		t.Fatal("no blocks parsed without styles.xml")
	}
	if len(d.Warnings) == 0 {
		t.Error("missing styles.xml should be reported in Warnings")
	}
	// Inline Heading1 still works; the styles-only heading degrades to a
	// paragraph rather than failing the parse.
	if d.Blocks[0].Kind != "heading" || d.Blocks[0].Level != 1 {
		t.Errorf("inline Heading1 lost: %+v", d.Blocks[0])
	}
	if d.Blocks[4].Kind != "paragraph" {
		t.Errorf("style-only heading should degrade to paragraph without styles.xml, got %q", d.Blocks[4].Kind)
	}
}

func TestDocxOrphanVContinueWarns(t *testing.T) {
	doc := wNS + `<w:body><w:tbl>` +
		tr(tc("甲", 1, "continue")+tc("乙", 1, "")) +
		`</w:tbl></w:body></w:document>`
	path := writeDocx(t, map[string]string{"word/document.xml": doc})
	d, err := ParseDocx(path)
	if err != nil {
		t.Fatalf("ParseDocx: %v", err)
	}
	if len(d.Blocks) != 1 || d.Blocks[0].Kind != "table" {
		t.Fatalf("blocks = %+v", d.Blocks)
	}
	if len(d.Warnings) == 0 {
		t.Error("orphan vMerge continue must produce a warning")
	}
}

func TestDocxErrors(t *testing.T) {
	if _, err := ParseDocx(filepath.Join(t.TempDir(), "nope.docx")); err == nil {
		t.Error("missing file: want error")
	}
	// A zip that is not a docx has nothing to report, so it is an error.
	path := writeDocx(t, map[string]string{"xl/workbook.xml": `<x/>`})
	if _, err := ParseDocx(path); err == nil || !strings.Contains(err.Error(), "word/document.xml") {
		t.Errorf("docx without main part: err = %v", err)
	}
}

func TestDocxTruncatedXMLKeepsPartialContent(t *testing.T) {
	doc := wNS + `<w:body>` + p("第一段") + `<w:p><w:r><w:t>未完`
	path := writeDocx(t, map[string]string{"word/document.xml": doc})
	d, err := ParseDocx(path)
	if err != nil {
		t.Fatalf("truncated document should still parse: %v", err)
	}
	if len(d.Blocks) == 0 {
		t.Fatal("no blocks from truncated document")
	}
	if !strings.Contains(d.Blocks[0].Text, "第一段") {
		t.Errorf("first block = %+v", d.Blocks[0])
	}
	if len(d.Warnings) == 0 {
		t.Error("truncated XML must be reported in Warnings")
	}
}
