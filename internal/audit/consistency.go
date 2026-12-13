package audit

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fuyaoai/megrez/internal/emit"
	"github.com/fuyaoai/megrez/internal/layout"
)

// totalRowMarkers identify a row that should equal the sum of the rows above it.
// Kept short and unambiguous on purpose: a false positive here would accuse a
// correct document of being wrong, which is worse than missing one.
var totalRowMarkers = []string{"合计", "总计", "小计", "合 计", "总 计", "total", "sum", "subtotal"}

// fromSelfConsistency checks the arithmetic a table claims about itself.
//
// This is the one detector that needs no model and no reference text: a totals
// row either equals the sum of the column above it or it does not. A wrong digit
// in a financial statement is the failure mode that hurts most, and every OCR
// engine can produce it silently.
func fromSelfConsistency(p *layout.Page) []emit.Suspect {
	var out []emit.Suspect
	for i := range p.Tables {
		t := &p.Tables[i]
		if t.Rows < 3 || t.Cols < 2 {
			continue
		}
		// Checking the arithmetic of a table we already know is mis-segmented
		// produces false accusations: the rows no longer line up, so the sum
		// "disagrees" while the document is perfectly correct.
		if layout.TableQuality(t) < 0.6 {
			continue
		}
		totalRow := -1
		for r := 0; r < t.Rows; r++ {
			label := strings.ToLower(strings.TrimSpace(t.CellAt(r, 0)))
			for _, m := range totalRowMarkers {
				if strings.Contains(label, m) {
					totalRow = r
					break
				}
			}
			if totalRow >= 0 {
				break
			}
		}
		if totalRow < 1 {
			continue
		}
		var mismatches []colMismatch
		for c := 1; c < t.Cols; c++ {
			want, ok := parseAmount(t.CellAt(totalRow, c))
			if !ok || want == 0 {
				continue
			}
			var sum float64
			counted := 0
			for r := 0; r < totalRow; r++ {
				label := strings.TrimSpace(t.CellAt(r, 0))
				if isSubtotalLabel(label) {
					continue // a nested subtotal would be double counted
				}
				if v, ok := parseAmount(t.CellAt(r, c)); ok {
					sum += v
					counted++
				}
			}
			if counted < 2 {
				continue
			}
			diff := math.Abs(sum - want)
			rel := diff / math.Max(math.Abs(want), 1)
			if rel <= 0.005 {
				continue // rounding noise, not a defect
			}
			mismatches = append(mismatches, colMismatch{
				col: c, want: want, sum: sum, diff: diff, rel: rel, counted: counted,
			})
		}
		if len(mismatches) == 0 {
			continue
		}
		// If two columns disagree by the same amount, the arithmetic is not what
		// is broken — the rows are mis-aligned (a cell landed one column over), so
		// the right finding is "this table is mis-segmented", not "the total is
		// wrong". Accusing a correct document is worse than staying silent.
		if sameOffset(mismatches) {
			out = append(out, emit.Suspect{
				Kind: "table_quality", Severity: 0.7, Fixable: LayerL2,
				BBox:   [4]float64{t.X, t.Y, t.W, t.H},
				Reason: "columns_shifted",
				Detail: fmt.Sprintf("%d columns disagree with the total by the same amount (%.2f): rows are mis-aligned, not the arithmetic",
					len(mismatches), mismatches[0].diff),
				Suggestion: "enhance",
			})
			continue
		}
		for _, m := range mismatches {
			out = append(out, emit.Suspect{
				Kind: "inconsistent", Severity: math.Min(1, 0.5+m.rel*2), Fixable: LayerL2,
				BBox:   [4]float64{t.X, t.Y, t.W, t.H},
				Reason: "total_mismatch",
				Detail: fmt.Sprintf("row %d column %d says %.2f but the %d rows above sum to %.2f (off by %.2f)",
					totalRow+1, m.col+1, m.want, m.counted, m.sum, m.diff),
				// No amount of re-recognition can tell which side is right; the
				// numbers have to be checked against the source.
				Suggestion: "review",
			})
		}
	}
	return out
}

func isSubtotalLabel(s string) bool {
	s = strings.ToLower(s)
	for _, m := range totalRowMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// parseAmount reads a number the way financial tables print it: thousands
// separators, full-width digits, accounting negatives in parentheses, dashes for
// zero, and a trailing unit.
func parseAmount(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	switch s {
	case "-", "—", "－", "--", "N/A", "n/a":
		return 0, true
	}
	negative := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		negative = true
		s = s[1 : len(s)-1]
	}
	// full-width digits and punctuation → ASCII
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '０' && r <= '９':
			b.WriteRune(r - '０' + '0')
		case r == '．':
			b.WriteByte('.')
		case r == '－' || r == '−':
			b.WriteByte('-')
		case r == '，' || r == ',' || r == ' ' || r == '\u00a0':
			// thousands separator, drop
		case (r >= '0' && r <= '9') || r == '.' || r == '-':
			b.WriteRune(r)
		case r == '%' :
			// percentages are not additive
			return 0, false
		default:
			// letters, units, currency symbols: not a plain number
			return 0, false
		}
	}
	cleaned := b.String()
	if cleaned == "" || cleaned == "-" {
		return 0, false
	}
	v, err := strconv.ParseFloat(cleaned, 64)
	if err != nil {
		return 0, false
	}
	if negative {
		v = -v
	}
	return v, true
}

type colMismatch struct {
	col, counted int
	want, sum    float64
	diff, rel    float64
}

// sameOffset reports whether every mismatch has the same absolute difference.
func sameOffset(ms []colMismatch) bool {
	if len(ms) < 2 {
		return false
	}
	first := ms[0].diff
	for _, m := range ms[1:] {
		if math.Abs(m.diff-first) > 0.01 {
			return false
		}
	}
	return true
}
