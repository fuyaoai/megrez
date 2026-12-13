package main

import (
	"encoding/json"
	"os"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

type streamGlyph struct {
	S    string  `json:"s"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	Size float64 `json:"size"`
}

type streamPage struct {
	Page   int           `json:"page"`
	Width  float64       `json:"width"`
	Height float64       `json:"height"`
	Glyphs []streamGlyph `json:"glyphs"` // content-stream order, unchanged
}

// dumpStream writes glyphs in content-stream order. Producers (LaTeX, Word,
// InDesign) usually emit text in reading order, which is a strong prior that
// geometry alone cannot recover.
func dumpStream(path, out string) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	var pages []streamPage
	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return err
		}
		raw := content.Interpret(pg.Content, pg)
		sp := streamPage{Page: i, Width: pg.Width, Height: pg.Height}
		for _, g := range raw.Glyphs {
			if g.Invisible || g.S == "" {
				continue
			}
			sp.Glyphs = append(sp.Glyphs, streamGlyph{S: g.S, X: g.X, Y: g.Y, W: g.W, Size: g.Size})
		}
		pages = append(pages, sp)
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(pages)
}
