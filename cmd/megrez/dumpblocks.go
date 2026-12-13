package main

import (
	"encoding/json"
	"os"

	"github.com/fuyaoai/megrez/internal/content"
	"github.com/fuyaoai/megrez/internal/layout"
	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

type dumpBlock struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	Size float64 `json:"size"`
	Bold bool    `json:"bold"`
	Kind string  `json:"kind"`
	Text string  `json:"text"`
}

type dumpBlockPage struct {
	Page   int          `json:"page"`
	Width  float64      `json:"width"`
	Height float64      `json:"height"`
	Blocks []dumpBlock  `json:"blocks"`
	Tables [][4]float64 `json:"tables"`
}

// dumpBlocks writes every layout block (with geometry) as JSON, for offline
// experiments that combine our blocks with a layout model's labels.
func dumpBlocks(path, out string) error {
	doc, err := pdfdoc.Open(path)
	if err != nil {
		return err
	}
	var pages []dumpBlockPage
	for i := 1; i <= doc.PageCount(); i++ {
		pg, err := doc.LoadPage(i)
		if err != nil {
			return err
		}
		raw := content.Interpret(pg.Content, pg)
		lp := layout.Build(raw.Glyphs, nil, pg.Width, pg.Height)
		dp := dumpBlockPage{Page: i, Width: pg.Width, Height: pg.Height}
		for _, b := range lp.Blocks {
			db := dumpBlock{X: b.X, Y: b.Y, W: b.W, H: b.H, Kind: b.Kind, Text: b.Text()}
			if len(b.Lines) > 0 {
				db.Size = b.Lines[0].Size
				db.Bold = b.Lines[0].Bold
			}
			dp.Blocks = append(dp.Blocks, db)
		}
		for _, t := range lp.Tables {
			dp.Tables = append(dp.Tables, [4]float64{t.X, t.Y, t.W, t.H})
		}
		pages = append(pages, dp)
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(pages)
}
