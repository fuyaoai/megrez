// Package slanet turns SLANet_plus structure tokens into HTML tables, filling
// each cell with text taken from the PDF text layer (no OCR model needed).
package slanet

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fuyaoai/megrez/internal/content"
)

// Box is one layout region detected by the layout model.
type Box struct {
	Label string     `json:"label"`
	Box   [4]float64 `json:"box"`
	Score float64    `json:"score"`
}

// Table is one recognised table: structure tokens plus cell polygons.
type Table struct {
	BBox   [4]float64   `json:"bbox"`
	Tokens []string     `json:"tokens"`
	Cells  [][4]float64 `json:"cells"`
	Score  float64      `json:"score"`
}

type request struct {
	PDF    string  `json:"pdf"`
	Page   int     `json:"page"`
	Scale  float64 `json:"scale"`
	Layout string  `json:"layout,omitempty"`
}

type response struct {
	Tables []Table `json:"tables"`
	Boxes  []Box   `json:"boxes"`
	Sec    float64 `json:"sec"`
	Error  string  `json:"error"`
}

// Page is everything the layout backend found on one page.
type Page struct {
	Tables []Table
	Boxes  []Box
}

// Client is the Python daemon.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

// Start launches the daemon.
func Start(python, script string) (*Client, error) {
	cmd := exec.Command(python, script)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Client{cmd: cmd, stdin: in, stdout: bufio.NewReaderSize(out, 1<<20)}, nil
}

// Recognize returns the tables on one page.
func (c *Client) Recognize(pdf string, page int, timeout time.Duration) ([]Table, error) {
	p, err := c.RecognizePage(pdf, page, timeout, "")
	return p.Tables, err
}

// RecognizePage returns tables and layout regions for one page. layout selects
// the layout model ("PP-DocLayout-M" by default, "PP-DocLayout-L" for pages that
// look like they carry a table).
func (c *Client) RecognizePage(pdf string, page int, timeout time.Duration, layout string) (Page, error) {
	req, _ := json.Marshal(request{PDF: pdf, Page: page, Scale: 2.0, Layout: layout})
	if _, err := c.stdin.Write(append(req, '\n')); err != nil {
		return Page{}, err
	}
	type result struct {
		resp response
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := c.stdout.ReadBytes('\n')
		if err != nil {
			ch <- result{err: err}
			return
		}
		var r response
		if err := json.Unmarshal(line, &r); err != nil {
			ch <- result{err: err}
			return
		}
		ch <- result{resp: r}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return Page{}, r.err
		}
		if r.resp.Error != "" {
			return Page{}, fmt.Errorf("slanet backend: %s", r.resp.Error)
		}
		return Page{Tables: r.resp.Tables, Boxes: r.resp.Boxes}, nil
	case <-time.After(timeout):
		return Page{}, fmt.Errorf("slanet backend timeout after %s", timeout)
	}
}

// Close stops the daemon.
func (c *Client) Close() {
	if c.stdin != nil {
		_, _ = c.stdin.Write([]byte("{\"cmd\":\"quit\"}\n"))
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
}

type cell struct {
	rowspan, colspan int
	box              [4]float64
	text             string
}

// BuildHTML renders the table as HTML, filling cells from glyphs (PDF user
// space, origin bottom-left).
func BuildHTML(t Table, glyphs []content.Glyph, pageH float64) string {
	grid, ok := parseGrid(t)
	if !ok {
		return ""
	}
	for _, row := range grid {
		for _, c := range row {
			if c != nil && c.text == "" {
				c.text = textInBox(glyphs, c.box, pageH)
			}
		}
	}
	var b strings.Builder
	b.WriteString("<table>")
	for _, row := range grid {
		b.WriteString("<tr>")
		for _, c := range row {
			if c == nil {
				continue
			}
			b.WriteString("<td")
			if c.colspan > 1 {
				fmt.Fprintf(&b, " colspan=\"%d\"", c.colspan)
			}
			if c.rowspan > 1 {
				fmt.Fprintf(&b, " rowspan=\"%d\"", c.rowspan)
			}
			b.WriteString(">")
			b.WriteString(escape(c.text))
			b.WriteString("</td>")
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</table>")
	return b.String()
}

// parseGrid walks the token stream and places each <td> into the grid, honouring
// rowspan/colspan. Cell polygons arrive in token order.
func parseGrid(t Table) ([][]*cell, bool) {
	if len(t.Tokens) == 0 {
		return nil, false
	}
	ci := 0
	var grid [][]*cell
	var cur []*cell
	inRow := false
	flush := func() {
		if inRow {
			grid = append(grid, cur)
			cur = nil
			inRow = false
		}
	}
	for _, tok := range t.Tokens {
		low := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(low, "<tr"):
			flush()
			inRow = true
		case strings.HasPrefix(low, "</tr"):
			flush()
		case strings.HasPrefix(low, "<td") || strings.HasPrefix(low, "<th"):
			if !inRow {
				inRow = true
			}
			c := &cell{rowspan: 1, colspan: 1}
			if v := attr(low, "colspan"); v > 0 {
				c.colspan = v
			}
			if v := attr(low, "rowspan"); v > 0 {
				c.rowspan = v
			}
			if ci < len(t.Cells) {
				c.box = t.Cells[ci]
			}
			ci++
			cur = append(cur, c)
		}
	}
	flush()
	if len(grid) == 0 {
		return nil, false
	}
	// expand spans into a rectangular grid
	rows := len(grid)
	cols := 0
	for _, r := range grid {
		n := 0
		for _, c := range r {
			n += c.colspan
		}
		if n > cols {
			cols = n
		}
	}
	if cols == 0 || rows == 0 {
		return nil, false
	}
	out := make([][]*cell, rows)
	occupied := make([][]bool, rows)
	for i := range out {
		out[i] = make([]*cell, cols)
		occupied[i] = make([]bool, cols)
	}
	for r, row := range grid {
		col := 0
		for _, c := range row {
			for col < cols && occupied[r][col] {
				col++
			}
			if col >= cols {
				break
			}
			for dr := 0; dr < c.rowspan && r+dr < rows; dr++ {
				for dc := 0; dc < c.colspan && col+dc < cols; dc++ {
					occupied[r+dr][col+dc] = true
				}
			}
			out[r][col] = c
			col += c.colspan
		}
	}
	return out, true
}

func attr(tok, name string) int {
	i := strings.Index(tok, name)
	if i < 0 {
		return 0
	}
	rest := tok[i+len(name):]
	j := strings.IndexAny(rest, "\"'")
	if j < 0 {
		return 0
	}
	rest = rest[j+1:]
	k := strings.IndexAny(rest, "\"'")
	if k < 0 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(rest[:k]))
	return n
}

// textInBox collects glyphs whose centre falls inside the cell box. The box
// comes from the image (origin top-left, points), glyphs use PDF user space.
func textInBox(glyphs []content.Glyph, box [4]float64, pageH float64) string {
	if box == [4]float64{} || pageH <= 0 {
		return ""
	}
	y1 := pageH - box[3]
	y2 := pageH - box[1]
	type item struct {
		x, y float64
		s    string
	}
	var items []item
	for _, g := range glyphs {
		if g.Invisible || g.S == "" {
			continue
		}
		cx := g.X + g.W/2
		cy := g.Y + g.H/2
		if cx >= box[0]-1 && cx <= box[2]+1 && cy >= y1-1 && cy <= y2+1 {
			items = append(items, item{g.X, g.Y, g.S})
		}
	}
	if len(items) == 0 {
		return ""
	}
	sort.SliceStable(items, func(i, j int) bool {
		if math.Abs(items[i].y-items[j].y) > 2 {
			return items[i].y > items[j].y
		}
		return items[i].x < items[j].x
	})
	var b strings.Builder
	var lastY float64 = math.Inf(1)
	for _, it := range items {
		if !math.IsInf(lastY, 1) {
			if math.Abs(it.y-lastY) > 2 {
				b.WriteByte(' ')
			}
		}
		b.WriteString(it.s)
		lastY = it.y
	}
	return strings.TrimSpace(b.String())
}

func escape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "&#124;")
	return r.Replace(s)
}
