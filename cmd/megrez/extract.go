package main

import (
	"github.com/fuyaoai/megrez/internal/audit"
	"crypto/sha256"
	"sync"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/fuyaoai/megrez/internal/table/pp"
	"github.com/fuyaoai/megrez/internal/table/slanet"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/emit"
	"github.com/fuyaoai/megrez/internal/enhance"
	"github.com/fuyaoai/megrez/internal/layout"
	"github.com/fuyaoai/megrez/internal/ocr"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
	"github.com/fuyaoai/megrez/internal/route"
	"github.com/fuyaoai/megrez/internal/table"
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
	to       string // stdout format when no output path is given: "json" (default) or "md"
	// maxEnhance caps how many regions may be sent to the L2 backend in one
	// document. Without a cap a 600-page scan turns into 600 model calls that
	// nobody asked for.
	markUncertain bool // wrap low-confidence text in ⟪?…?⟫ for human reading
	maxEnhance int
	// enhanceScale is the render scale for L2 crops. Lower than the OCR scale
	// on purpose: the cost is image tokens, and a region rarely needs 216 DPI.
	enhanceScale float64
	ocrMode  string // auto | off | force
	enhMode  string // off | auto | force
	lang     string
	scale    float64
	verbose  bool
	tablesModel string // off | pp
	streamOrder bool   // trust the content-stream order when it is self-consistent
	regionOrder bool   // order blocks by the layout model's regions
	pageAnchors bool   // emit <!-- page N --> markers in markdown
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
	var glyphPages [][]content.Glyph
	var layouts []*layout.Page
	var engs []string
	var eps []emit.Page
	for _, w := range works {
		ep := emit.Page{
			Number: w.num, Width: w.pdf.Width, Height: w.pdf.Height, Rotate: w.pdf.Rotate,
			Route: w.rt, Signals: w.sig, Suspect: w.suspect,
		}
		var lp *layout.Page
		var glyphs []content.Glyph
		eng := w.rt.Engine
		switch {
		case w.rt.Decision == route.Extract:
			var tables []layout.Table
			if w.sig.PathOps > 60 || len(w.raw.Segments) >= 4 || len(w.raw.Rects) >= 4 {
				tables = table.Detect(w.raw.Glyphs, w.raw.Segments, w.raw.Rects, w.pdf.Width, w.pdf.Height)
			}
			lp = layout.Build(w.raw.Glyphs, tables, w.pdf.Width, w.pdf.Height)
			glyphs = w.raw.Glyphs
			// The stroke-based detector needs drawn rules; many real tables are
			// borderless or drawn as filled bands. When its output looks empty,
			// fall back to column alignment — no model involved.
			if weakTables(lp) {
				if alt := table.DetectAligned(lp.Rows); len(alt) > 0 {
					lp.Tables = alt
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
				glyphs = w.raw.Glyphs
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
				// Alignment-based table recovery: an OCR'd page has no vector
				// lines, so the stroke-based detector finds nothing. Borderless
				// tables are still recognisable from column alignment.
				// Regroup boxes that share a baseline first: OCR returns one box
				// per cell, and column detection needs a row with several cells.
				if rows := layout.GroupRowsByBaseline(lp.Rows, 4); len(rows) > 0 {
					if opt.verbose {
						n, m := layout.DebugRows(rows)
						fmt.Fprintf(os.Stderr, "rows page %d: %d rows, %d multi-cell\n", ep.Number, n, m)
					}
					lp.Rows = rows
					if tbls := table.DetectAligned(rows); len(tbls) > 0 {
						lp.Tables = append(lp.Tables, tbls...)
					}
				}
				// The table model needs glyph geometry to know which cell a word
				// belongs to. A scanned page has no glyphs, only OCR lines — so we
				// synthesize one per line. Without this every cell of a scanned
				// table comes out empty.
				glyphs = glyphsFromOCR(lines)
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
		glyphPages = append(glyphPages, glyphs)
		engs = append(engs, eng)
		eps = append(eps, ep)
	}

	// running headers/footers are a document-level property: isolate edge
	// lines first, then decide by repetition + page-number patterns
	for _, lp := range layouts {
		layout.SplitEdgeLines(lp)
	}
	layout.MarkRunningHeaders(layouts)

	// L2 backend: one image in, text out. Absent unless the user configured it.
	l2Budget := opt.maxEnhance
	var l2 enhance.Backend
	if opt.enhMode != "off" {
		if b, err := enhance.FromEnv(); err == nil {
			l2 = b
			if opt.verbose {
				fmt.Fprintf(os.Stderr, "megrez: L2 backend %s\n", b.Name())
			}
		}
	}
	slanetClient := getSlanetClient(opt.tablesModel)
	if false {
		py := os.Getenv("MEGREZ_PP_PYTHON")
		if py == "" {
			py = "python3"
		}
		script := os.Getenv("MEGREZ_SLANET_SCRIPT")
		if script == "" {
			// The default used to be a bare relative path, which silently broke
			// the moment a caller ran the binary from another directory (摇光 does
			// exactly that). Resolve it next to the executable first.
			script = findScript("platform/paddle/pp_struct.py")
		}
		_, _ = py, script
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
		// pinyin printed above the characters (Chinese textbooks) is annotation,
		// not prose: fold it into the line it belongs to before layout is emitted
		if n := layout.AttachRuby(layouts[i]); n > 0 && opt.verbose {
			fmt.Fprintf(os.Stderr, "ruby page %d: folded %d\n", ep.Number, n)
		}
		blocks, tables := emit.FromLayout(layouts[i], ep.Number, engs[i])
		// structured findings: what looks wrong, how bad, which layer can fix it
		if findings := audit.Page(layouts[i], &ep); len(findings) > 0 {
			ep.Suspect = append(ep.Suspect, findings...)
			if srt := topFixable(findings); srt != "" && opt.verbose {
				fmt.Fprintf(os.Stderr, "audit page %d: %d findings, worst wants %s\n", ep.Number, len(findings), srt)
			}
		}
		// Escalation: the rules run first (9ms/page). When their tables look
		// wrong — half-empty cells, a dozen columns — the page is re-run with the
		// table model. This is the "auto" mode: the caller says nothing.
		needModel := false
		switch opt.tablesModel {
		case "slanet-always", "auto":
			// every page: the layout model also supplies the title hierarchy,
			// which the rules cannot recover (MHS 0.44 → 0.57)
			needModel = true
		case "fast":
			// rules first, escalate only when they look wrong. Half the cost,
			// but pages without the model fall back to rule-based titles.
			// escalate when the rules found any table at all (the model does
			// better on every real table), when their output looks wrong, or
			// when there is no text layer to work from
			needModel = len(layouts[i].Tables) > 0 || wantsModelTable(layouts[i], blocks) ||
				weakTables(layouts[i]) || noTextLayer(layouts[i])
		default:
			needModel = wantsModelTable(layouts[i], blocks)
		}
		if slanetClient != nil && needModel {
			t0 := time.Now()
			// L is the accurate layout model; M is the light fallback. Ask L first
			// when the page looks tabular (L finds tables M misses), otherwise M.
			// L is the accurate layout model, M the light one. Only ask L when the
			// page looks tabular: otherwise M's answer is final, and we skip a
			// second (expensive) layout pass on every text page.
			tabular := looksTabular(layouts[i], blocks)
			first := "PP-DocLayout-M"
			if tabular {
				first = "PP-DocLayout-L"
			}
			pg, err := slanetClient.RecognizePage(path, ep.Number, 120*time.Second, first)
			if err == nil && tabular && len(pg.Tables) == 0 {
				if p2, err2 := slanetClient.RecognizePage(path, ep.Number, 120*time.Second, "PP-DocLayout-M"); err2 == nil && len(p2.Tables) > 0 {
					pg = p2
				}
			}
			if err != nil {
				warn("slanet page %d: %v", ep.Number, err)
			} else {
				// layout-model text regions: cut lines that straddle two columns
				var regs []layout.Region
				for _, bx := range pg.Boxes {
					if bx.Label == "text" || bx.Label == "paragraph_title" || bx.Label == "doc_title" || bx.Label == "list" {
						regs = append(regs, layout.Region{Box: bx.Box, Label: bx.Label})
					}
				}
				// 1) cut lines that straddle two regions (two columns merged into one word)
				if n := layout.SplitByRegions(layouts[i], regs); n > 0 && opt.verbose {
					fmt.Fprintf(os.Stderr, "regions page %d: cut %d lines\n", ep.Number, n)
				}
				// 2) reading order: regions first (the model separates columns even
				//    when the gutter is a few points wide), then the content stream
				if opt.regionOrder && layout.OrderByRegions(layouts[i], regs) {
					if opt.verbose {
						fmt.Fprintf(os.Stderr, "region order page %d\n", ep.Number)
					}
				} else if opt.streamOrder && layout.OrderByStream(layouts[i], glyphPages[i], regs) {
					if opt.verbose {
						fmt.Fprintf(os.Stderr, "stream order page %d\n", ep.Number)
					}
				}
				// layout-model titles: split them out of their block, keep block order
				var tb []layout.TitleBox
				for _, bx := range pg.Boxes {
					if lv, ok := titleLevels[bx.Label]; ok {
						tb = append(tb, layout.TitleBox{Box: bx.Box, Level: lv})
					}
				}
				if len(tb) > 0 {
					layout.ApplyTitleBoxes(layouts[i], tb)
					layouts[i].ModelTitles = true
					blocks, tables = emit.FromLayout(layouts[i], ep.Number, engs[i])
				}
			}
			ts := pg.Tables
			if err == nil && len(ts) > 0 {
				var keep []emit.Table
				pageH := layouts[i].Height
				for _, t := range ts {
					html := slanet.BuildHTML(t, glyphPages[i], pageH)
					if html == "" {
						continue
					}
					// the model reports image coordinates (origin top-left); the
					// evidence pack uses PDF space (origin bottom-left)
					b := t.BBox
					keep = append(keep, emit.Table{
						HTML: html,
						BBox: [4]float64{b[0], pageH - b[3], b[2] - b[0], b[3] - b[1]},
					})
				}
				if len(keep) > 0 {
					// text already placed inside a cell must not stay in the body
					// stream as well, or it appears twice. Drop at line level: a
					// caption or a "Source: …" note often shares a block with the
					// table body, and dropping the whole block loses it.
					var htmls []string
					for _, t := range keep {
						htmls = append(htmls, t.HTML)
					}
					if n := layout.DropTableLines(layouts[i], htmls); n > 0 && opt.verbose {
						fmt.Fprintf(os.Stderr, "table page %d: dropped %d lines already in cells\n", ep.Number, n)
					}
					blocks, tables = emit.FromLayout(layouts[i], ep.Number, engs[i])
					tables = keep
					tables = keep
					engineTrace["table:slanet"]++
					if opt.verbose {
						fmt.Fprintf(os.Stderr, "slanet page %d: %d tables in %s\n", ep.Number, len(keep), time.Since(t0).Round(time.Millisecond))
					}
				}
			}
		}
		if ppClient != nil && wantsModelTable(layouts[i], blocks) {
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

		// L2: re-read only the regions the audit flagged. Takes precedence over
		// the page-level enhancer below because it is both cheaper and less
		// destructive: it never touches text that was already correct.
		if l2 != nil && (opt.enhMode == "auto" || opt.enhMode == "force") {
			if n := applyEnhancements(&ep, path, l2, opt.enhanceScale, opt.verbose, &l2Budget); n > 0 {
				engineTrace[l2.Name()]++
			}
		}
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

	if opt.markUncertain {
		markUncertain(pages)
	}
	md := emit.MarkdownWithAnchors(pages, opt.pageAnchors)

	// Output contract (see docs/INTERFACE.md): exactly one of the three sinks
	// produces the primary result. stdout stays clean so a caller can pipe it.
	switch {
	case opt.jsonPath != "":
		if err := writeJSON(opt.jsonPath, out); err != nil {
			return err
		}
	case opt.mdPath != "":
		if err := os.WriteFile(opt.mdPath, []byte(md), 0o644); err != nil {
			return err
		}
		if opt.verbose {
			fmt.Fprintf(os.Stderr, "megrez: wrote %s (%d chars)\n", opt.mdPath, len(md))
		}
	default:
		if opt.to == "md" {
			_, err := os.Stdout.WriteString(md)
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
	}
	if opt.mdPath == "" && opt.jsonPath != "" && opt.to == "md" {
		// --json + --to md: write the evidence file, print markdown
		_, err := os.Stdout.WriteString(md)
		return err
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
func wantsModelTable(lp *layout.Page, blocks []emit.Block) bool {
	for _, b := range blocks {
		if tableCaptionRe.MatchString(strings.TrimSpace(b.Text)) || b.Type == emit.TypeTable {
			return true
		}
	}
	if lp == nil {
		return false
	}
	// grid-like page: several rows made of short aligned fragments
	rows, wide := 0, 0
	for _, r := range lp.Rows {
		if len(r.Frags) >= 3 {
			short := 0
			for _, f := range r.Frags {
				if len([]rune(f.Text)) <= 24 {
					short++
				}
			}
			if short >= 2 {
				rows++
			}
		} else {
			wide++
		}
	}
	return rows >= 6 && rows >= wide
}

// blockTextInCells reports whether the block's text was already placed inside a
// table cell.
func blockTextInCells(txt string, tables []emit.Table) bool {
	t := strings.TrimSpace(txt)
	if t == "" {
		return false
	}
	for _, tb := range tables {
		if strings.Contains(tb.HTML, t) {
			return true
		}
	}
	return false
}

// weakTables reports whether any rule-extracted table on the page scored badly.
func weakTables(p *layout.Page) bool {
	for i := range p.Tables {
		if layout.TableQuality(&p.Tables[i]) < 0.55 {
			return true
		}
	}
	return false
}

// noTextLayer reports a page with no extractable text: it needs OCR, and the
// table model is the only thing that can place cells there.
func noTextLayer(p *layout.Page) bool {
	n := 0
	for _, b := range p.Blocks {
		n += len(b.Lines)
	}
	return n == 0
}

func insideAnyTable(bb [4]float64, tables []emit.Table) bool {
	for _, t := range tables {
		ox := max(0, min(bb[0]+bb[2], t.BBox[2])-max(bb[0], t.BBox[0]))
		oy := max(0, min(bb[1]+bb[3], t.BBox[3])-max(bb[1], t.BBox[1]))
		if ox*oy > 0.5*bb[2]*max(bb[3], 1) {
			return true
		}
	}
	return false
}

// looksTabular decides which layout model to use for a page.
func looksTabular(lp *layout.Page, blocks []emit.Block) bool {
	if wantsModelTable(lp, blocks) {
		return true
	}
	rows, wide := 0, 0
	for _, r := range lp.Rows {
		if len(r.Frags) >= 3 {
			rows++
		} else {
			wide++
		}
	}
	return rows >= 6 && rows >= wide
}

var titleLevels = map[string]int{
	"doc_title":       1,
	"paragraph_title": 2,
	"title":           2,
	"chart_title":     2,
	"table_title":     2,
}

var tableCaptionRe = regexp.MustCompile(`(?i)^(table|tab\.?|表)\s*[:：]?\s*\d*`)

var (
	slanetOnce   sync.Once
	slanetShared *slanet.Client
)

// getSlanetClient starts the Python backend once per process. Batch runs reuse
// it: loading the models costs ~2.8s, so paying it per document would dominate
// the runtime.
func getSlanetClient(mode string) *slanet.Client {
	if mode != "slanet" && mode != "slanet-always" && mode != "auto" && mode != "fast" {
		return nil
	}
	slanetOnce.Do(func() {
		py := os.Getenv("MEGREZ_PP_PYTHON")
		if py == "" {
			// No Python, no model: stay on the rules rather than fail loudly on
			// every page. The user never asked for a backend they do not have.
			if _, err := exec.LookPath("python3"); err != nil {
				return
			}
			py = "python3"
		} else if _, err := os.Stat(py); err != nil {
			fmt.Fprintf(os.Stderr, "megrez: table model disabled (%s not found)\n", py)
			return
		}
		script := os.Getenv("MEGREZ_SLANET_SCRIPT")
		if script == "" {
			// The default used to be a bare relative path, which silently broke
			// the moment a caller ran the binary from another directory (摇光 does
			// exactly that). Resolve it next to the executable first.
			script = findScript("platform/paddle/pp_struct.py")
		}
		c, err := slanet.Start(py, script)
		if err != nil {
			fmt.Fprintf(os.Stderr, "megrez: slanet backend unavailable: %v\n", err)
			return
		}
		slanetShared = c
	})
	return slanetShared
}

// CloseSharedBackend stops the daemon (called once at process exit).
func CloseSharedBackend() {
	if slanetShared != nil {
		slanetShared.Close()
	}
}

// topFixable returns the layer the most severe finding asks for, for logging.
func topFixable(findings []emit.Suspect) string {
	if len(findings) == 0 {
		return ""
	}
	return findings[0].Fixable
}

// markUncertain re-adds the inline marker for callers that render the markdown
// to a person, who benefits from seeing which lines the machine is unsure about.
// Agents do not: they see a token they cannot reason about, thousands of times.
func markUncertain(pages []emit.Page) {
	for pi := range pages {
		for bi := range pages[pi].Blocks {
			b := &pages[pi].Blocks[bi]
			if b.Confidence > 0 && b.Confidence < 0.45 && b.Text != "" {
				b.Text = fmt.Sprintf("⟪?%s?⟫(置信度 %.2f)", b.Text, b.Confidence)
			}
		}
	}
}

// glyphsFromOCR turns OCR lines into pseudo-glyphs so downstream code that
// expects character geometry (the table model, reading-order heuristics) can run
// on a scanned page. One glyph per line, not per character: the OCR already
// fused the characters, and cell assignment only needs the line's centre.
func glyphsFromOCR(lines []ocr.Line) []content.Glyph {
	out := make([]content.Glyph, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l.Text) == "" {
			continue
		}
		out = append(out, content.Glyph{
			S: l.Text, X: l.X, Y: l.Y, W: l.W, H: l.H, Size: l.H,
		})
	}
	return out
}

// findScript locates a bundled Python helper. A bare relative path only works
// when the caller happens to stand in the repo root, which is not how a product
// invokes a binary.
func findScript(rel string) string {
	if _, err := os.Stat(rel); err == nil {
		return rel
	}
	exe, err := os.Executable()
	if err != nil {
		return rel
	}
	// bin/megrez → ../../platform/...
	cand := filepath.Join(filepath.Dir(exe), "..", "..", rel)
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	cand = filepath.Join(filepath.Dir(exe), "..", rel)
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	return rel
}
