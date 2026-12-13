package content

import (
	"math"
	"strings"

	"github.com/fuyaoai/megrez/internal/pdfdoc"
)

// Matrix is a PDF affine matrix [a b c d e f].
type Matrix [6]float64

// Identity matrix.
var Identity = Matrix{1, 0, 0, 1, 0, 0}

// Mul returns m1 × m2 (points are row vectors, as in PDF).
func (m1 Matrix) Mul(m2 Matrix) Matrix {
	return Matrix{
		m1[0]*m2[0] + m1[1]*m2[2],
		m1[0]*m2[1] + m1[1]*m2[3],
		m1[2]*m2[0] + m1[3]*m2[2],
		m1[2]*m2[1] + m1[3]*m2[3],
		m1[4]*m2[0] + m1[5]*m2[2] + m2[4],
		m1[4]*m2[1] + m1[5]*m2[3] + m2[5],
	}
}

// Apply transforms a point.
func (m Matrix) Apply(x, y float64) (float64, float64) {
	return x*m[0] + y*m[2] + m[4], x*m[1] + y*m[3] + m[5]
}

// Glyph is one shown character (a code unit, not a byte).
type Glyph struct {
	S         string  // decoded text (may be empty when unmappable)
	X, Y      float64 // baseline origin, PDF user space
	W, H      float64 // advance width and font size (cap height proxy)
	Size      float64
	Font      string
	Bold      bool
	Invisible bool // render mode 3/7 (OCR text layer)
	Code      uint32
}

// Segment is a straight stroked line.
type Segment struct{ X1, Y1, X2, Y2, W float64 }

// Rect is an axis-aligned box.
type Rect struct{ X, Y, W, H float64 }

// ImageBox is a placed image.
type ImageBox struct{ X, Y, W, H float64 }

// Page is everything extracted from one content stream.
type Page struct {
	Glyphs    []Glyph
	Segments  []Segment
	Rects     []Rect
	Images    []ImageBox
	Chars     int // visible decoded characters
	InvChars  int // invisible (OCR layer) characters
	RawOps    int
	Unmapped  int // codes with no unicode mapping
	OpCounts  map[string]int
	Truncated bool
}

type gstate struct {
	ctm                    Matrix
	lineWidth              float64
	font                   *pdfdoc.Font
	size, charSp, wordSp   float64
	hscale, leading, rise  float64
	render                 int
}

// Interpret walks a content stream and collects text, lines and images.
func Interpret(stream []byte, page *pdfdoc.Page) *Page {
	p := &Page{OpCounts: map[string]int{}}
	fonts := make(map[string]*pdfdoc.Font, len(page.Fonts))
	for i := range page.Fonts {
		fonts[page.Fonts[i].Name] = &page.Fonts[i]
	}
	st := &interp{lex: NewLexer(stream), out: p, fonts: fonts, page: page}
	st.st.gstate = gstate{ctm: Identity, lineWidth: 1, size: 12, hscale: 1}
	st.st.tm = Identity
	st.st.tlm = Identity
	st.run()
	return p
}

const maxXObjectDepth = 8

type glyphKey struct {
	x, y int // quarter-point grid
	s    string
}

type interp struct {
	lex   *Lexer
	out   *Page
	fonts map[string]*pdfdoc.Font
	page  *pdfdoc.Page
	depth int
	// visiting guards against self-referencing Form XObjects: a form that
	// draws itself would otherwise multiply the text exponentially.
	visiting map[string]bool
	seen     map[glyphKey]struct{}
	penState
	st    struct {
		gstate
		tm, tlm Matrix
	}
	stack   []gstate
	operand []Token
}

func (it *interp) run() {
	for {
		tok := it.lex.Next()
		if tok.Kind == KEOF {
			return
		}
		if tok.Kind == KOp {
			op := string(tok.Str)
			it.out.RawOps++
			it.out.OpCounts[op]++
			it.op(op)
			it.operand = it.operand[:0]
			continue
		}
		it.operand = append(it.operand, tok)
		if len(it.operand) > 64 {
			it.operand = it.operand[len(it.operand)-64:]
		}
		// guard against pathological files
		if it.out.RawOps > 5_000_000 {
			it.out.Truncated = true
			return
		}
	}
}

func (it *interp) num(i int) (float64, bool) {
	if i < 0 || i >= len(it.operand) {
		return 0, false
	}
	t := it.operand[i]
	if t.Kind != KNumber {
		return 0, false
	}
	return t.Num, true
}

func (it *interp) op(op string) {
	switch op {
	case "q":
		it.stack = append(it.stack, it.st.gstate)
	case "Q":
		if n := len(it.stack); n > 0 {
			it.st.gstate = it.stack[n-1]
			it.stack = it.stack[:n-1]
		}
	case "cm":
		if len(it.operand) >= 6 {
			m := Matrix{0, 0, 0, 0, 0, 0}
			for i := 0; i < 6; i++ {
				v, _ := it.num(i)
				m[i] = v
			}
			it.st.ctm = m.Mul(it.st.ctm)
		}
	case "w":
		if v, ok := it.num(0); ok {
			it.st.lineWidth = v
		}
	case "BT":
		it.st.tm = Identity
		it.st.tlm = Identity
	case "ET":
	case "Tf":
		if len(it.operand) >= 2 && it.operand[0].Kind == KName {
			name := string(it.operand[0].Str)
			if f, ok := it.fonts[name]; ok {
				it.st.font = f
			} else {
				it.st.font = nil
			}
			if v, ok := it.num(1); ok {
				it.st.size = math.Abs(v)
			}
		}
	case "Td":
		tx, _ := it.num(0)
		ty, _ := it.num(1)
		it.st.tlm = Matrix{1, 0, 0, 1, tx, ty}.Mul(it.st.tlm)
		it.st.tm = it.st.tlm
	case "TD":
		tx, _ := it.num(0)
		ty, _ := it.num(1)
		it.st.leading = -ty
		it.st.tlm = Matrix{1, 0, 0, 1, tx, ty}.Mul(it.st.tlm)
		it.st.tm = it.st.tlm
	case "Tm":
		if len(it.operand) >= 6 {
			m := Matrix{0, 0, 0, 0, 0, 0}
			for i := 0; i < 6; i++ {
				v, _ := it.num(i)
				m[i] = v
			}
			it.st.tm = m
			it.st.tlm = m
		}
	case "T*":
		it.st.tlm = Matrix{1, 0, 0, 1, 0, -it.st.leading}.Mul(it.st.tlm)
		it.st.tm = it.st.tlm
	case "TL":
		if v, ok := it.num(0); ok {
			it.st.leading = v
		}
	case "Tc":
		if v, ok := it.num(0); ok {
			it.st.charSp = v
		}
	case "Tw":
		if v, ok := it.num(0); ok {
			it.st.wordSp = v
		}
	case "Tz":
		if v, ok := it.num(0); ok {
			it.st.hscale = v / 100
		}
	case "Ts":
		if v, ok := it.num(0); ok {
			it.st.rise = v
		}
	case "Tr":
		if v, ok := it.num(0); ok {
			it.st.render = int(v)
		}
	case "Tj":
		if len(it.operand) > 0 && it.operand[len(it.operand)-1].Kind == KString {
			it.show(it.operand[len(it.operand)-1].Str)
		}
	case "'":
		it.st.tlm = Matrix{1, 0, 0, 1, 0, -it.st.leading}.Mul(it.st.tlm)
		it.st.tm = it.st.tlm
		if len(it.operand) > 0 && it.operand[len(it.operand)-1].Kind == KString {
			it.show(it.operand[len(it.operand)-1].Str)
		}
	case "\"":
		if len(it.operand) >= 3 {
			if v, ok := it.num(0); ok {
				it.st.wordSp = v
			}
			if v, ok := it.num(1); ok {
				it.st.charSp = v
			}
			it.st.tlm = Matrix{1, 0, 0, 1, 0, -it.st.leading}.Mul(it.st.tlm)
			it.st.tm = it.st.tlm
			it.show(it.operand[len(it.operand)-1].Str)
		}
	case "TJ":
		it.showArray()
	case "re":
		x, _ := it.num(0)
		y, _ := it.num(1)
		w, _ := it.num(2)
		h, _ := it.num(3)
		it.addRect(x, y, w, h)
		it.pendingRect = &Rect{X: x, Y: y, W: w, H: h}
	case "m":
		x, _ := it.num(0)
		y, _ := it.num(1)
		it.penX, it.penY = x, y
		it.hasPen = true
	case "l":
		x, _ := it.num(0)
		y, _ := it.num(1)
		if it.hasPen {
			it.addSegment(it.penX, it.penY, x, y)
		}
		it.penX, it.penY = x, y
		it.hasPen = true
	case "h":
		// closepath: implicitly closes to subpath start; approximated as no-op
	case "S", "s", "B", "b":
		it.hasPen = false
	case "f", "F", "f*", "n":
		it.hasPen = false
		it.pendingRect = nil
	case "Do":
		it.doXObject()
	}
}

// show draws a string of codes.
func (it *interp) show(b []byte) {
	f := it.st.font
	twoByte := f != nil && f.Subtype == "Type0"
	i := 0
	for i < len(b) {
		var code uint32
		if twoByte {
			if i+1 >= len(b) {
				code = uint32(b[i]) << 8
				i++
			} else {
				code = uint32(b[i])<<8 | uint32(b[i+1])
				i += 2
			}
		} else {
			code = uint32(b[i])
			i++
		}
		it.emitGlyph(f, code)
	}
}

func (it *interp) showArray() {
	// operand sequence: [ num str num str ... ] TJ
	for _, t := range it.operand {
		switch t.Kind {
		case KArrayOpen, KArrayClose:
			continue
		case KNumber:
			// negative number moves forward
			adj := -t.Num / 1000 * it.st.size * it.st.hscale
			it.st.tm = Matrix{1, 0, 0, 1, adj, 0}.Mul(it.st.tm)
		case KString:
			it.show(t.Str)
		}
	}
}

func (it *interp) emitGlyph(f *pdfdoc.Font, code uint32) {
	size := it.st.size
	// text rendering matrix: [size*hscale 0 0 size 0 rise] × Tm × CTM
	trm := Matrix{size * it.st.hscale, 0, 0, size, 0, it.st.rise}.Mul(it.st.tm).Mul(it.st.ctm)
	x, y := trm.Apply(0, 0)

	w0 := 0.5 // default 500/1000
	if f != nil {
		if w, ok := f.Widths[code]; ok {
			w0 = w / 1000
		} else if w, ok := f.Widths[0]; ok {
			w0 = w / 1000
		}
	}
	isSpace := code == 32
	tx := (w0*size + it.st.charSp) * it.st.hscale
	if isSpace {
		tx += it.st.wordSp * it.st.hscale
	}
	// Device-space advance and effective size. trm already contains the font
	// size, so the effective size is its y-scale; the advance must be mapped
	// through Tm×CTM (not trm) to avoid applying the size twice.
	tmctm := it.st.tm.Mul(it.st.ctm)
	ex, ey := tmctm.Apply(tx, 0)
	advW := math.Hypot(ex-x, ey-y)
	effSize := math.Hypot(trm[2], trm[3])
	if effSize <= 0.1 {
		effSize = size
	}

	text := ""
	if f != nil {
		if s, ok := f.ToUni[code]; ok {
			text = s
		} else if f.Subtype != "Type0" {
			text = latin1(code)
		}
	}

	invisible := it.st.render == 3 || it.st.render == 7
	g := Glyph{
		S: text, X: x, Y: y,
		W: advW, H: effSize, Size: effSize,
		Invisible: invisible, Code: code,
	}
	if f != nil {
		g.Font = f.BaseFont
		bf := strings.ToLower(f.BaseFont)
		g.Bold = strings.Contains(bf, "bold") || strings.Contains(bf, "black") || strings.Contains(bf, "heavy") || strings.Contains(bf, "semibold")
	}
	g.S = normalizeGlyph(g.S)
	if g.S == "\uFFFD" {
		// replacement character means the font had no mapping: treat as unmapped
		g.S = ""
	}
	if len(g.S) == 0 {
		it.out.Unmapped++
	}
	if invisible {
		it.out.InvChars += len(g.S)
	} else {
		it.out.Chars += len(g.S)
	}
	if !g.Invisible || len(g.S) > 0 {
		// Two identical characters cannot legitimately occupy one position.
		// Producers draw the same glyph twice to fake bold, and PDFs that wrap
		// text in Form XObjects often repeat a paragraph in the page stream as
		// well; both show up as exact position duplicates.
		if it.seen == nil {
			it.seen = make(map[glyphKey]struct{}, 1024)
		}
		k := glyphKey{int(math.Round(g.X * 4)), int(math.Round(g.Y * 4)), g.S}
		if _, dup := it.seen[k]; dup {
			it.st.tm = Matrix{1, 0, 0, 1, tx, 0}.Mul(it.st.tm)
			return
		}
		it.seen[k] = struct{}{}
		it.out.Glyphs = append(it.out.Glyphs, g)
	}
	it.st.tm = Matrix{1, 0, 0, 1, tx, 0}.Mul(it.st.tm)
}

func latin1(code uint32) string {
	if code < 32 {
		return ""
	}
	if code < 127 {
		return string(rune(code))
	}
	// WinAnsi 0x80-0x9F differ from latin1; the common cases for our corpus:
	switch code {
	case 0x91, 0x92:
		return "'"
	case 0x93, 0x94:
		return "\""
	case 0x96, 0x97:
		return "—"
	case 0xA0:
		return " "
	}
	return string(rune(code))
}

func (it *interp) addSegment(x1, y1, x2, y2 float64) {
	p1x, p1y := it.st.ctm.Apply(x1, y1)
	p2x, p2y := it.st.ctm.Apply(x2, y2)
	// ignore the CTM scale on line width beyond reason
	w := it.st.lineWidth * math.Hypot(it.st.ctm[0], it.st.ctm[1])
	if w > 40 {
		w = 40
	}
	it.out.Segments = append(it.out.Segments, Segment{X1: p1x, Y1: p1y, X2: p2x, Y2: p2y, W: w})
}

func (it *interp) addRect(x, y, w, h float64) {
	x1, y1 := it.st.ctm.Apply(x, y)
	x2, y2 := it.st.ctm.Apply(x+w, y+h)
	r := Rect{X: math.Min(x1, x2), Y: math.Min(y1, y2), W: math.Abs(x2 - x1), H: math.Abs(y2 - y1)}
	// very large boxes are usually page decorations, not table cells
	if r.W < 5000 && r.H < 5000 && r.W > 0.5 && r.H > 0.5 {
		it.out.Rects = append(it.out.Rects, r)
	}
}

func (it *interp) doXObject() {
	var name string
	for i := len(it.operand) - 1; i >= 0; i-- {
		if t := it.operand[i]; t.Kind == KName {
			name = string(t.Str)
			break
		}
	}
	if name == "" || it.page == nil {
		return
	}
	xo, ok := it.page.XObjects[name]
	if !ok {
		return
	}
	if it.depth >= maxXObjectDepth || it.visiting[name] {
		return
	}
	if it.visiting == nil {
		it.visiting = map[string]bool{}
	}
	it.visiting[name] = true
	// A Form XObject runs with its own resources and under its own matrix, but
	// inherits the caller's graphics state.
	saved := it.st
	savedFonts := it.fonts
	if len(xo.Fonts) > 0 {
		fonts := make(map[string]*pdfdoc.Font, len(xo.Fonts))
		for i := range xo.Fonts {
			fonts[xo.Fonts[i].Name] = &xo.Fonts[i]
		}
		it.fonts = fonts
	}
	m := xo.Matrix
	it.st.ctm = Matrix{m[0], m[1], m[2], m[3], m[4], m[5]}.Mul(it.st.ctm)
	it.depth++
	sub := &interp{lex: NewLexer(xo.Content), out: it.out, fonts: it.fonts, page: it.page,
		depth: it.depth, visiting: it.visiting, seen: it.seen}
	sub.st = it.st
	sub.run()
	// keep the counters the nested run produced
	it.out.RawOps += 0
	it.depth--
	delete(it.visiting, name)
	it.st = saved
	it.fonts = savedFonts
}

// penState keeps path state between operators.
type penState struct {
	pendingRect *Rect
	penX, penY  float64
	hasPen      bool
}

// Decoded returns the concatenated visible text of the page, space separated by line.
func (p *Page) Decoded() string {
	var b strings.Builder
	for _, g := range p.Glyphs {
		if g.Invisible {
			continue
		}
		b.WriteString(g.S)
	}
	return b.String()
}
