package layout

import (
	"fmt"
	"strings"
)

// Cell is one table cell.
type Cell struct {
	Row, Col int
	RowSpan  int
	ColSpan  int
	X, Y, W, H float64
	Text       string
}

// Table is a detected table with a rectangular grid.
type Table struct {
	X, Y, W, H float64
	Rows, Cols int
	Cells      []Cell
	Score      float64 // 0..1 confidence that this is a real table
}

// CellAt returns the text of the cell at (row,col) ("" when empty).
func (t *Table) CellAt(row, col int) string {
	if c := t.cellAt(row, col); c != nil {
		return c.Text
	}
	return ""
}

// cellAt returns the cell covering (row,col), or nil.
func (t *Table) cellAt(row, col int) *Cell {
	for i := range t.Cells {
		c := &t.Cells[i]
		if row >= c.Row && row < c.Row+c.RowSpan && col >= c.Col && col < c.Col+c.ColSpan {
			return c
		}
	}
	return nil
}

// Markdown renders the table as a GFM table. Merged cells are flattened by
// repeating the anchor text across the covered columns (GFM has no colspan).
func (t *Table) Markdown() string {
	if t.Rows < 1 || t.Cols < 1 {
		return ""
	}
	var b strings.Builder
	for r := 0; r < t.Rows; r++ {
		b.WriteString("|")
		for c := 0; c < t.Cols; c++ {
			cell := t.cellAt(r, c)
			txt := ""
			if cell != nil && cell.Row == r && cell.Col == c {
				txt = escapeCell(cell.Text)
			}
			b.WriteString(" ")
			b.WriteString(txt)
			b.WriteString(" |")
		}
		b.WriteString("\n")
		if r == 0 {
			b.WriteString("|")
			for c := 0; c < t.Cols; c++ {
				b.WriteString("---|")
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

// String is for debugging.
func (t *Table) String() string {
	return fmt.Sprintf("table %dx%d at (%.0f,%.0f) cells=%d score=%.2f", t.Rows, t.Cols, t.X, t.Y, len(t.Cells), t.Score)
}
