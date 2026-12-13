package main

import (
	"fmt"
	"os"
	"path/filepath"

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
