// Package route decides, per page, whether to trust the embedded text layer,
// fall back to the system OCR, or escalate to a model/cloud enhancer.
package route

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/fuyao/docvision/internal/content"
	"github.com/fuyao/docvision/internal/emit"
)

// Decision values.
const (
	Extract   = "extract"
	OCRSystem = "ocr_system"
	Enhance   = "enhance"
)

// Options tunes the router.
type Options struct {
	// MinCharsPerPage is the absolute floor below which a page is treated as
	// having no usable text layer.
	MinCharsPerPage int
	// ModelAvailable tells the router whether an enhancer is configured.
	ModelAvailable bool
}

// DefaultOptions returns the tuned defaults.
func DefaultOptions() Options {
	return Options{MinCharsPerPage: 60}
}

// Decide computes page signals and a routing decision.
func Decide(p *content.Page, width, height float64, opt Options) (emit.Signals, emit.Route, []emit.Suspect) {
	area := math.Max(width*height, 1)
	sig := emit.Signals{
		Chars:        p.Chars,
		Invisible:    p.InvChars,
		Unmapped:     p.Unmapped,
		Glyphs:       len(p.Glyphs),
		CharDensity:  float64(p.Chars) / (area / 1000),
		GarbageRatio: GarbageRatio(p),
	}
	for op, n := range p.OpCounts {
		switch op {
		case "Tj", "TJ", "'", "\"":
			sig.TextOps += n
		case "Do":
			sig.ImageOps += n
		case "re", "m", "l", "c", "S", "f", "B":
			sig.PathOps += n
		}
	}
	if total := sig.Chars + sig.Invisible; total > 0 {
		sig.InvisiblePct = float64(sig.Invisible) / float64(total)
	}

	var reasons []string
	var suspects []emit.Suspect
	conf := 0.9

	switch {
	case sig.Chars >= opt.MinCharsPerPage && sig.GarbageRatio < 0.08 && unmappedShare(sig) < 0.35:
		reasons = append(reasons, fmt.Sprintf("text layer has %d chars (%.2f per 1k pt²), garbage %.2f",
			sig.Chars, sig.CharDensity, sig.GarbageRatio))
		return sig, emit.Route{Decision: Extract, Confidence: conf, Reasons: reasons, Engine: "pdf:text-layer"}, suspects

	case sig.Chars == 0 && sig.Invisible >= opt.MinCharsPerPage:
		// scanned file with an OCR text layer baked in by the producer
		reasons = append(reasons, "only invisible (OCR) text layer present")
		suspects = append(suspects, emit.Suspect{
			Reason:     "embedded_ocr_layer",
			Detail:     fmt.Sprintf("%d invisible chars, no visible text: the file carries an OCR layer of unknown quality", sig.Invisible),
			Suggestion: "enhance",
		})
		return sig, emit.Route{Decision: Extract, Confidence: 0.6, Reasons: reasons, Engine: "pdf:ocr-layer"}, suspects

	case sig.Chars > 0 && sig.Chars < opt.MinCharsPerPage && sig.ImageOps > 0:
		reasons = append(reasons, fmt.Sprintf("sparse text layer (%d chars) with %d images", sig.Chars, sig.ImageOps))
		return sig, emit.Route{Decision: OCRSystem, Confidence: 0.85, Reasons: reasons, Engine: "system-ocr"}, suspects

	case sig.ImageOps > 0 && float64(sig.Chars) < float64(opt.MinCharsPerPage)*0.7:
		reasons = append(reasons, fmt.Sprintf("%d image XObjects, %d chars", sig.ImageOps, sig.Chars))
		return sig, emit.Route{Decision: OCRSystem, Confidence: 0.8, Reasons: reasons, Engine: "system-ocr"}, suspects

	case sig.GarbageRatio >= 0.08 || unmappedShare(sig) >= 0.35:
		msg := fmt.Sprintf("text layer broken: garbage %.2f, unmapped %d/%d", sig.GarbageRatio, sig.Unmapped, sig.Glyphs)
		reasons = append(reasons, msg)
		suspects = append(suspects, emit.Suspect{Reason: "broken_encoding", Detail: msg, Suggestion: "enhance"})
		if opt.ModelAvailable {
			return sig, emit.Route{Decision: Enhance, Confidence: 0.7, Reasons: reasons, Engine: "model"}, suspects
		}
		return sig, emit.Route{Decision: OCRSystem, Confidence: 0.6, Reasons: reasons, Engine: "system-ocr"}, suspects

	default:
		reasons = append(reasons, "no text layer and no images detected (blank page?)")
		suspects = append(suspects, emit.Suspect{Reason: "empty_page", Detail: "page has neither text nor images", Suggestion: "review"})
		return sig, emit.Route{Decision: OCRSystem, Confidence: 0.5, Reasons: reasons, Engine: "system-ocr"}, suspects
	}
}

func unmappedShare(s emit.Signals) float64 {
	if s.Glyphs == 0 {
		return 0
	}
	return float64(s.Unmapped) / float64(s.Glyphs)
}

// GarbageRatio estimates the share of characters that look like decoding junk.
func GarbageRatio(p *content.Page) float64 {
	total, bad := 0, 0
	var prev rune
	run := 0
	for _, g := range p.Glyphs {
		if g.Invisible || g.S == "" {
			continue
		}
		for _, r := range g.S {
			total++
			if isGarbage(r) {
				bad++
			}
			if r == prev && (isPunct(r) || unicode.IsSymbol(r)) {
				run++
				if run >= 4 {
					bad++
				}
			} else {
				run = 0
			}
			prev = r
		}
	}
	if total == 0 {
		return 0
	}
	return float64(bad) / float64(total)
}

func isGarbage(r rune) bool {
	if r == 0xFFFD || r == 0x25A1 || r == 0x25AF {
		return true // replacement char, white square (common glyph fallback)
	}
	if r < 0x20 && r != '\n' && r != '\t' {
		return true
	}
	if r >= 0xE000 && r <= 0xF8FF {
		return true // private use area
	}
	if r >= 0xD800 && r <= 0xDFFF {
		return true
	}
	return false
}

func isPunct(r rune) bool {
	return strings.ContainsRune("<>?_/\\|~^`", r)
}

// Summary compresses per-page decisions into a document-level type.
func Summary(pages []emit.Page) string {
	text, scan := 0, 0
	for _, p := range pages {
		switch p.Route.Decision {
		case Extract:
			text++
		default:
			scan++
		}
	}
	switch {
	case text > 0 && scan == 0:
		return "text"
	case scan > 0 && text == 0:
		return "scanned"
	case text > 0 && scan > 0:
		return "mixed"
	}
	return "empty"
}
