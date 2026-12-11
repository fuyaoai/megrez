package route

import (
	"testing"

	"github.com/fuyao/docvision/internal/content"
)

func page(chars, inv, unmapped int, ops map[string]int) *content.Page {
	p := &content.Page{Chars: chars, InvChars: inv, Unmapped: unmapped, OpCounts: ops}
	for i := 0; i < chars+inv; i++ {
		p.Glyphs = append(p.Glyphs, content.Glyph{S: "字", Invisible: i >= chars})
	}
	for i := 0; i < unmapped; i++ {
		p.Glyphs = append(p.Glyphs, content.Glyph{Code: 1})
	}
	return p
}

func TestDecideTextLayer(t *testing.T) {
	p := page(1200, 0, 0, map[string]int{"Tj": 300})
	_, r, _ := Decide(p, 595, 842, DefaultOptions())
	if r.Decision != Extract {
		t.Fatalf("healthy text layer should extract, got %s (%v)", r.Decision, r.Reasons)
	}
}

func TestDecideScanned(t *testing.T) {
	p := page(0, 0, 0, map[string]int{"Do": 3})
	_, r, _ := Decide(p, 595, 842, DefaultOptions())
	if r.Decision != OCRSystem {
		t.Fatalf("image-only page should use system OCR, got %s", r.Decision)
	}
}

func TestDecideEmbeddedOCRLayer(t *testing.T) {
	p := page(0, 800, 0, map[string]int{"Do": 1})
	_, r, sus := Decide(p, 595, 842, DefaultOptions())
	if r.Decision != Extract || r.Engine != "pdf:ocr-layer" {
		t.Fatalf("double-layer PDF should extract the OCR layer, got %s/%s", r.Decision, r.Engine)
	}
	if len(sus) == 0 || sus[0].Reason != "embedded_ocr_layer" {
		t.Fatalf("expected embedded_ocr_layer suspect, got %+v", sus)
	}
}

func TestDecideBrokenEncoding(t *testing.T) {
	p := page(500, 0, 400, map[string]int{"Tj": 100})
	opt := DefaultOptions()
	opt.ModelAvailable = true
	_, r, sus := Decide(p, 595, 842, opt)
	if r.Decision != Enhance {
		t.Fatalf("broken encoding with model available should enhance, got %s", r.Decision)
	}
	if len(sus) == 0 || sus[0].Reason != "broken_encoding" {
		t.Fatalf("expected broken_encoding suspect, got %+v", sus)
	}
}
