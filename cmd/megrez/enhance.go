package main

import (
	"context"
	"fmt"
	"image"
	"sync"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"

	"github.com/fuyaoai/megrez/internal/emit"
	"github.com/fuyaoai/megrez/internal/enhance"
	"github.com/fuyaoai/megrez/internal/ocr"
)

// l2Workers bounds how many regions are in flight at once. It should match the
// llama-server `--parallel` value; extra requests just queue.
const l2Workers = 4

// applyEnhancements re-reads only the regions the audit flagged as fixable by
// L2, then records whether the re-read actually helped.
//
// Two rules make this affordable and safe:
//   - a region, not a page: a dubious table cell costs a crop, not an A4 render
//   - report the outcome: an issue that survives escalation is marked
//     unresolved instead of quietly disappearing
func applyEnhancements(p *emit.Page, pdf string, backend enhance.Backend, scale float64, verbose bool, budget *int) int {
	var targets []int
	for i, s := range p.Suspect {
		// A model call costs seconds; spending them on a finding we are only
		// 50% sure about is how a fast pipeline becomes a slow one. Below the
		// threshold the finding stays in the evidence for a human to judge.
		if s.Fixable == "L2" && !s.Unresolved && s.Severity >= 0.7 {
			targets = append(targets, i)
		}
	}
	if len(targets) == 0 {
		return 0
	}
	// A page with many findings is a page-level problem; cap the work so a bad
	// scan cannot turn into fifty model calls.
	if len(targets) > 6 {
		targets = targets[:6]
	}
	// The cap is per document, not per page: 60 pages with one bad table each
	// must not become 60 model calls nobody asked for.
	if *budget <= 0 {
		return 0
	}
	if len(targets) > *budget {
		targets = targets[:*budget]
	}

	png := ocr.TempPNG(p.Number)
	if err := ocr.RenderPage(pdf, p.Number, scale, png); err != nil {
		return 0
	}
	defer os.Remove(png)
	f, err := os.Open(png)
	if err != nil {
		return 0
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return 0
	}
	bounds := img.Bounds()
	// PDF points → pixels. RenderPage renders at `scale` × 72 dpi.
	ptToPx := float64(bounds.Dx()) / p.Width

	// Regions are independent, and the cost is dominated by how long the model
	// generates. Running them concurrently is the only real speedup available
	// without a faster machine — provided the server was started with
	// `--parallel N`; otherwise the requests simply queue.
	type result struct {
		idx  int
		text string
	}
	results := make([]result, len(targets))
	sem := make(chan struct{}, l2Workers)
	var wg sync.WaitGroup
	for k, idx := range targets {
		s := &p.Suspect[idx]
		box := s.BBox
		var crop image.Image
		if box[2] > 0 && box[3] > 0 {
			x := int(box[0] * ptToPx)
			// PDF space has its origin at the bottom-left; images at the top-left
			y := int((p.Height - box[1] - box[3]) * ptToPx)
			w := int(box[2] * ptToPx)
			h := int(box[3] * ptToPx)
			crop = enhance.CropPixels(img, x, y, w, h, 12)
		} else {
			crop = img // no geometry to go on: the whole page is the region
		}
		wg.Add(1)
		go func(k, idx int, crop image.Image, kind string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			text, err := backend.Recognize(context.Background(), crop, enhance.PromptFor(kind))
			text = strings.TrimSpace(stripFence(text))
			if err != nil || text == "" {
				if verbose {
					fmt.Fprintf(os.Stderr, "enhance page %d %s: %v\n", p.Number, kind, err)
				}
				results[k] = result{idx: idx}
				return
			}
			results[k] = result{idx: idx, text: text}
		}(k, idx, crop, s.Kind)
	}
	wg.Wait()

	n := 0
	for _, r := range results {
		s := &p.Suspect[r.idx]
		if r.text == "" {
			s.Unresolved = true
			continue
		}
		replaceRegion(p, s, r.text, backend.Name())
		*budget--
		s.Unresolved = false
		s.Detail += " → re-read by " + backend.Name()
		n++
	}
	if n > 0 {
		p.Route.Escalations = append(p.Route.Escalations, emit.Escalation{
			Layer: "L2", Backend: backend.Name(), Regions: n,
		})
	}
	return n
}

// replaceRegion swaps the blocks that overlap the finding's box for the new
// text, leaving everything else on the page untouched.
func replaceRegion(p *emit.Page, s *emit.Suspect, text, engine string) {
	box := s.BBox
	var kept []emit.Block
	dropped := 0
	for _, b := range p.Blocks {
		if b.BBox[2] > 0 && overlaps(b.BBox, box) {
			dropped++
			continue
		}
		kept = append(kept, b)
	}
	if dropped == 0 {
		// nothing matched the geometry: append rather than lose the re-read
		kept = append(kept, emit.Block{
			ID: fmt.Sprintf("p%d-b%d", p.Number, len(p.Blocks)), Type: emit.TypeParagraph,
			BBox: box, Text: text, Confidence: 0.8, Engine: engine,
		})
		p.Blocks = kept
		return
	}
	kept = append(kept, emit.Block{
		ID: fmt.Sprintf("p%d-b%d", p.Number, len(p.Blocks)), Type: emit.TypeParagraph,
		BBox: box, Text: text, Confidence: 0.85, Engine: engine,
	})
	p.Blocks = kept
}

func overlaps(a, b [4]float64) bool {
	ax2, ay2 := a[0]+a[2], a[1]+a[3]
	bx2, by2 := b[0]+b[2], b[1]+b[3]
	return a[0] < bx2 && b[0] < ax2 && a[1] < by2 && b[1] < ay2
}
