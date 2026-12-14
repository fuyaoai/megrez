// Command megrez is the megrez CLI: probe and extract PDF documents into
// structured evidence plus markdown.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/officedoc"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	start := time.Now()
	switch os.Args[1] {
	case "extract":
		fs := flag.NewFlagSet("extract", flag.ExitOnError)
		md := fs.String("md", "", "write markdown to this path")
		js := fs.String("json", "", "write evidence JSON to this path")
		ocrMode := fs.String("ocr", "auto", "auto | off | force")
		enh := fs.String("enhance", "auto", "auto | off | force")
		lang := fs.String("lang", "zh-Hans,zh-Hant,en-US", "OCR languages")
		scale := fs.Float64("scale", 3.0, "OCR render scale (pixels per point)")
		verbose := fs.Bool("v", false, "verbose logging")
		// "fast" is the product default. Measured on a 4-page legal letter:
		// rules-only 0.06s / 14 headings; "auto" (model on every page) 7.9s /
		// 13 headings. The model costs 8 seconds and 750MB of RSS to produce one
		// fewer heading — it is only worth it where the page actually looks
		// tabular, which is exactly what "fast" escalates on.
		// `auto` stays available for maximum quality on table-heavy work.
		tablesModel := fs.String("tables-model", "fast", "off | fast | auto | slanet | slanet-always | pp")
		streamOrder := fs.Bool("stream-order", false, "trust content-stream order when it is self-consistent")
		regionOrder := fs.Bool("region-order", false, "order blocks by the layout model's regions")
		pageAnchors := fs.Bool("page-anchors", false, "prefix every page with an <!-- page N --> comment")
		to := fs.String("to", "json", "stdout format when no output path is given: json | md")
		budget := fs.String("budget", "", "fast | balanced | thorough: preset for how much escalation is allowed")
		maxEnh := fs.Int("max-enhance", 16, "cap on L2 region re-reads per document (0 = disable L2)")
		markUnc := fs.Bool("mark-uncertain", false, "wrap low-confidence text in ⟪?…?⟫ (for human reading; off keeps markdown clean for agents)")
		enhScale := fs.Float64("enhance-scale", 2.0, "render scale for L2 regions (lower = faster, fewer vision tokens)")
		outdir := fs.String("outdir", "", "batch mode: write <outdir>/<name>.md for every input")
		_ = fs.Parse(reorderFlags(os.Args[2:]))
		if fs.NArg() < 1 {
			usage()
		}
		// --budget is a preset over the escalation knobs: one flag a product can
		// expose without explaining models and layers to the caller. An explicitly
		// passed --tables-model still wins: presets must not override a direct
		// instruction.
		setExplicit := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { setExplicit[f.Name] = true })
		switch *budget {
		case "":
		case "fast":
			// "fast" is not "off": it means "rules first, escalate only where
			// they look wrong". Mapping it to off made the budget flag silently
			// disable the very mechanism it names.
			if !setExplicit["tables-model"] {
				*tablesModel = "fast"
			}
			*enh = "off"
		case "balanced":
			if !setExplicit["tables-model"] {
				*tablesModel = "auto"
			}
		case "thorough":
			if !setExplicit["tables-model"] {
				*tablesModel = "auto"
			}
			if !setExplicit["enhance"] {
				*enh = "force"
			}
		default:
			fmt.Fprintf(os.Stderr, "megrez: unknown --budget %q (fast|balanced|thorough)\n", *budget)
			os.Exit(2)
		}
		opts := extractOpts{
			mdPath: *md, jsonPath: *js, ocrMode: *ocrMode, enhMode: *enh,
			lang: *lang, scale: *scale, verbose: *verbose, tablesModel: *tablesModel, streamOrder: *streamOrder, regionOrder: *regionOrder, pageAnchors: *pageAnchors, to: *to, maxEnhance: *maxEnh, enhanceScale: *enhScale, markUncertain: *markUnc,
		}
		if len(fs.Args()) > 0 && isImage(fs.Args()[0]) && *outdir == "" {
			pdf, cleanup, err := imageToPDF(fs.Args()[0])
			if err != nil {
				fail(err)
			}
			defer cleanup()
			if err := runExtract(pdf, opts); err != nil {
				fail(err)
			}
			return
		}
		if len(fs.Args()) > 0 && officedoc.Supported(fs.Args()[0]) && *outdir == "" {
			if err := runOffice(fs.Args()[0], opts); err != nil {
				fail(err)
			}
			return
		}
		if *outdir != "" {
			// batch: one process, one model load, many documents
			if err := os.MkdirAll(*outdir, 0o755); err != nil {
				fail(err)
			}
			for _, in := range fs.Args() {
				base := strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))
				o := opts
				o.mdPath = filepath.Join(*outdir, base+".md")
				o.jsonPath = ""
				if err := runExtract(in, o); err != nil {
					fmt.Fprintf(os.Stderr, "megrez: %s: %v\n", in, err)
				}
			}
			CloseSharedBackend()
			break
		}
		if err := runExtract(fs.Arg(0), opts); err != nil {
			fail(err)
		}
	case "probe":
		if len(os.Args) < 3 {
			usage()
		}
		if err := runProbe(os.Args[2]); err != nil {
			fail(err)
		}
	case "text":
		if len(os.Args) < 3 {
			usage()
		}
		if err := runText(os.Args[2]); err != nil {
			fail(err)
		}
	case "dump-blocks":
		if err := dumpBlocks(os.Args[2], os.Args[3]); err != nil {
			fail(err)
		}
	case "dump-stream":
		if err := dumpStream(os.Args[2], os.Args[3]); err != nil {
			fail(err)
		}
	case "dump-lines":
		if err := dumpLines(os.Args[2], os.Args[3]); err != nil {
			fail(err)
		}
	case "debug-lines":
		pg := 1
		if len(os.Args) > 4 {
			fmt.Sscanf(os.Args[4], "%d", &pg)
		}
		if err := debugLines(os.Args[2], pg); err != nil {
			fail(err)
		}
	case "version", "-v", "--version":
		fmt.Printf("megrez %s (schema %s)\n", Version, Schema)
		return
	default:
		usage()
	}
	fmt.Fprintf(os.Stderr, "megrez: %s\n", time.Since(start).Round(time.Millisecond))
}

// reorderFlags moves positional arguments to the end so flags are parsed
// regardless of where they appear (Go's flag package stops at the first one).
func reorderFlags(args []string) []string {
	needsValue := map[string]bool{
		"md": true, "json": true, "ocr": true, "enhance": true, "lang": true, "scale": true,
		"outdir": true, "tables-model": true, "to": true, "budget": true, "max-enhance": true,
		"enhance-scale": true,
	}
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			name := strings.TrimLeft(a, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				flags = append(flags, a)
				continue
			}
			flags = append(flags, a)
			if needsValue[name] && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func usage() {
	fmt.Fprintln(os.Stderr, `megrez — document vision kernel (PDF → evidence + markdown)

usage:
  megrez extract <file.pdf> [--md out.md] [--json out.json]
                          [--ocr auto|off|force] [--enhance auto|off|force]
                          [--lang zh-Hans,zh-Hant,en-US] [--scale 3.0]
  megrez probe   <file.pdf>     page-level signals as JSON
  megrez text    <file.pdf>     raw text layer (debug)
  megrez version

env:
  MEGREZ_MODEL_URL   OpenAI-compatible vision endpoint (enables --enhance)
  MEGREZ_MODEL_NAME  model name (default "default")
  MEGREZ_MODEL_KEY   bearer token for the endpoint
  MEGREZ_VISION      path to the darwin OCR helper (optional)
  MEGREZ_WINOCR      path to the windows OCR script (optional)`)
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "megrez: error:", err)
	os.Exit(1)
}

func runText(path string) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	var b strings.Builder
	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return err
		}
		res := content.Interpret(pg.Content, pg)
		fmt.Fprintf(&b, "=== Page %d ===\n%s\n", i, res.Decoded())
	}
	fmt.Print(b.String())
	return nil
}

type probePage struct {
	Page      int      `json:"page"`
	Width     float64  `json:"width"`
	Height    float64  `json:"height"`
	Chars     int      `json:"chars"`
	Invisible int      `json:"invisible_chars"`
	Unmapped  int      `json:"unmapped"`
	TextOps   int      `json:"text_ops"`
	ImageOps  int      `json:"image_ops"`
	PathOps   int      `json:"path_ops"`
	Glyphs    int      `json:"glyphs"`
	Segments  int      `json:"segments"`
	Rects     int      `json:"rects"`
	Stream    int      `json:"stream_bytes"`
	Fonts     int      `json:"fonts"`
	FontNames []string `json:"font_names,omitempty"`
}

func runProbe(path string) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	type probeDoc struct {
		File  string      `json:"file"`
		Pages []probePage `json:"pages"`
	}
	out := probeDoc{File: path}
	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return err
		}
		r := content.Interpret(pg.Content, pg)
		pp := probePage{
			Page: i, Width: pg.Width, Height: pg.Height,
			Chars: r.Chars, Invisible: r.InvChars, Unmapped: r.Unmapped,
			Glyphs: len(r.Glyphs), Segments: len(r.Segments), Rects: len(r.Rects),
			Stream: len(pg.Content), Fonts: len(pg.Fonts),
		}
		for _, f := range pg.Fonts {
			pp.FontNames = append(pp.FontNames, f.Subtype+":"+f.BaseFont)
		}
		for op, n := range r.OpCounts {
			switch op {
			case "Tj", "TJ", "'", "\"":
				pp.TextOps += n
			case "Do":
				pp.ImageOps += n
			case "re", "m", "l", "c", "S", "f", "B":
				pp.PathOps += n
			}
		}
		out.Pages = append(out.Pages, pp)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
