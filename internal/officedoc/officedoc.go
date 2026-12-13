// Package officedoc reads the structured formats that are not PDF.
//
// Why not render them to an image and OCR: a .docx/.xlsx/.pptx *is* a zip of
// XML. The text, the heading levels and the table cells are exact, already
// separated, and cost nothing to read. Rendering them and running OCR would
// throw that away and reintroduce every error the OCR path has. The only case
// that goes through the PDF/OCR path is a document that was *printed* to PDF.
package officedoc

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Block is one structural unit of a non-PDF document.
type Block struct {
	// Kind is one of: heading, paragraph, list, table, image, code.
	Kind string
	// Level is the heading level (1-6), 0 for everything else.
	Level int
	// Text is the plain text. For tables it is the cells joined by a tab,
	// one row per line — a lossless fallback when HTML is unavailable.
	Text string
	// HTML is the table markup (only for Kind == "table"), ready to embed in
	// markdown. Empty when the source had no table semantics.
	HTML string
	// Meta carries source-specific facts (sheet name, slide number, style).
	Meta map[string]string
}

// Document is the parsed result.
type Document struct {
	Format string // docx | xlsx | pptx
	Blocks []Block
	// Warnings are things the caller should know but that are not failures
	// (a formula without a cached value, an unsupported shape, …).
	Warnings []string
}

// Supported reports whether the extension is handled here.
func Supported(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".docx", ".xlsx", ".pptx", ".docm", ".xlsm", ".pptm":
		return true
	}
	return false
}

// Parse dispatches on extension.
func Parse(path string) (*Document, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".docx", ".docm":
		d, err := ParseDocx(path)
		if err != nil {
			return nil, err
		}
		ApplyTextHeadings(d)
		return d, nil
	case ".xlsx", ".xlsm":
		return ParseXlsx(path)
	case ".pptx", ".pptm":
		return ParsePptx(path)
	}
	return nil, fmt.Errorf("officedoc: unsupported format %q", filepath.Ext(path))
}

// Markdown renders the document. Tables become HTML (markdown tables cannot
// express merged cells, and losing a merged header changes the meaning).
func Markdown(d *Document) string {
	var b strings.Builder
	for i, blk := range d.Blocks {
		if i > 0 {
			b.WriteString("\n\n")
		}
		switch blk.Kind {
		case "heading":
			lvl := blk.Level
			if lvl < 1 {
				lvl = 1
			}
			if lvl > 6 {
				lvl = 6
			}
			b.WriteString(strings.Repeat("#", lvl))
			b.WriteString(" ")
			b.WriteString(strings.TrimSpace(blk.Text))
		case "table":
			if blk.HTML != "" {
				b.WriteString(blk.HTML)
			} else {
				b.WriteString(blk.Text)
			}
		case "list":
			b.WriteString("- ")
			b.WriteString(strings.TrimSpace(blk.Text))
		case "code":
			b.WriteString("```\n")
			b.WriteString(blk.Text)
			b.WriteString("\n```")
		case "image":
			b.WriteString("![image]()")
		default:
			b.WriteString(strings.TrimSpace(blk.Text))
		}
	}
	b.WriteString("\n")
	return b.String()
}
