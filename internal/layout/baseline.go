package layout

import "sort"

// GroupRowsByBaseline merges lines that sit on the same visual row into a single
// Line carrying several fragments.
//
// OCR hands back one box per text block, so a table row arrives as N separate
// lines each holding a single fragment. Column-alignment detection looks for
// fragments sharing an x anchor across rows, which never happens in that shape.
// Regrouping restores the "one row, many cells" view the detector expects.
func GroupRowsByBaseline(lines []Line, tol float64) []Line {
	if len(lines) == 0 {
		return nil
	}
	rows := make([]Line, 0, len(lines))
	for _, l := range lines {
		cy := l.Y + l.H/2
		placed := false
		for i := range rows {
			rcy := rows[i].Y + rows[i].H/2
			if abs(rcy-cy) <= tol {
				rows[i].Frags = append(rows[i].Frags, l.Frags...)
				placeFragRow(&rows[i])
				placed = true
				break
			}
		}
		if !placed {
			n := l
			rows = append(rows, n)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Y > rows[j].Y })
	return rows
}

// placeFragRow keeps the row's geometry consistent with the widest extent of its
// fragments, so downstream code can treat a regrouped row like a normal line.
func placeFragRow(r *Line) {
	sort.SliceStable(r.Frags, func(i, j int) bool { return r.Frags[i].X < r.Frags[j].X })
	minX := r.Frags[0].X
	maxX, maxH := minX, r.Frags[0].H
	for _, f := range r.Frags {
		if f.X+f.W > maxX {
			maxX = f.X + f.W
		}
		if f.H > maxH {
			maxH = f.H
		}
	}
	r.X, r.W, r.H = minX, maxX-minX, maxH
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// DebugRows is a temporary probe used while wiring OCR table detection.
func DebugRows(rows []Line) (n, multi int) {
	for _, r := range rows {
		if len(r.Frags) > 1 {
			multi++
		}
	}
	return len(rows), multi
}
