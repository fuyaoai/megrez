package main

import (
	"testing"

	"github.com/fuyaoai/megrez/internal/ocr"
)

// A scanned page has no glyphs, only OCR lines. Without this conversion the
// table model places no text and every cell of a scanned table comes out empty.
func TestGlyphsFromOCR(t *testing.T) {
	lines := []ocr.Line{
		{Text: "事项", X: 10, Y: 700, W: 40, H: 12},
		{Text: "  ", X: 0, Y: 0, W: 1, H: 1}, // blank lines must not become glyphs
		{Text: "是或否", X: 200, Y: 700, W: 45, H: 12},
	}
	g := glyphsFromOCR(lines)
	if len(g) != 2 {
		t.Fatalf("got %d glyphs, want 2", len(g))
	}
	if g[0].S != "事项" || g[0].X != 10 || g[0].Y != 700 || g[0].W != 40 {
		t.Errorf("first glyph lost geometry: %+v", g[0])
	}
	if g[1].S != "是或否" {
		t.Errorf("second glyph = %q", g[1].S)
	}
}

func TestGlyphsFromOCREmpty(t *testing.T) {
	if g := glyphsFromOCR(nil); len(g) != 0 {
		t.Errorf("nil input produced %d glyphs", len(g))
	}
}
