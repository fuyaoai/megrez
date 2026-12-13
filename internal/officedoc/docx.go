package officedoc

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// A .docx is a zip whose meaning lives in word/document.xml. Everything we
// need — text, heading level, table merges — is already there as markup, so
// this file is a structural reader, not a text extractor.
//
// Two decisions shape the code:
//
//  1. The whole part becomes a small element tree before any interpretation.
//     DOCX nests (pPr › numPr › numId, run › drawing › docPr) and interleaves
//     block elements (w:p and w:tbl sit side by side in w:body), so a flat
//     token loop would have to re-derive the nesting anyway. The tree keeps
//     document order for free, which is the one thing that must not break.
//  2. Heading levels are only taken from evidence the author actually set:
//     w:pStyle, w:outlineLvl, or a style in styles.xml. A short paragraph is
//     not a heading because it is short — plenty of documents (legal text,
//     pasted markdown) carry no styles at all and guessing would invent a
//     structure that is not in the file.

// nsW is the WordprocessingML namespace. Some producers (WPS, older Word) emit
// the "w" prefix without declaring it, in which case the decoder reports the
// prefix itself as the namespace — hence the two accepted values below.
const nsW = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"

// maxDepth bounds recursion on a hostile or broken file. Real documents nest
// well under 30; anything past this is not worth a stack overflow.
const maxDepth = 256

// docxNode is one XML element. Only w:t keeps character data, which is all the
// text we ever read out of this format.
type docxNode struct {
	name     xml.Name
	attrs    []xml.Attr
	children []*docxNode
	text     string
}

func (n *docxNode) is(local string) bool {
	return n != nil && n.name.Local == local && (n.name.Space == nsW || n.name.Space == "w")
}

// attr returns the value of the attribute with the given local name, ignoring
// its namespace: w:val, r:embed and friends are always written with the prefix
// of the vocabulary they belong to, which differs between Transitional and
// Strict OOXML while the local name does not.
func (n *docxNode) attr(local string) (string, bool) {
	for _, a := range n.attrs {
		if a.Name.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

// child returns the first direct child with the given local name.
func (n *docxNode) child(local string) *docxNode {
	for _, c := range n.children {
		if c.is(local) {
			return c
		}
	}
	return nil
}

// findAny returns the first descendant with the given local name in any
// namespace. DrawingML parts (a:blip, wp:docPr) carry the same local names as
// nothing in WordprocessingML, and their prefixes vary between producers.
func (n *docxNode) findAny(local string) *docxNode {
	for _, c := range n.children {
		if c.name.Local == local {
			return c
		}
		if d := c.findAny(local); d != nil {
			return d
		}
	}
	return nil
}

// find returns the first descendant (depth-first) with the given local name.
func (n *docxNode) find(local string) *docxNode {
	for _, c := range n.children {
		if c.is(local) {
			return c
		}
		if d := c.find(local); d != nil {
			return d
		}
	}
	return nil
}

// ParseDocx reads a WordprocessingML document.
//
// A malformed or truncated document.xml still yields the blocks read up to the
// break, plus a warning; an unreadable or non-docx file is an error, because
// there is nothing to report either way.
func ParseDocx(path string) (*Document, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("docx: open %s: %w", path, err)
	}
	defer zr.Close()

	p := &docxParser{
		doc:     &Document{Format: "docx"},
		styles:  map[string]docxStyle{},
		warnSet: map[string]bool{},
	}
	// Styles are a fallback, never a requirement: a doc whose headings are all
	// inline outlineLvl still parses correctly without them.
	if err := p.loadStyles(zr); err != nil {
		p.warn("styles.xml not used (%v); heading detection falls back to inline style/outline level only", err)
	}

	entry := findZipEntry(zr, "word/document.xml")
	if entry == nil {
		return nil, fmt.Errorf("docx: %s has no word/document.xml", path)
	}

	root, decodeErr := decodeXML(entry)
	if decodeErr != nil {
		p.warn("word/document.xml is not well-formed (%v); text after the break is missing", decodeErr)
	}
	body := root.find("body")
	if body == nil {
		if decodeErr != nil {
			return nil, fmt.Errorf("docx: %s: word/document.xml unreadable: %w", path, decodeErr)
		}
		p.warn("word/document.xml has no w:body; document is empty")
		return p.doc, nil
	}

	p.walkBlocks(body)
	return p.doc, nil
}

// --- zip plumbing -----------------------------------------------------------

// findZipEntry tries the exact part name first, then a case-insensitive match:
// a few producers write Word/Document.xml and the format only requires the
// relationship to agree, not the capitalisation we happen to expect.
func findZipEntry(zr *zip.ReadCloser, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	for _, f := range zr.File {
		if strings.EqualFold(f.Name, name) {
			return f
		}
	}
	return nil
}

// decodeXML builds the element tree. On a broken part it returns what it read
// so far together with the error, so a half-truncated file is still usable.
func decodeXML(f *zip.File) (*docxNode, error) {
	rc, err := f.Open()
	if err != nil {
		return &docxNode{name: xml.Name{Local: "#root"}}, fmt.Errorf("open %s: %w", f.Name, err)
	}
	defer rc.Close()

	root := &docxNode{name: xml.Name{Local: "#root"}}
	stack := []*docxNode{root}
	skipped := 0 // elements deeper than maxDepth that we refuse to materialise

	dec := xml.NewDecoder(rc)
	dec.Strict = true
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			return root, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skipped > 0 || len(stack) >= maxDepth {
				skipped++
				continue
			}
			n := &docxNode{name: t.Name, attrs: t.Attr}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if skipped > 0 {
				skipped--
				continue
			}
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			// Inter-element whitespace is noise; w:t is the only carrier of text.
			if top := stack[len(stack)-1]; top.is("t") {
				top.text += string(t)
			}
		}
	}
}

// --- styles.xml -------------------------------------------------------------

// docxStyle is the part of a style definition that can promote a paragraph to
// a heading. "heading 2" as a *name* is what authors and Word's UI see; the
// styleId is opaque ("2", "Heading2", "a5") and only meaningful through this
// table.
type docxStyle struct {
	name     string
	basedOn  string
	outline  int // -1 when the style sets none
	hasLevel bool
}

type docxParser struct {
	doc     *Document
	styles  map[string]docxStyle
	warnSet map[string]bool
}

func (p *docxParser) loadStyles(zr *zip.ReadCloser) error {
	entry := findZipEntry(zr, "word/styles.xml")
	if entry == nil {
		return fmt.Errorf("part not present")
	}
	root, err := decodeXML(entry)
	if err != nil {
		return err
	}
	for _, st := range allDescendants(root, "style") {
		id, ok := st.attr("styleId")
		if !ok || id == "" {
			continue
		}
		s := docxStyle{outline: -1}
		if n := st.child("name"); n != nil {
			s.name, _ = n.attr("val")
		}
		if b := st.child("basedOn"); b != nil {
			s.basedOn, _ = b.attr("val")
		}
		if pp := st.child("pPr"); pp != nil {
			if o := pp.child("outlineLvl"); o != nil {
				if v, err := strconv.Atoi(mustAttr(o, "val")); err == nil {
					s.outline, s.hasLevel = v, true
				}
			}
		}
		p.styles[id] = s
	}
	return nil
}

func allDescendants(n *docxNode, local string) []*docxNode {
	var out []*docxNode
	var walk func(*docxNode)
	walk = func(x *docxNode) {
		for _, c := range x.children {
			if c.is(local) {
				out = append(out, c)
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

func mustAttr(n *docxNode, local string) string {
	v, _ := n.attr(local)
	return v
}

// styleHeading resolves a styleId to a heading level, following basedOn because
// Chinese templates routinely define "标题 1" as a child of a numbered id.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (p *docxParser) styleHeading(id string) int {
	if id == "" {
		return 0
	}
	// A bare-number styleId is opaque: "1" is the Normal style in most Chinese
	// government templates and "Heading 1" in a hand-written one. Only the
	// styles.xml table can tell them apart, so digits are not evidence here.
	if !allDigits(id) {
		if lvl := headingLevelFromName(id); lvl > 0 {
			return lvl
		}
	}
	s, ok := p.styles[id]
	for hop := 0; ok && hop < 8; hop++ {
		if lvl := headingLevelFromName(s.name); lvl > 0 {
			return lvl
		}
		s, ok = p.styles[s.basedOn]
	}
	return 0
}

// styleOutline mirrors styleHeading for styles that carry an outline level but
// no heading-like name. Returns -1 when the style says nothing.
func (p *docxParser) styleOutline(id string) int {
	s, ok := p.styles[id]
	for hop := 0; ok && hop < 8; hop++ {
		if s.hasLevel {
			return s.outline
		}
		s, ok = p.styles[s.basedOn]
	}
	return -1
}

var cnNumerals = map[string]string{
	"一": "1", "二": "2", "三": "3", "四": "4", "五": "5",
	"六": "6", "七": "7", "八": "8", "九": "9",
}

// headingLevelFromName reads a heading level out of a styleId or a style name
// seen in the wild: Heading1, heading 2, H3, 1..9, 标题 1, 标题一, 標題2.
func headingLevelFromName(name string) int {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.NewReplacer(" ", "", "\u3000", "", "-", "", "_", "").Replace(s)
	if s == "" {
		return 0
	}
	// Longest prefix first so "heading1" is not read as "h" + "eading1".
	for _, prefix := range []string{"heading", "标题", "標題", "title"} {
		if strings.HasPrefix(s, prefix) {
			return clampLevel(parseLevelDigits(strings.TrimPrefix(s, prefix)))
		}
	}
	if strings.HasPrefix(s, "h") {
		return clampLevel(parseLevelDigits(strings.TrimPrefix(s, "h")))
	}
	return clampLevel(parseLevelDigits(s))
}

func parseLevelDigits(s string) int {
	s = strings.TrimSpace(strings.TrimPrefix(s, "level"))
	if d, ok := cnNumerals[s]; ok {
		s = d
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 || v > 9 {
		return 0
	}
	return v
}

// clampLevel keeps levels inside markdown's range; Word has heading 7-9 and
// outline levels 0-8, both of which would otherwise render as raw "#" runs.
func clampLevel(l int) int {
	if l > 6 {
		return 6
	}
	if l < 0 {
		return 0
	}
	return l
}

// --- block walking ----------------------------------------------------------

func (p *docxParser) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	// The same defect repeats once per cell in a broken table; one line is
	// the useful signal, four hundred are noise.
	if p.warnSet[msg] {
		return
	}
	p.warnSet[msg] = true
	p.doc.Warnings = append(p.doc.Warnings, msg)
}

// walkBlocks emits child blocks in document order. sdt/customXml wrap real
// blocks (content controls, form fields) without changing their meaning, so we
// look through them instead of dropping the content inside.
func (p *docxParser) walkBlocks(n *docxNode) {
	for _, c := range n.children {
		switch {
		case c.is("p"):
			p.emitParagraph(c)
		case c.is("tbl"):
			p.emitTable(c)
		case c.is("sdt"), c.is("sdtContent"), c.is("customXml"), c.is("smartTag"):
			p.walkBlocks(c)
		}
	}
}

type paraState struct {
	text     strings.Builder
	styleID  string
	outline  int // -1 when the paragraph sets none
	isList   bool
	numID    string
	drawings []*docxNode
	hasMath  bool
}

func (p *docxParser) emitParagraph(n *docxNode) {
	st := &paraState{outline: -1}
	collectInline(p, n, st)

	text := st.text.String()
	if st.hasMath {
		p.warn("an equation (oMath) was skipped: its text is not plain paragraph text")
	}

	lvl := p.headingLevel(st)
	switch {
	case lvl > 0:
		if strings.TrimSpace(text) == "" {
			// A heading with no text carries nothing; emitting it would put a
			// bare "###" line in the output.
			break
		}
		blk := Block{Kind: "heading", Level: lvl, Text: strings.TrimSpace(text), Meta: map[string]string{}}
		if st.styleID != "" {
			blk.Meta["style"] = st.styleID
		}
		p.doc.Blocks = append(p.doc.Blocks, blk)
	case strings.TrimSpace(text) != "":
		kind := "paragraph"
		blk := Block{Kind: kind, Text: strings.TrimRight(text, " \t\n"), Meta: map[string]string{}}
		if st.isList {
			blk.Kind = "list"
			if st.numID != "" {
				blk.Meta["numId"] = st.numID
			}
		}
		if st.styleID != "" {
			blk.Meta["style"] = st.styleID
		}
		p.doc.Blocks = append(p.doc.Blocks, blk)
	}

	// Images follow their paragraph: an anchored image can be the whole
	// content of a w:p, and dropping it would silently lose the figure.
	for _, d := range st.drawings {
		img := Block{Kind: "image", Meta: map[string]string{}}
		if embed := d.findAny("blip"); embed != nil {
			if v, ok := embed.attr("embed"); ok {
				img.Meta["embed"] = v
			}
		}
		if docPr := d.findAny("docPr"); docPr != nil {
			if v, ok := docPr.attr("descr"); ok && strings.TrimSpace(v) != "" {
				img.Text = v
			} else if v, ok := docPr.attr("name"); ok {
				img.Text = v
			}
		}
		p.doc.Blocks = append(p.doc.Blocks, img)
	}
}

// headingLevel prefers the paragraph's own style, then the style's outline
// level from styles.xml, then an inline outline level. Nothing else.
func (p *docxParser) headingLevel(st *paraState) int {
	if lvl := p.styleHeading(st.styleID); lvl > 0 {
		return lvl
	}
	if o := p.styleOutline(st.styleID); o >= 0 && o <= 8 {
		return clampLevel(o + 1)
	}
	// outlineLvl 9 is Word's "body text"; it must not become a heading.
	if st.outline >= 0 && st.outline <= 8 {
		return clampLevel(st.outline + 1)
	}
	return 0
}

// collectInline gathers a paragraph's text and properties. Deleted tracked
// changes (w:del) are skipped — that text is not part of the current document.
func collectInline(p *docxParser, n *docxNode, st *paraState) {
	for _, c := range n.children {
		switch {
		case c.is("pPr"):
			parseParaProps(c, st)
		case c.is("r"):
			collectRun(c, st)
		case c.is("hyperlink"), c.is("smartTag"), c.is("fldSimple"), c.is("ins"),
			c.is("sdt"), c.is("sdtContent"), c.is("customXml"), c.is("bdo"), c.is("dir"),
			c.is("moveTo"):
			collectInline(p, c, st)
		// Modern Word wraps shapes, text boxes and floating pictures in
		// mc:AlternateContent, whose first Choice branch is the real drawing and
		// whose Fallback duplicates it for old readers. Reading only w:drawing
		// silently drops every shape a current Word writes.
		case c.is("AlternateContent"):
			collectAlternate(p, c, st)
		case c.is("del"), c.is("moveFrom"):
			// intentionally dropped
		case c.is("oMath"), c.is("oMathPara"):
			st.hasMath = true
		}
	}
}

func parseParaProps(pPr *docxNode, st *paraState) {
	for _, c := range pPr.children {
		switch {
		case c.is("pStyle"):
			st.styleID = mustAttr(c, "val")
		case c.is("numPr"):
			// Presence is the signal; the numbering *format* lives in
			// numbering.xml and is not needed to say "this is a list item".
			st.isList = true
			if id := c.child("numId"); id != nil {
				st.numID = mustAttr(id, "val")
			}
		case c.is("outlineLvl"):
			if v, err := strconv.Atoi(mustAttr(c, "val")); err == nil {
				st.outline = v
			}
		}
	}
}

// collectAlternate takes the first mc:Choice branch and ignores mc:Fallback —
// both describe the same object, so honouring them both would emit the picture
// twice.
func collectAlternate(p *docxParser, n *docxNode, st *paraState) {
	for _, c := range n.children {
		if c.is("Choice") {
			collectInline(p, c, st)
			return
		}
	}
	for _, c := range n.children {
		if c.is("Fallback") {
			collectInline(p, c, st)
			return
		}
	}
}

func collectRun(r *docxNode, st *paraState) {
	for _, c := range r.children {
		switch {
		case c.is("t"):
			st.text.WriteString(c.text)
		case c.is("tab"):
			st.text.WriteByte('\t')
		case c.is("br"), c.is("cr"):
			st.text.WriteByte('\n')
		case c.is("noBreakHyphen"):
			st.text.WriteByte('-')
		case c.is("drawing"), c.is("pict"), c.is("object"):
			st.drawings = append(st.drawings, c)
		case c.is("delText"), c.is("instrText"), c.is("fldChar"), c.is("softHyphen"):
			// field codes and deleted text are not body text
		case c.is("AlternateContent"):
			collectAlternate(nil, c, st)
		case c.is("txbxContent"):
			// A text box holds real prose (covers, sidebars, stamps). Losing it
			// silently is worse than appending it inline.
			collectTextbox(c, st)
		}
	}
}

// --- tables -----------------------------------------------------------------

// docxCell is one rendered <td>. Rowspan is only known after later rows have
// been read, so cells are kept as data and rendered at the end.
type docxCell struct {
	text     string
	colspan  int
	rowspan  int
	row      int
	colStart int
}

type docxTable struct {
	rows       [][]*docxCell
	headerRows int
	maxCols    int
}

func (p *docxParser) emitTable(tbl *docxNode) {
	t := &docxTable{}
	// open[col] is the cell a vertical merge started in; a later vMerge
	// continue at that column extends it instead of adding a <td>.
	open := map[int]*docxCell{}
	rowIdx := 0
	// headerRows must stay contiguous from the top: HTML cannot put a header
	// row below a body row, and Word's flag can appear on any row.
	headerOpen := true

	for _, tr := range tableRows(tbl) {
		header := false
		if trPr := tr.child("trPr"); trPr != nil {
			if h := trPr.child("tblHeader"); h != nil {
				// w:tblHeader w:val="0" means "explicitly not a header".
				v, ok := h.attr("val")
				header = !ok || v != "0" && v != "false"
			}
		}
		var visible []*docxCell
		col := 0
		for _, tc := range tableCells(tr) {
			span := 1
			vmerge := 0
			if tcPr := tc.child("tcPr"); tcPr != nil {
				if gs := tcPr.child("gridSpan"); gs != nil {
					if v, err := strconv.Atoi(mustAttr(gs, "val")); err == nil && v > 0 {
						span = v
					}
				}
				if vm := tcPr.child("vMerge"); vm != nil {
					v, _ := vm.attr("val")
					if v == "restart" {
						vmerge = 1
					} else {
						// val absent means "continue" per the spec.
						vmerge = 2
					}
				}
			}

			if vmerge == 2 {
				owner := open[col]
				if owner == nil {
					p.warn("a vMerge cell continues a merge that never started; rendered as an empty cell")
					visible = append(visible, &docxCell{text: p.cellText(tc), colspan: span, rowspan: 1, row: rowIdx, colStart: col})
				} else {
					// Recomputed from row indices rather than incremented, so a
					// gap in the merge cannot inflate the rowspan.
					owner.rowspan = rowIdx - owner.row + 1
					for c := col; c < col+span; c++ {
						open[c] = owner
					}
				}
				col += span
				continue
			}

			cell := &docxCell{text: p.cellText(tc), colspan: span, rowspan: 1, row: rowIdx, colStart: col}
			visible = append(visible, cell)
			for c := col; c < col+span; c++ {
				if vmerge == 1 {
					open[c] = cell
				} else {
					delete(open, c)
				}
			}
			col += span
		}
		if col > t.maxCols {
			t.maxCols = col
		}
		if header && headerOpen && len(visible) > 0 {
			t.headerRows++
		} else {
			headerOpen = false
		}
		t.rows = append(t.rows, visible)
		rowIdx++
	}

	if len(t.rows) == 0 {
		p.warn("a w:tbl had no rows; skipped")
		return
	}
	p.doc.Blocks = append(p.doc.Blocks, Block{
		Kind: "table",
		Text: t.plainText(),
		HTML: t.html(),
		Meta: map[string]string{
			"rows": strconv.Itoa(len(t.rows)),
			"cols": strconv.Itoa(t.maxCols),
		},
	})
}

// tableRows and tableCells look through the wrappers that can sit between a
// table and its rows (content controls, revision marks) without reordering.
func tableRows(tbl *docxNode) []*docxNode {
	var out []*docxNode
	for _, c := range tbl.children {
		switch {
		case c.is("tr"):
			out = append(out, c)
		case c.is("sdt"), c.is("sdtContent"), c.is("customXml"), c.is("ins"):
			out = append(out, tableRows(c)...)
		}
	}
	return out
}

func tableCells(tr *docxNode) []*docxNode {
	var out []*docxNode
	for _, c := range tr.children {
		switch {
		case c.is("tc"):
			out = append(out, c)
		case c.is("sdt"), c.is("sdtContent"), c.is("customXml"):
			out = append(out, tableCells(c)...)
		}
	}
	return out
}

// cellText joins a cell's paragraphs with newlines. Nested tables are flattened
// into the cell's text: dropping them would lose the numbers, and HTML cannot
// nest them in a markdown-embedded fragment safely.
func (p *docxParser) cellText(tc *docxNode) string {
	var lines []string
	var walk func(*docxNode)
	walk = func(n *docxNode) {
		for _, c := range n.children {
			switch {
			case c.is("p"):
				st := &paraState{outline: -1}
				collectInline(p, c, st)
				if s := strings.TrimSpace(st.text.String()); s != "" {
					lines = append(lines, s)
				}
			case c.is("tbl"):
				p.warn("a table nested inside a table cell was flattened into text")
				walk(c)
			case c.is("sdt"), c.is("sdtContent"), c.is("customXml"):
				walk(c)
			}
		}
	}
	walk(tc)
	return strings.Join(lines, "\n")
}

func (t *docxTable) plainText() string {
	var b strings.Builder
	for i, row := range t.rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		for j, c := range row {
			if j > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(strings.ReplaceAll(c.text, "\n", " "))
		}
	}
	return b.String()
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;")

func (t *docxTable) html() string {
	var b strings.Builder
	b.WriteString("<table>\n")
	writeRows := func(rows [][]*docxCell, tag string, header bool) {
		for _, row := range rows {
			b.WriteString("<tr>")
			for _, c := range row {
				cellTag := tag
				if header {
					cellTag = "th"
				}
				b.WriteString("<")
				b.WriteString(cellTag)
				if c.colspan > 1 {
					fmt.Fprintf(&b, " colspan=\"%d\"", c.colspan)
				}
				if c.rowspan > 1 {
					fmt.Fprintf(&b, " rowspan=\"%d\"", c.rowspan)
				}
				b.WriteString(">")
				b.WriteString(htmlEscaper.Replace(strings.ReplaceAll(c.text, "\n", "<br>")))
				b.WriteString("</")
				b.WriteString(cellTag)
				b.WriteString(">")
			}
			b.WriteString("</tr>\n")
		}
	}
	if t.headerRows > 0 && t.headerRows <= len(t.rows) {
		b.WriteString("<thead>\n")
		writeRows(t.rows[:t.headerRows], "td", true)
		b.WriteString("</thead>\n")
		if rest := t.rows[t.headerRows:]; len(rest) > 0 {
			b.WriteString("<tbody>\n")
			writeRows(rest, "td", false)
			b.WriteString("</tbody>\n")
		}
	} else {
		b.WriteString("<tbody>\n")
		writeRows(t.rows, "td", false)
		b.WriteString("</tbody>\n")
	}
	b.WriteString("</table>")
	return b.String()
}

// collectTextbox appends the text inside a w:txbxContent to the current
// paragraph. A proper implementation would emit it as its own block, but a text
// box is anchored to this paragraph anyway, and dropping the characters is the
// failure this exists to prevent.
func collectTextbox(n *docxNode, st *paraState) {
	for _, p := range n.children {
		if !p.is("p") {
			continue
		}
		if st.text.Len() > 0 {
			st.text.WriteByte('\n')
		}
		sub := &paraState{styleID: st.styleID}
		collectInline(nil, p, sub)
		st.text.WriteString(strings.TrimSpace(sub.text.String()))
	}
}
