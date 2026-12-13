// Package audit turns raw page measurements into structured findings.
//
// The point is not to detect errors for their own sake: every finding says which
// layer could fix it and how sure we are, so the router can spend effort where it
// pays. A finding that no layer can fix is still worth reporting — the product
// can grey it out instead of shipping a confident lie.
package audit

import (
	"fmt"
	"math"
	"strings"

	"github.com/fuyaoai/megrez/internal/emit"
	"github.com/fuyaoai/megrez/internal/layout"
)

// Layers a finding can be routed to, cheapest first.
const (
	LayerNone = "none"
	LayerL1   = "L1" // system OCR (Vision / WinRT)
	LayerL2   = "L2" // third-party OCR model
	LayerL3   = "L3" // agent-side vision LLM
)

// Page inspects one already-laid-out page and returns findings.
// It never calls a model: everything here is cheap enough to run on every page.
func Page(p *layout.Page, ep *emit.Page) []emit.Suspect {
	var out []emit.Suspect

	out = append(out, fromSignals(ep)...)
	out = append(out, fromTables(p)...)
	out = append(out, fromGeometry(p)...)
	out = append(out, fromDuplicates(p)...)
	out = append(out, fromSelfConsistency(p)...)

	sortBySeverity(out)
	return out
}

// fromSignals translates the router's raw measurements into findings.
func fromSignals(ep *emit.Page) []emit.Suspect {
	sig := ep.Signals
	var out []emit.Suspect

	if sig.Chars == 0 && sig.Invisible == 0 {
		out = append(out, emit.Suspect{
			Kind: "empty_page", Severity: 0.9, Fixable: LayerL1,
			Reason: "no_text", Detail: "page carries neither visible nor invisible text",
			Suggestion: "reocr",
		})
		return out
	}
	if sig.Invisible > 0 && sig.Chars == 0 {
		// The producer baked an OCR layer in. Its quality is unknown, and an
		// unknown-quality layer is exactly where a wrong number hides.
		out = append(out, emit.Suspect{
			Kind: "embedded_ocr_layer", Severity: 0.55, Fixable: LayerL2,
			Reason: "invisible_text_only",
			Detail: fmt.Sprintf("%d invisible chars: an OCR layer of unknown quality", sig.Invisible),
			Suggestion: "enhance",
		})
	}
	if share := unmappedShare(sig); share > 0.05 {
		sev := math.Min(1, 0.3+share)
		layer := LayerL2
		if share > 0.5 {
			// Almost nothing maps to Unicode: the text layer is unusable, so a
			// plain re-OCR of the rendered page is the right first move.
			layer = LayerL1
		}
		out = append(out, emit.Suspect{
			Kind: "unmapped_glyphs", Severity: sev, Fixable: layer,
			Reason: "no_unicode_mapping",
			Detail: fmt.Sprintf("%d of %d glyphs have no ToUnicode entry (%.0f%%)", sig.Unmapped, sig.Glyphs, share*100),
			Suggestion: "reocr",
		})
	}
	if sig.GarbageRatio > 0.05 {
		out = append(out, emit.Suspect{
			Kind: "garbage", Severity: math.Min(1, 0.35+sig.GarbageRatio), Fixable: LayerL2,
			Reason: "unreadable_text",
			Detail: fmt.Sprintf("%.1f%% of lines look like garbage", sig.GarbageRatio*100),
			Suggestion: "enhance",
		})
	}
	return out
}

func unmappedShare(s emit.Signals) float64 {
	if s.Glyphs == 0 {
		return 0
	}
	return float64(s.Unmapped) / float64(s.Glyphs)
}

// fromTables reports tables the rules produced but do not trust.
func fromTables(p *layout.Page) []emit.Suspect {
	var out []emit.Suspect
	for i := range p.Tables {
		t := &p.Tables[i]
		q := layout.TableQuality(t)
		if q >= 0.55 {
			continue
		}
		out = append(out, emit.Suspect{
			Kind: "table_quality", Severity: math.Min(1, 0.45+(0.55-q)), Fixable: LayerL2,
			BBox:   [4]float64{t.X, t.Y, t.W, t.H},
			Reason: "low_table_quality",
			Detail: fmt.Sprintf("%dx%d table, quality %.2f (empty cells or ragged rows)", t.Rows, t.Cols, q),
			Suggestion: "enhance",
		})
	}
	return out
}

// fromGeometry flags vertical writing. Chinese and Japanese books set text in
// columns that run top-to-bottom; every horizontal OCR returns little or nothing
// for them, so the finding must be raised before the OCR runs.
func fromGeometry(p *layout.Page) []emit.Suspect {
	var cols, rows int
	var box [4]float64
	for _, b := range p.Blocks {
		lines := b.Lines
		// Vertical writing produces tall, narrow blocks: the column is much
		// taller than it is wide. Without this a two-column page or a table that
		// leaked into blocks looks "vertical" and raises a false alarm.
		if len(lines) < 4 || b.H < b.W*1.2 {
			continue
		}
		// count how many consecutive line pairs advance sideways instead of down
		sideways := 0
		for i := 1; i < len(lines); i++ {
			dx := math.Abs(lines[i].X - lines[i-1].X)
			dy := math.Abs(lines[i].Y - lines[i-1].Y)
			if dx > dy*3 && dx > 2 {
				sideways++
			}
		}
		if sideways >= len(lines)-2 {
			cols++
			box = [4]float64{b.X, b.Y, b.W, b.H}
		} else {
			rows++
		}
	}
	if cols > 0 && (rows == 0 || cols*4 >= rows) {
		return []emit.Suspect{{
			Kind: "vertical_text", Severity: 0.75, Fixable: LayerL2, BBox: box,
			Reason: "vertical_layout",
			Detail: fmt.Sprintf("%d of %d text blocks advance sideways: vertical writing", cols, cols+rows),
			// macOS Vision returns nothing for vertical CJK, so this is a
			// model-only fix today.
			Suggestion: "enhance",
		}}
	}
	return nil
}

// fromDuplicates finds the same paragraph repeated inside one page. Producers
// that wrap text in Form XObjects often draw a paragraph twice, and a reader
// will read it twice.
func fromDuplicates(p *layout.Page) []emit.Suspect {
	seen := make(map[string]int, 32)
	for _, b := range p.Blocks {
		t := strings.TrimSpace(b.Text())
		if len([]rune(t)) < 12 {
			continue
		}
		seen[t]++
	}
	var out []emit.Suspect
	for t, n := range seen {
		if n < 2 {
			continue
		}
		out = append(out, emit.Suspect{
			Kind: "duplicate", Severity: 0.5, Fixable: LayerNone,
			Reason: "repeated_paragraph",
			Detail: fmt.Sprintf("paragraph appears %d times: %.40s…", n, t),
			// Nothing to re-OCR: the text is correct, it is just doubled. The
			// emitter already deduplicates by glyph position; a duplicate here
			// means the positions genuinely differ.
			Suggestion: "review",
		})
	}
	return out
}

func sortBySeverity(s []emit.Suspect) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Severity > s[j-1].Severity; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
