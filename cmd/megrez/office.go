package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fuyaoai/megrez/internal/ocr"

	"github.com/fuyaoai/megrez/internal/emit"
	"github.com/fuyaoai/megrez/internal/officedoc"
)

// runOffice handles the formats that are a zip of XML rather than a page grid.
// Sections (a sheet, a slide) become pages so a citation still points somewhere
// the reader can find: "sheet 客户台账" instead of "somewhere in the file".
func runOffice(path string, opt extractOpts) error {
	doc, err := officedoc.Parse(path)
	if err != nil {
		return err
	}
	// A document that is nothing but images carries no text at all (a .docx of
	// pasted screenshots is common). Saying so is more useful than emitting four
	// empty image placeholders and calling it a day. This must run before the
	// markdown is rendered.
	if opt.ocrMode != "off" {
		if n := ocrEmbeddedImages(path, doc, opt); n > 0 && opt.verbose {
			fmt.Fprintf(os.Stderr, "megrez: ocr'd %d embedded images\n", n)
		}
	}
	md := officedoc.Markdown(doc)

	if opt.mdPath != "" {
		if err := os.WriteFile(opt.mdPath, []byte(md), 0o644); err != nil {
			return err
		}
		if opt.verbose {
			fmt.Fprintf(os.Stderr, "megrez: wrote %s (%d chars)\n", opt.mdPath, len(md))
		}
		return nil
	}

	// A document that made it this far with almost no text is a pile of pictures:
	// say so, so the caller can escalate instead of wondering why the markdown is
	// empty.
	images, textRunes := 0, 0
	for _, b := range doc.Blocks {
		switch b.Kind {
		case "image":
			images++
		default:
			textRunes += len([]rune(strings.TrimSpace(b.Text)))
		}
	}
	var docIssue *emit.Suspect
	if images > 0 && textRunes < 50 {
		docIssue = &emit.Suspect{
			Kind: "image_only_document", Severity: 0.85, Fixable: "L2",
			Reason:     "no_text_layer",
			Detail:     fmt.Sprintf("%d embedded images and only %d characters of text", images, textRunes),
			Suggestion: "enhance",
		}
	}

	// group blocks into pages by their section marker (sheet name / slide)
	pageOf := make(map[string]int)
	var pages []emit.Page
	blockInPage := make(map[int]int)
	for _, b := range doc.Blocks {
		sec := b.Meta["sheet"]
		if sec == "" {
			sec = b.Meta["slide"]
		}
		if sec == "" {
			sec = "1"
		}
		idx, ok := pageOf[sec]
		if !ok {
			idx = len(pages)
			pageOf[sec] = idx
			pages = append(pages, emit.Page{
				Number: idx + 1,
				Route:  emit.Route{Decision: "extract", Confidence: 1.0, Engine: "officedoc:" + doc.Format},
			})
		}
		p := &pages[idx]
		blockInPage[idx]++
		conf := 1.0
		p.Blocks = append(p.Blocks, emit.Block{
			ID:         fmt.Sprintf("p%d-b%d", idx+1, blockInPage[idx]-1),
			Type:       b.Kind,
			Text:       b.Text,
			Level:      b.Level,
			Confidence: conf,
			Engine:     "officedoc:" + doc.Format,
			Lines:      1,
		})
		if docIssue != nil && len(pages[idx].Suspect) == 0 {
			pages[idx].Suspect = append(pages[idx].Suspect, *docIssue)
		}
		if b.Kind == "table" && b.HTML != "" {
			p.Tables = append(p.Tables, emit.Table{HTML: b.HTML, Rows: 0, Cols: 0, Score: 1})
		}
	}

	fi, _ := os.Stat(path)
	out := Document{
		Meta: Meta{
			Version: Version, Schema: Schema, PageType: "text",
			Engines:  map[string]int{"officedoc:" + doc.Format: len(pages)},
			Warnings: doc.Warnings,
		},
		Source: Source{Path: path, Name: filepath.Base(path), Pages: len(pages), Bytes: size(fi)},
		Pages:  pages,
	}
	if opt.jsonPath != "" {
		if err := writeJSON(opt.jsonPath, out); err != nil {
			return err
		}
	}
	if opt.to == "md" || opt.jsonPath == "" {
		_, err := os.Stdout.WriteString(md)
		return err
	}
	return nil
}

func size(fi os.FileInfo) int64 {
	if fi == nil {
		return 0
	}
	return fi.Size()
}

// ocrEmbeddedImages reads the pictures a document embeds and appends their text
// as paragraphs after each placeholder. Without it an image-only .docx yields
// nothing but "![image]()".
func ocrEmbeddedImages(file string, doc *officedoc.Document, opt extractOpts) int {
	var rids []string
	for _, b := range doc.Blocks {
		if b.Kind == "image" {
			rids = append(rids, b.Meta["embed"])
		}
	}
	if len(rids) == 0 || len(rids) > 40 { // a 200-picture deck is a scan job, not this
		return 0
	}
	blobs, err := officedoc.ReadMedia(file, rids)
	if err != nil {
		return 0
	}
	n := 0
	idx := 0
	out := make([]officedoc.Block, 0, len(doc.Blocks))
	for _, b := range doc.Blocks {
		out = append(out, b)
		if b.Kind != "image" {
			continue
		}
		i := idx
		idx++
		if i >= len(blobs) || blobs[i] == nil {
			continue
		}
		text := ocrImageBytes(blobs[i], opt)
		if strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, officedoc.Block{
			Kind: "paragraph",
			Text: text,
			Meta: map[string]string{"slide": b.Meta["slide"], "sheet": b.Meta["sheet"], "ocr": "system"},
		})
		n++
	}
	doc.Blocks = out
	return n
}

// ocrImageBytes writes the image to a temporary one-page PDF and runs the
// platform OCR over it, reusing the same path a scanned PDF takes.
func ocrImageBytes(blob []byte, opt extractOpts) string {
	raw, err := os.CreateTemp("", "megrez-media-*")
	if err != nil {
		return ""
	}
	name := raw.Name()
	raw.Write(blob)
	raw.Close()
	defer os.Remove(name)

	pdf, cleanup, err := imageToPDF(name)
	if err != nil {
		return ""
	}
	defer cleanup()
	res, err := ocr.System(pdf, []int{1}, opt.lang, opt.scale)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, line := range res.Pages[1] {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line.Text)
	}
	return b.String()
}
