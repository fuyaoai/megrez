package main

import (
	"fmt"
	"os"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/layout"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

// debugLines prints line fragments with geometry (MEGREZ_DEBUG=1).
func debugLines(path string, page int) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	pg, err := doc.LoadPage(page)
	if err != nil {
		return err
	}
	raw := content.Interpret(pg.Content, pg)
	for i, g := range raw.Glyphs {
		if i >= 30 {
			break
		}
		fmt.Printf("g %q x=%.2f w=%.2f size=%.2f font=%s\n", g.S, g.X, g.W, g.Size, g.Font)
	}
	lp := layout.Build(raw.Glyphs, nil, pg.Width, pg.Height)
	for bi, b := range lp.Blocks {
		fmt.Printf("block %d  x=%.1f y=%.1f w=%.1f h=%.1f\n", bi, b.X, b.Y, b.W, b.H)
		for _, l := range b.Lines {
			fmt.Printf("  line size=%.1f text=%q\n", l.Size, l.Text())
			for _, f := range l.Frags {
				fmt.Printf("    frag x=%.1f w=%.1f gap=%.2f size=%.1f %q\n", f.X, f.W, f.Gap, f.Size, f.Text)
				if len(f.Text) > 40 {
					fmt.Printf("    (long fragment)\n")
				}
			}
		}
	}
	_ = os.Stdout
	return nil
}
