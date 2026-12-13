package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/layout"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

type dumpLine struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	Size float64 `json:"size"`
	Bold bool    `json:"bold"`
	Text string  `json:"text"`
}

type dumpPage struct {
	Number int        `json:"page"`
	Width  float64    `json:"width"`
	Height float64    `json:"height"`
	Lines  []dumpLine `json:"lines"` // split lines (column-safe)
	Rows   []dumpLine `json:"rows"`  // unsplit visual rows
	Frags  []dumpLine `json:"frags"` // fragments (word-level, smallest unit)
}

// dumpLines writes every visual line with geometry as JSON (for offline spikes).
func dumpLines(path, out string) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	var pages []dumpPage
	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return err
		}
		raw := content.Interpret(pg.Content, pg)
		lp := layout.Build(raw.Glyphs, nil, pg.Width, pg.Height)
		dp := dumpPage{Number: i, Width: pg.Width, Height: pg.Height}
		for _, r := range lp.Rows {
			dp.Rows = append(dp.Rows, dumpLine{
				X: r.X, Y: r.Y, W: r.W, H: r.H, Size: r.Size, Bold: r.Bold, Text: r.Text(),
			})
		}
		for _, b := range lp.Blocks {
			for _, r := range b.Lines {
				dp.Lines = append(dp.Lines, dumpLine{
					X: r.X, Y: r.Y, W: r.W, H: r.H, Size: r.Size, Bold: r.Bold, Text: r.Text(),
				})
			}
		}
		for _, r := range lp.Rows {
			for _, f := range r.Frags {
				dp.Frags = append(dp.Frags, dumpLine{
					X: f.X, Y: f.Y, W: f.W, H: f.H, Size: f.Size, Bold: f.Bold, Text: f.Text,
				})
			}
		}
		pages = append(pages, dp)
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	if err := enc.Encode(pages); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "dumped %d pages to %s\n", len(pages), out)
	return nil
}
