package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/fuyao/megrez/internal/table/pp"

	"github.com/fuyao/megrez/internal/content"
	"github.com/fuyao/megrez/internal/emit"
	"github.com/fuyao/megrez/internal/layout"
	"github.com/fuyao/megrez/internal/ocr"
	"github.com/fuyao/megrez/internal/pdfdoc"
	"github.com/fuyao/megrez/internal/route"
	"github.com/fuyao/megrez/internal/table"
)

const (
	Version = "0.2.0"
	Schema  = "megrez/1"
)

type Source struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	Pages  int    `json:"pages"`
	SHA256 string `json:"sha256"`
}

type Meta struct {
	Version   string         `json:"version"`
	Schema    string         `json:"schema"`
	ElapsedMS int64          `json:"elapsed_ms"`
	PageType  string         `json:"pdf_type"`
	Engines   map[string]int `json:"engines"`
	Warnings  []string       `json:"warnings,omitempty"`
}

type Document struct {
	Meta   Meta        `json:"megrez"`
	Source Source      `json:"source"`
	Pages  []emit.Page `json:"pages"`
}

type extractOpts struct {
	mdPath   string
	jsonPath string
	ocrMode  string // auto | off | force
	enhMode  string // off | auto | force
	lang     string
	scale    float64
	verbose  bool
	tablesModel string // off | pp
}

func runExtract(path string, opt extractOpts) error {
	start := time.Now()
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	warn := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		fmt.Fprintln(os.Stderr, "megrez: "+msg)
	}

	ropt := route.DefaultOptions()
	model := ocr.ModelFromEnv()
	ropt.ModelAvailable = model != nil

	type pageWork struct {
		num     int
		pdf     *pdfdoc.Page
		raw     *content.Page
		sig     emit.Signals
		rt      emit.Route
		suspect []emit.Suspect
	}
	var works []pageWork
	var ocrPages []int
	engineTrace := map[string]int{}

	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return fmt.Errorf("page %d: %w", i, err)
		}
		raw := content.Interpret(pg.Content, pg)
		sig, rt, sus := route.Decide(raw, pg.Width, pg.Height, ropt)
		if opt.ocrMode == "off" && rt.Decision != route.Extract {
			rt.Decision = route.Extract
			rt.Reasons = append(rt.Reasons, "ocr disabled by flag; text layer kept as-is")
			rt.Confidence = 0.3
		}
		if opt.ocrMode == "force" {
			rt.Decision = route.OCRSystem
			rt.Reasons = append(rt.Reasons, "ocr forced by flag")
		}
		w := pageWork{num: i, pdf: pg, raw: raw, sig: sig, rt: rt, suspect: sus}
		works = append(works, w)
		if rt.Decision != route.Extract {
			ocrPages = append(ocrPages, i)
		}
	}

	var ocrRes *ocr.Result
	if len(ocrPages) > 0 {
		ocrRes, err = ocr.System(path, ocrPages, opt.lang, opt.scale)
		if err != nil {
			warn("system OCR failed (%v); falling back to the text layer for %d page(s)", err, len(ocrPages))
			ocrRes = nil
		}
	}

	var pages []emit.Page
	var layouts []*layout.Page
	var engs []string
	var eps []emit.Page
	for _, w := range works {
		ep := emit.Page{
			Number: w.num, Width: w.pdf.Width, Height: w.pdf.Height, Rotate: w.pdf.Rotate,
			Route: w.rt, Signals: w.sig, Suspect: w.suspect,
		}
		var lp *layout.Page
		eng := w.rt.Engine
		switch {
		case w.rt.Decision == route.Extract:
			var tables []layout.Table
			if w.sig.PathOps > 60 || len(w.raw.Segments) >= 4 || len(w.raw.Rects) >= 4 {
				tables = table.Detect(w.raw.Glyphs, w.raw.Segments, w.raw.Rects, w.pdf.Width, w.pdf.Height)
			}
			lp = layout.Build(w.raw.Glyphs, tables, w.pdf.Width, w.pdf.Height)
			// borderless tables: alignment of fragments across consecutive lines
			all := lp.Rows
			sort.SliceStable(all, func(i, j int) bool { return all[i].Y > all[j].Y })
			if os.Getenv("MEGREZ_ALIGNED") == "1" {
				if at := table.DetectBanded(all, w.pdf.Height, w.pdf.Width); len(at) > 0 {
					lp.Tables = append(lp.Tables, at...)
				} else if at := table.DetectAligned(all); len(at) > 0 {
					lp.Tables = append(lp.Tables, at...)
				}
			}
			if eng == "" {
				eng = "pdf:text-layer"
			}
		default:
			var lines []ocr.Line
			if ocrRes != nil {
				lines = ocrRes.Pages[w.num]
			}
			if len(lines) == 0 {
				// OCR produced nothing: keep whatever the text layer had, flag it
				lp = layout.Build(w.raw.Glyphs, nil, w.pdf.Width, w.pdf.Height)
				ep.Suspect = append(ep.Suspect, emit.Suspect{
					Reason:     "empty_ocr",
					Detail:     "system OCR returned no text for this page",
					Suggestion: "enhance",
				})
				ep.Route.Confidence = 0.2
			} else {
				boxes := make([]layout.Box, 0, len(lines))
				for _, l := range lines {
					boxes = append(boxes, layout.Box{X: l.X, Y: l.Y, W: l.W, H: l.H, Text: l.Text, Conf: l.Conf})
				}
				lp = layout.BuildFromBoxes(boxes, w.pdf.Width, w.pdf.Height)
			}
			eng = "system-ocr"
			// low-confidence OCR lines become suspects
			low := 0
			for _, l := range lines {
				if l.Conf > 0 && l.Conf < 0.45 {
					low++
				}
			}
			txtChars := 0
			for _, b := range lp.Blocks {
				txtChars += len([]rune(b.Text()))
			}
			if txtChars < 40 {
				ep.Suspect = append(ep.Suspect, emit.Suspect{
					Reason:     "sparse_ocr",
					Detail:     fmt.Sprintf("system OCR produced only %d chars on a scanned page", txtChars),
					Suggestion: "enhance",
				})
			}
			if low > 0 {
				ep.Suspect = append(ep.Suspect, emit.Suspect{
					Reason:     "low_confidence_ocr",
					Detail:     fmt.Sprintf("%d of %d lines below 0.45 confidence", low, len(lines)),
					Suggestion: "enhance",
				})
			}
		}

		layouts = append(layouts, lp)
		engs = append(engs, eng)
		eps = append(eps, ep)
	}

	// running headers/footers are a document-level property: isolate edge
	// lines first, then decide by repetition + page-number patterns
	if os.Getenv("MEGREZ_NO_EDGE") == "" {
		for _, lp := range layouts {
			layout.SplitEdgeLines(lp)
		}
		layout.MarkRunningHeaders(layouts)
	}

	var ppClient *pp.Client
	if opt.tablesModel == "pp" {
		py := os.Getenv("MEGREZ_PP_PYTHON")
		if py == "" {
			py = "python3"
		}
		script := os.Getenv("MEGREZ_PP_SCRIPT")
		if script == "" {
			script = "platform/paddle/pp_tables.py"
		}
		c, err := pp.Start(py, script)
		if err != nil {
			warn("table model unavailable: %v", err)
		} else {
			ppClient = c
			defer ppClient.Close()
		}
	}

	for i := range eps {
		ep := eps[i]
		blocks, tables := emit.FromLayout(layouts[i], ep.Number, engs[i])
		if ppClient != nil && wantsModelTable(blocks) {
			t0 := time.Now()
			ts, err := ppClient.Recognize(path, ep.Number, 180*time.Second)
			if err != nil {
				warn("table model page %d: %v", ep.Number, err)
			} else if len(ts) > 0 {
				var keep []emit.Table
				for _, t := range ts {
					if t.BBox == [4]float64{} {
						continue
					}
					keep = append(keep, emit.Table{HTML: t.HTML, BBox: t.BBox})
				}
				if len(keep) > 0 {
					tables = keep
					engineTrace["table:pp"]++
					if opt.verbose {
						fmt.Fprintf(os.Stderr, "table model page %d: %d tables in %s\n", ep.Number, len(keep), time.Since(t0).Round(time.Millisecond))
					}
				}
			}
		}
		ep.Blocks, ep.Tables = blocks, tables
		engineTrace[engs[i]]++

		// model escalation for flagged pages
		if model != nil && (opt.enhMode == "auto" || opt.enhMode == "force") && needsEnhance(ep) {
			if err := enhancePage(&ep, path, model, opt.scale); err != nil {
				warn("enhance page %d failed: %v", ep.Number, err)
			} else {
				engineTrace["model:"+model.Model]++
			}
		}
		pages = append(pages, ep)
	}

	sum := sha256.Sum256(mustBytes(path))
	out := Document{
		Meta: Meta{
			Version: Version, Schema: Schema,
			ElapsedMS: time.Since(start).Milliseconds(),
			PageType:  route.Summary(pages),
			Engines:   engineTrace,
		},
		Source: Source{
			Path: path, Name: filepath.Base(path),
			Bytes: fileSize(path), Pages: doc.PageCount(),
			SHA256: hex.EncodeToString(sum[:]),
		},
		Pages: pages,
	}

	if opt.jsonPath != "" {
		if err := writeJSON(opt.jsonPath, out); err != nil {
			return err
		}
	} else if opt.mdPath == "" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
	}
	if opt.mdPath != "" {
		md := emit.Markdown(pages)
		if err := os.WriteFile(opt.mdPath, []byte(md), 0o644); err != nil {
			return err
		}
		if opt.verbose {
			fmt.Fprintf(os.Stderr, "megrez: wrote %s (%d chars)\n", opt.mdPath, len(md))
		}
	}
	return nil
}

func needsEnhance(p emit.Page) bool {
	if p.Route.Decision == route.Enhance {
		return true
	}
	for _, s := range p.Suspect {
		if s.Suggestion == "enhance" {
			return true
		}
	}
	return false
}

func enhancePage(p *emit.Page, pdf string, cfg *ocr.ModelConfig, scale float64) error {
	png := ocr.TempPNG(p.Number)
	if err := ocr.RenderPage(pdf, p.Number, scale, png); err != nil {
		return err
	}
	md, err := ocr.Enhance(cfg, png)
	if err != nil {
		return err
	}
	md = stripFence(md)
	p.Blocks = []emit.Block{{
		ID:         fmt.Sprintf("p%d-b1", p.Number),
		Type:       emit.TypeParagraph,
		BBox:       [4]float64{0, 0, p.Width, p.Height},
		Text:       md,
		Confidence: 0.75,
		Engine:     "model:" + cfg.Model,
		Lines:      0,
	}}
	p.Tables = nil
	p.Route.Engine = "model:" + cfg.Model
	return nil
}

func stripFence(s string) string {
	if len(s) > 7 && s[:3] == "```" {
		if i := indexByteFrom(s, '\n', 3); i > 0 {
			s = s[i+1:]
		}
		if n := len(s); n > 3 && s[n-3:] == "```" {
			s = s[:n-3]
		}
	}
	return s
}

func indexByteFrom(s string, c byte, from int) int {
	for i := from; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

func mustBytes(p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return b
}

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

func writeJSON(path string, v any) error {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	buf = append(buf, '\n')
	return os.WriteFile(path, buf, 0o644)
}

// wantsModelTable reports whether a page is likely to contain a table worth
// sending to the table model: a caption ("Table 3", "表 2") or an existing
// detected table.
func wantsModelTable(blocks []emit.Block) bool {
	for _, b := range blocks {
		t := strings.TrimSpace(b.Text)
		if tableCaptionRe.MatchString(t) {
			return true
		}
		if b.Type == emit.TypeTable {
			return true
		}
	}
	return false
}

var tableCaptionRe = regexp.MustCompile(`(?i)^(table|tab\.?|表)\s*[:：]?\s*\d*`)
