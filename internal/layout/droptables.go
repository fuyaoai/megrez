package layout

import "strings"

// DropTableLines removes the lines whose text was consumed by a table model.
// Working at line level matters: a caption or a "Source: …" note often shares a
// block with the table body, and dropping the whole block loses it.
func DropTableLines(p *Page, htmls []string) int {
	if len(htmls) == 0 || len(p.Blocks) == 0 {
		return 0
	}
	norm := make([]string, len(htmls))
	for i, h := range htmls {
		norm[i] = squash(h)
	}
	dropped := 0
	var out []Block
	for _, b := range p.Blocks {
		var cur []Line
		flush := func() {
			if len(cur) > 0 {
				nb := makeBlock(cur)
				nb.Level = b.Level // keep the layout model's title label
				nb.Kind = b.Kind
				out = append(out, nb)
			}
			cur = nil
		}
		for _, l := range b.Lines {
			t := squash(l.Text())
			used := false
			if t != "" {
				for _, h := range norm {
					if strings.Contains(h, t) {
						used = true
						break
					}
				}
			}
			if used {
				flush()
				dropped++
				continue
			}
			cur = append(cur, l)
		}
		flush()
	}
	p.Blocks = out
	return dropped
}

// squash removes whitespace and tags so a line can be looked up inside HTML.
func squash(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '\u00a0':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
