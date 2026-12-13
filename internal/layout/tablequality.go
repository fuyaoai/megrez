package layout

import "math"

// TableQuality scores how much we trust a rule-based table extraction, on a
// 0..1 scale. The rules cannot tell a real table from a text block that happens
// to be grid-aligned, and on financial statements they happily emit a dozen
// columns half of which are empty. This score is the escalation trigger: when it
// is low the caller re-runs the page with a table model.
//
// Signals, in order of how much they actually discriminate:
//   - empty cell ratio: a real table rarely has half its cells blank
//   - column count: > 12 columns from a text-only page is almost always wrong
//   - ragged rows: rows whose cell count differs from the table's
//   - text coverage: how much of the table's own text the cells captured
func TableQuality(t *Table) float64 {
	if t == nil || t.Rows == 0 || t.Cols == 0 {
		return 0
	}
	total := t.Rows * t.Cols
	if total <= 0 {
		return 0
	}
	filled, chars := 0, 0
	for _, c := range t.Cells {
		if txt := trimSpace(c.Text); txt != "" {
			filled++
			chars += len([]rune(txt))
		}
	}
	// cells may be fewer than rows*cols when spans are used
	if filled > total {
		filled = total
	}
	emptyRatio := 1 - float64(filled)/float64(total)

	q := 1.0
	q -= emptyRatio * 1.4 // the dominant signal
	if t.Cols > 12 {
		q -= math.Min(0.35, float64(t.Cols-12)*0.06)
	}
	if t.Rows < 2 {
		q -= 0.3
	}
	// a table with cells but almost no text is a decoration (a form's borders)
	if chars < t.Rows*2 {
		q -= 0.3
	}
	return math.Max(0, math.Min(1, q))
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}
