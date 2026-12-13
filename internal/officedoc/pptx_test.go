package officedoc

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeZip builds a synthetic package on disk. The parts map is written in Go's
// map order, i.e. deliberately shuffled: a parser that trusts archive order
// instead of the slide id list must fail here.
func writeZip(t *testing.T, name string, parts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create %s: %v", p, err)
	}
	zw := zip.NewWriter(f)
	names := make([]string, 0, len(parts))
	for k := range parts {
		names = append(names, k)
	}
	for _, k := range names {
		w, err := zw.Create(k)
		if err != nil {
			t.Fatalf("zip create %s: %v", k, err)
		}
		if _, err := io.WriteString(w, parts[k]); err != nil {
			t.Fatalf("zip write %s: %v", k, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("file close: %v", err)
	}
	return p
}

const hdr = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`

const nsAttr = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

// orderDeck has two slides whose part numbers run opposite to the deck order
// (slide10 comes first), which is the classic filename-sort trap.
func orderDeck() map[string]string {
	return map[string]string{
		"ppt/presentation.xml": hdr + `<p:presentation ` + nsAttr + `>
  <p:sldIdLst><p:sldId id="256" r:id="rId3"/><p:sldId id="257" r:id="rId2"/></p:sldIdLst>
</p:presentation>`,
		"ppt/_rels/presentation.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide10.xml"/>
</Relationships>`,
		// Deck position 1; body paragraph is split into three runs.
		"ppt/slides/slide10.xml": hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
    <p:txBody><a:p><a:r><a:t>Alpha</a:t></a:r></a:p></p:txBody></p:sp>
  <p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
    <p:txBody>
      <a:p><a:pPr><a:buChar char="•"/></a:pPr><a:r><a:t>多</a:t></a:r><a:r><a:t>run</a:t></a:r><a:r><a:t> 拼接完整</a:t></a:r></a:p>
      <a:p><a:r><a:t>第二段</a:t></a:r><a:br/><a:r><a:t>换行后</a:t></a:r></a:p>
    </p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
		// Deck position 2.
		"ppt/slides/slide2.xml": hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:sp><p:nvSpPr><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr>
    <p:txBody><a:p><a:r><a:t>Beta</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
	}
}

func TestParsePptxSlideOrderAndRuns(t *testing.T) {
	doc, err := ParsePptx(writeZip(t, "deck.pptx", orderDeck()))
	if err != nil {
		t.Fatalf("ParsePptx: %v", err)
	}
	if doc.Format != "pptx" {
		t.Errorf("Format = %q, want pptx", doc.Format)
	}

	var headings []string
	for _, b := range doc.Blocks {
		if b.Kind == "heading" {
			if b.Level != 1 {
				t.Errorf("heading %q level = %d, want 1", b.Text, b.Level)
			}
			headings = append(headings, b.Text)
		}
	}
	if got, want := strings.Join(headings, ","), "Alpha,Beta"; got != want {
		t.Fatalf("heading order = %q, want %q", got, want)
	}

	var joined, withBreak string
	var bulletOK bool
	for _, b := range doc.Blocks {
		switch {
		case b.Text == "多run 拼接完整":
			joined = b.Text
			bulletOK = b.Kind == "list"
		case strings.HasPrefix(b.Text, "第二段"):
			withBreak = b.Text
		}
	}
	if joined == "" {
		t.Errorf("multi-run paragraph lost text; blocks: %+v", doc.Blocks)
	}
	if !bulletOK {
		t.Errorf("bulleted paragraph not marked as list")
	}
	if withBreak != "第二段\n换行后" {
		t.Errorf("a:br handling = %q, want %q", withBreak, "第二段\n换行后")
	}
}

func TestParsePptxTable(t *testing.T) {
	parts := map[string]string{
		"ppt/presentation.xml":            hdr + `<p:presentation ` + nsAttr + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl>
    <a:tr><a:tc><a:txBody><a:p><a:r><a:t>科目 &amp; 金额</a:t></a:r></a:p></a:txBody></a:tc>
          <a:tc gridSpan="2"><a:txBody><a:p><a:r><a:t>合计</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
    <a:tr><a:tc><a:txBody><a:p><a:r><a:t>A</a:t></a:r></a:p></a:txBody></a:tc>
          <a:tc><a:txBody><a:p><a:r><a:t>1</a:t></a:r></a:p></a:txBody></a:tc>
          <a:tc hMerge="1"><a:txBody><a:p><a:r><a:t></a:t></a:r></a:p></a:txBody></a:tc></a:tr>
  </a:tbl></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
	}
	doc, err := ParsePptx(writeZip(t, "table.pptx", parts))
	if err != nil {
		t.Fatalf("ParsePptx: %v", err)
	}
	var tbl *Block
	for i := range doc.Blocks {
		if doc.Blocks[i].Kind == "table" {
			tbl = &doc.Blocks[i]
		}
	}
	if tbl == nil {
		t.Fatalf("no table block; blocks: %+v", doc.Blocks)
	}
	for _, want := range []string{`colspan="2"`, "科目 &amp; 金额", "<tr>"} {
		if !strings.Contains(tbl.HTML, want) {
			t.Errorf("table HTML missing %q:\n%s", want, tbl.HTML)
		}
	}
	// hMerge cell must not be emitted again, or every row would gain a column.
	if strings.Count(tbl.HTML, "<td") != 4 {
		t.Errorf("expected 4 cells (2 + 2, merged continuation dropped), got %d:\n%s",
			strings.Count(tbl.HTML, "<td"), tbl.HTML)
	}
	if want := "科目 & 金额\t合计\nA\t1"; tbl.Text != want {
		t.Errorf("table Text = %q, want %q", tbl.Text, want)
	}
}

func TestParsePptxImageAndNotes(t *testing.T) {
	parts := map[string]string{
		"ppt/presentation.xml":            hdr + `<p:presentation ` + nsAttr + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:pic><p:blipFill><a:blip r:embed="rIdImage"/></p:blipFill></p:pic>
  <p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>正文</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rIdImage" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.png"/>
  <Relationship Id="rIdNotes" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide1.xml"/>
</Relationships>`,
		"ppt/notesSlides/notesSlide1.xml": hdr + `<p:notes ` + nsAttr + `><p:cSld><p:spTree>
  <p:sp><p:nvSpPr><p:nvPr><p:ph type="sldNum"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>7</a:t></a:r></a:p></p:txBody></p:sp>
  <p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>讲稿第一行</a:t></a:r></a:p><a:p><a:r><a:t>讲稿第二行</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:notes>`,
	}
	doc, err := ParsePptx(writeZip(t, "picnotes.pptx", parts))
	if err != nil {
		t.Fatalf("ParsePptx: %v", err)
	}
	var img, notes *Block
	for i := range doc.Blocks {
		switch {
		case doc.Blocks[i].Kind == "image":
			img = &doc.Blocks[i]
		case doc.Blocks[i].Meta["role"] == "speaker_notes":
			notes = &doc.Blocks[i]
		}
	}
	if img == nil {
		t.Fatalf("no image block; blocks: %+v", doc.Blocks)
	}
	if img.Meta["image"] != "ppt/media/image1.png" {
		t.Errorf("image Meta[image] = %q, want ppt/media/image1.png", img.Meta["image"])
	}
	if notes == nil {
		t.Fatalf("no speaker-notes block; blocks: %+v", doc.Blocks)
	}
	if want := "> 讲稿第一行\n> 讲稿第二行"; notes.Text != want {
		t.Errorf("notes = %q, want %q", notes.Text, want)
	}
	if strings.Contains(notes.Text, "7") {
		t.Errorf("slide-number placeholder leaked into notes: %q", notes.Text)
	}
}

// A slide without title placeholder, no notes relationship and no slide id
// list: the page number is the fallback heading and the deck still parses in
// numeric order.
func TestParsePptxFallbackNumericOrder(t *testing.T) {
	slide := func(text string) string {
		return hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>` + text + `</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`
	}
	parts := map[string]string{
		"ppt/slides/slide1.xml":  slide("one"),
		"ppt/slides/slide2.xml":  slide("two"),
		"ppt/slides/slide10.xml": slide("ten"),
	}
	doc, err := ParsePptx(writeZip(t, "nonative.pptx", parts))
	if err != nil {
		t.Fatalf("ParsePptx: %v", err)
	}
	var got []string
	for _, b := range doc.Blocks {
		if b.Kind == "heading" {
			got = append(got, b.Text)
		}
	}
	if want := "Slide 1,Slide 2,Slide 3"; strings.Join(got, ",") != want {
		t.Errorf("headings = %q, want %q (slide10 must come last)", strings.Join(got, ","), want)
	}
	if len(doc.Warnings) == 0 {
		t.Errorf("missing presentation.xml should warn, got none")
	}
}

func TestParsePptxErrorsAndTolerance(t *testing.T) {
	dir := t.TempDir()
	notZip := filepath.Join(dir, "bad.pptx")
	if err := os.WriteFile(notZip, []byte("not a zip"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := ParsePptx(notZip); err == nil {
		t.Errorf("expected error for non-zip input")
	}
	if _, err := ParsePptx(filepath.Join(dir, "missing.pptx")); err == nil {
		t.Errorf("expected error for missing file")
	}

	// A slide whose XML is broken must not take the rest of the deck down.
	parts := map[string]string{
		"ppt/presentation.xml":            hdr + `<p:presentation ` + nsAttr + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/><p:sldId id="257" r:id="rId2"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":           `<p:sld><unclosed>`,
		"ppt/slides/slide2.xml":           hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree></p:spTree></p:cSld></p:sld>`,
	}
	doc, err := ParsePptx(writeZip(t, "broken.pptx", parts))
	if err != nil {
		t.Fatalf("broken slide should warn, not fail: %v", err)
	}
	if len(doc.Warnings) == 0 {
		t.Errorf("broken slide produced no warning")
	}
	if doc.Blocks == nil {
		t.Errorf("expected at least the surviving slide")
	}
}

// Grouped text boxes are still body text; the group must be walked, not skipped.
func TestParsePptxGroupShape(t *testing.T) {
	parts := map[string]string{
		"ppt/presentation.xml":            hdr + `<p:presentation ` + nsAttr + `><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": hdr + `<p:sld ` + nsAttr + `><p:cSld><p:spTree>
  <p:grpSp><p:grpSpPr/><p:nvGrpSpPr/>
    <p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>组内文字</a:t></a:r></a:p></p:txBody></p:sp>
  </p:grpSp>
</p:spTree></p:cSld></p:sld>`,
	}
	doc, err := ParsePptx(writeZip(t, "group.pptx", parts))
	if err != nil {
		t.Fatalf("ParsePptx: %v", err)
	}
	found := false
	for _, b := range doc.Blocks {
		if b.Text == "组内文字" {
			found = true
		}
	}
	if !found {
		t.Errorf("text inside p:grpSp dropped; blocks: %+v", doc.Blocks)
	}
}

func TestParsePptxEmptyDeck(t *testing.T) {
	// A zip with no slides at all is a real failure, not an empty document.
	if _, err := ParsePptx(writeZip(t, "empty.pptx", map[string]string{"docProps/app.xml": "<x/>"})); err == nil {
		t.Errorf("expected error for pptx without slides")
	}
}
