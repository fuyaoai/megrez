package officedoc

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PPTX is a zip of DrawingML parts. Two things about it are easy to get wrong
// and both change the meaning of the output:
//
//  1. Slide order. The deck order lives in ppt/presentation.xml (p:sldIdLst),
//     which points at slide parts through ppt/_rels/presentation.xml.rels.
//     Part names are meaningless: slide10.xml routinely sits before slide2.xml,
//     so "sort by filename" scrambles a real deck.
//  2. Shape order. The author reads a slide top-to-bottom in the order the
//     shapes appear in p:spTree. Sorting by coordinates looks tidier but
//     reorders callouts, side notes and overlapping text boxes, so we keep the
//     document order and only that.

// Relationship Type values we care about. Transitional and strict OOXML use
// different namespaces for the same type, so we match on the suffix.
const (
	relTypeSlideSuffix = "/slide"
	relTypeNotesSuffix = "/notesSlide"
)

// ParsePptx reads a .pptx/.pptm and returns its blocks in deck order.
func ParsePptx(p string) (*Document, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, fmt.Errorf("officedoc: open pptx %s: %w", p, err)
	}
	defer zr.Close()

	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[f.Name] = f
	}
	return parsePptxParts(files)
}

// parsePptxParts is split from ParsePptx so tests can feed a synthetic archive
// without going through the filesystem.
func parsePptxParts(files map[string]*zip.File) (*Document, error) {
	pkg := &pptxPackage{files: files}
	doc := &Document{Format: "pptx"}

	slides := pkg.slideOrder(doc)
	if len(slides) == 0 {
		return nil, fmt.Errorf("officedoc: pptx contains no slides")
	}

	for i, part := range slides {
		no := i + 1 // the page number the reader sees, not the part number
		pkg.appendSlide(doc, part, no)
	}
	return doc, nil
}

// pptxPackage is a reader over the parts of one archive.
type pptxPackage struct {
	files map[string]*zip.File
}

// read returns the part contents. found reports whether the part exists at
// all; a read error is returned separately so callers can decide whether a
// broken part is fatal (it never is for us — it becomes a warning).
func (p *pptxPackage) read(name string) (data []byte, found bool, err error) {
	f, ok := p.files[name]
	if !ok {
		// OPC part names are compared case-insensitively by the spec, and some
		// producers (WPS, older LibreOffice) do vary the casing.
		for k, v := range p.files {
			if strings.EqualFold(k, name) {
				f, ok = v, true
				break
			}
		}
	}
	if !ok {
		return nil, false, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, true, err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil, true, err
	}
	return b, true, nil
}

var slidePartRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

// slideOrder returns the slide part names in deck order.
func (p *pptxPackage) slideOrder(doc *Document) []string {
	byID, relsErr := p.presentationRels()
	if relsErr != nil {
		doc.Warnings = append(doc.Warnings, "pptx: "+relsErr.Error())
	}
	if len(byID) > 0 {
		data, found, err := p.read("ppt/presentation.xml")
		switch {
		case err != nil:
			doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: read ppt/presentation.xml: %v", err))
		case !found:
			doc.Warnings = append(doc.Warnings, "pptx: ppt/presentation.xml missing")
		default:
			var pres xPresentation
			if err := xml.Unmarshal(data, &pres); err != nil {
				doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: decode ppt/presentation.xml: %v", err))
				break
			}
			var order []string
			if pres.SldIDLst != nil {
				for _, id := range pres.SldIDLst.IDs {
					part, ok := byID[id.RID]
					if !ok {
						doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: slide relationship %q has no target, slide skipped", id.RID))
						continue
					}
					if _, found, _ := p.read(part); !found {
						doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: slide part %q missing, slide skipped", part))
						continue
					}
					order = append(order, part)
				}
			}
			if len(order) > 0 {
				return order
			}
			doc.Warnings = append(doc.Warnings, "pptx: presentation has no usable slide id list")
		}
	}

	// Fallback only: numeric order is usually right even when the deck order is
	// unreadable, and it is wrong strictly less often than a zip-order guess.
	doc.Warnings = append(doc.Warnings, "pptx: falling back to numeric slide file order")
	type numbered struct {
		part string
		n    int
	}
	var found []numbered
	for name := range p.files {
		m := slidePartRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		found = append(found, numbered{part: name, n: n})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].n < found[j].n })
	out := make([]string, 0, len(found))
	for _, f := range found {
		out = append(out, f.part)
	}
	return out
}

// presentationRels maps relationship id -> slide part name.
func (p *pptxPackage) presentationRels() (map[string]string, error) {
	data, found, err := p.read("ppt/_rels/presentation.xml.rels")
	if err != nil {
		return nil, fmt.Errorf("read ppt/_rels/presentation.xml.rels: %w", err)
	}
	if !found {
		return nil, fmt.Errorf("ppt/_rels/presentation.xml.rels missing")
	}
	var rels xRelationships
	if err := xml.Unmarshal(data, &rels); err != nil {
		return nil, fmt.Errorf("decode ppt/_rels/presentation.xml.rels: %w", err)
	}
	out := make(map[string]string, len(rels.Rels))
	for _, r := range rels.Rels {
		if !strings.HasSuffix(r.Type, relTypeSlideSuffix) {
			continue
		}
		out[r.ID] = resolvePart("ppt/presentation.xml", r.Target)
	}
	return out, nil
}

// slideRels maps relationship id -> resolved part name for one slide.
func (p *pptxPackage) slideRels(slidePart string) map[string]xRelationship {
	data, found, err := p.read(relsPathFor(slidePart))
	if err != nil || !found {
		return nil
	}
	var rels xRelationships
	if err := xml.Unmarshal(data, &rels); err != nil {
		return nil
	}
	out := make(map[string]xRelationship, len(rels.Rels))
	for _, r := range rels.Rels {
		r.Target = resolvePart(slidePart, r.Target)
		out[r.ID] = r
	}
	return out
}

func relsPathFor(part string) string {
	return path.Join(path.Dir(part), "_rels", path.Base(part)+".rels")
}

// resolvePart turns a relationship target into an archive part name. Targets
// are relative to the directory of the part that owns the .rels file, or
// absolute (leading "/") in which case they are already a part name.
func resolvePart(owner, target string) string {
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	return path.Clean(path.Join(path.Dir(owner), target))
}

// appendSlide converts one slide part into blocks.
func (p *pptxPackage) appendSlide(doc *Document, part string, slideNo int) {
	data, found, err := p.read(part)
	if err != nil {
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: read %s: %v", part, err))
		return
	}
	if !found {
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: slide part %s missing", part))
		return
	}
	var sld xSlide
	if err := xml.Unmarshal(data, &sld); err != nil {
		// A broken slide must not cost the rest of the deck.
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: decode %s: %v", part, err))
		return
	}

	rels := p.slideRels(part)
	shapes := flattenShapes(sld.CSld.SpTree.Items)

	titleIdx, titleText := titleShape(shapes)

	heading := titleText
	if heading == "" {
		heading = fmt.Sprintf("Slide %d", slideNo)
	}
	doc.Blocks = append(doc.Blocks, Block{
		Kind:  "heading",
		Level: 1,
		Text:  heading,
		Meta: map[string]string{
			"slide": strconv.Itoa(slideNo),
			"part":  part,
		},
	})

	for i, sh := range shapes {
		if i == titleIdx {
			continue // already emitted as the page heading
		}
		// Slide number, header, footer and date are page chrome the viewer
		// draws, not content. Emitting them puts "3" and "机密 · 内部资料" into
		// the middle of the text on every single slide.
		if isChromePlaceholder(sh.PhType) {
			continue
		}
		switch sh.Kind {
		case "sp":
			for _, para := range sh.Paras {
				text := paraText(para)
				if strings.TrimSpace(text) == "" {
					continue
				}
				blk := Block{
					Kind: paraKind(para),
					Text: text,
					Meta: map[string]string{"slide": strconv.Itoa(slideNo)},
				}
				if para.PPr != nil && para.PPr.Lvl > 0 {
					blk.Meta["indent"] = strconv.Itoa(para.PPr.Lvl)
				}
				doc.Blocks = append(doc.Blocks, blk)
			}
		case "tbl":
			html, text := tableBlocks(sh.Tbl)
			if strings.TrimSpace(text) == "" {
				continue
			}
			doc.Blocks = append(doc.Blocks, Block{
				Kind: "table",
				Text: text,
				HTML: html,
				Meta: map[string]string{"slide": strconv.Itoa(slideNo)},
			})
		case "pic":
			meta := map[string]string{"slide": strconv.Itoa(slideNo)}
			// The media part is useful downstream (extraction, OCR of a
			// picture-only slide), and resolving it here is one map lookup.
			if rel, ok := rels[sh.EmbedRID]; ok && sh.EmbedRID != "" {
				meta["image"] = rel.Target
			}
			doc.Blocks = append(doc.Blocks, Block{Kind: "image", Meta: meta})
		case "graphicFrame":
			// Charts, SmartArt and OLE objects have no text we can read from
			// the slide part alone; say so instead of dropping them silently.
			doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: %s: skipped non-table graphic frame", part))
		case "AlternateContent":
			doc.Warnings = append(doc.Warnings, fmt.Sprintf("pptx: %s: skipped AlternateContent block", part))
		}
	}

	p.appendNotes(doc, part, slideNo, rels)
}

// appendNotes attaches the speaker notes as a quote block. Notes are optional
// and often absent; a missing or unreadable notes part is not worth a warning.
func (p *pptxPackage) appendNotes(doc *Document, slidePart string, slideNo int, rels map[string]xRelationship) {
	var notesPart string
	for _, rel := range rels {
		if strings.HasSuffix(rel.Type, relTypeNotesSuffix) {
			notesPart = rel.Target
			break
		}
	}
	if notesPart == "" {
		return
	}
	data, found, err := p.read(notesPart)
	if err != nil || !found {
		return
	}
	var notes xNotesSlide
	if err := xml.Unmarshal(data, &notes); err != nil {
		return
	}

	var lines []string
	for _, sh := range flattenShapes(notes.CSld.SpTree.Items) {
		if sh.Kind != "sp" {
			continue
		}
		// The notes body is the only placeholder with author text; the rest
		// are slide number / header / footer / date chrome.
		if sh.PhType != "" && sh.PhType != "body" {
			continue
		}
		for _, para := range sh.Paras {
			if t := strings.TrimSpace(paraText(para)); t != "" {
				lines = append(lines, t)
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	// officedoc.Markdown renders a paragraph verbatim, so the ">" prefix is
	// what makes this read as a quote block downstream.
	for i, l := range lines {
		lines[i] = "> " + l
	}
	doc.Blocks = append(doc.Blocks, Block{
		Kind: "paragraph",
		Text: strings.Join(lines, "\n"),
		Meta: map[string]string{
			"slide": strconv.Itoa(slideNo),
			"role":  "speaker_notes",
		},
	})
}

// flattenShapes walks the shape tree depth-first, preserving document order.
// Group shapes are transparent: a grouped text box is still body content.
func flattenShapes(items []shapeItem) []shapeItem {
	var out []shapeItem
	for _, it := range items {
		if it.Kind == "group" {
			out = append(out, flattenShapes(it.Children)...)
			continue
		}
		out = append(out, it)
	}
	return out
}

// titleShape returns the index of the title placeholder and its text. Without
// a placeholder we cannot tell a visual title from a text box, so the caller
// falls back to the page number.
func titleShape(shapes []shapeItem) (int, string) {
	for i, sh := range shapes {
		if sh.Kind != "sp" || (sh.PhType != "title" && sh.PhType != "ctrTitle") {
			continue
		}
		var parts []string
		for _, para := range sh.Paras {
			if t := strings.TrimSpace(paraText(para)); t != "" {
				parts = append(parts, t)
			}
		}
		return i, strings.Join(parts, " ")
	}
	return -1, ""
}

// paraText joins the runs of one a:p. A single sentence is routinely split
// across runs (spell-check, language, formatting), so concatenating is the
// only lossless reading — dropping runs loses words.
func paraText(p xPara) string {
	var b strings.Builder
	for _, n := range p.Nodes {
		switch n.XMLName.Local {
		case "r", "fld":
			b.WriteString(n.Text)
		case "br":
			b.WriteString("\n")
		}
	}
	return b.String()
}

// paraKind marks bulleted / indented paragraphs as list items so markdown
// shows the structure the slide had.
func paraKind(p xPara) string {
	if p.PPr == nil {
		return "paragraph"
	}
	if p.PPr.BuNone != nil {
		return "paragraph"
	}
	if p.PPr.BuChar != nil || p.PPr.BuAutoNum != nil || p.PPr.Lvl > 0 {
		return "list"
	}
	return "paragraph"
}

// tableBlocks renders a:tbl as HTML plus a tab-joined plain-text fallback.
func tableBlocks(t *xTbl) (string, string) {
	if t == nil || len(t.Rows) == 0 {
		return "", ""
	}
	var h strings.Builder
	h.WriteString("<table>\n")
	var textRows []string
	for _, row := range t.Rows {
		var cells []string
		h.WriteString("<tr>")
		for _, c := range row.Cells {
			// Cells covered by a gridSpan/rowSpan neighbour are repeated in
			// the XML with hMerge/vMerge; emitting them again would double the
			// text and break the column count.
			if c.HMerge == "1" || c.VMerge == "1" {
				continue
			}
			cellText := cellText(c)
			cells = append(cells, cellText)
			h.WriteString("<td")
			if c.GridSpan > 1 {
				h.WriteString(` colspan="` + strconv.Itoa(c.GridSpan) + `"`)
			}
			if c.RowSpan > 1 {
				h.WriteString(` rowspan="` + strconv.Itoa(c.RowSpan) + `"`)
			}
			h.WriteString(">")
			h.WriteString(html.EscapeString(cellText))
			h.WriteString("</td>")
		}
		h.WriteString("</tr>\n")
		textRows = append(textRows, strings.Join(cells, "\t"))
	}
	h.WriteString("</table>")
	return h.String(), strings.Join(textRows, "\n")
}

// cellText flattens a cell's paragraphs; multiple lines become " / " so the
// markdown fallback stays one cell per column.
func cellText(c xTc) string {
	var lines []string
	for _, para := range c.TxBody.Paras {
		if t := strings.TrimSpace(paraText(para)); t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, " / ")
}

// ---------------------------------------------------------------------------
// XML shapes
//
// The structs are deliberately shallow: we only declare what we read, and
// everything else (styling, geometry, effects — the bulk of a slide part) is
// skipped by encoding/xml. Namespaces are matched by local name because the
// transitional and strict schema differ only in the URIs.

type xRelationships struct {
	Rels []xRelationship `xml:"Relationship"`
}

type xRelationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
}

type xPresentation struct {
	SldIDLst *struct {
		IDs []xSldID `xml:"sldId"`
	} `xml:"sldIdLst"`
}

// xSldID carries the deck position. A p:sldId has two attributes whose local
// name is "id": the plain numeric one and the r:id relationship. Only the
// latter is useful, so we pick it by namespace explicitly instead of letting
// the decoder grab whichever comes first.
type xSldID struct {
	RID string
}

func (s *xSldID) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	for _, a := range start.Attr {
		if a.Name.Local == "id" && a.Name.Space != "" && strings.Contains(a.Name.Space, "relationships") {
			s.RID = a.Value
			if err := d.Skip(); err != nil {
				return err
			}
			return nil
		}
	}
	// Fall back to any namespaced id: a producer that used a non-standard
	// prefix still resolves to a URI here.
	for _, a := range start.Attr {
		if a.Name.Local == "id" && a.Name.Space != "" {
			s.RID = a.Value
			break
		}
	}
	return d.Skip()
}

type xSlide struct {
	CSld struct {
		SpTree xSpTree `xml:"spTree"`
	} `xml:"cSld"`
}

type xNotesSlide struct {
	CSld struct {
		SpTree xSpTree `xml:"spTree"`
	} `xml:"cSld"`
}

// xSpTree keeps children in document order; ",any" is the only way to do that
// with encoding/xml without hand-rolling a token loop.
type xSpTree struct {
	Items []shapeItem `xml:",any"`
}

// shapeItem is one child of a shape tree, normalised across the element kinds
// we care about.
type shapeItem struct {
	Kind     string // sp | pic | tbl | group | graphicFrame | <raw local name>
	PhType   string // placeholder type of a p:sp ("title", "body", …)
	Paras    []xPara
	Tbl      *xTbl
	EmbedRID string // r:embed of a p:pic, resolved later via the slide rels
	Children []shapeItem
}

func (it *shapeItem) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	switch start.Name.Local {
	case "sp":
		var sp xSp
		if err := d.DecodeElement(&sp, &start); err != nil {
			return err
		}
		it.Kind = "sp"
		it.PhType = sp.NvSpPr.NvPr.Ph.Type
		it.Paras = sp.TxBody.Paras
	case "pic":
		var pic xPic
		if err := d.DecodeElement(&pic, &start); err != nil {
			return err
		}
		it.Kind = "pic"
		it.EmbedRID = pic.BlipFill.Blip.Embed
	case "graphicFrame":
		var gf xGraphicFrame
		if err := d.DecodeElement(&gf, &start); err != nil {
			return err
		}
		it.Kind = "graphicFrame"
		it.Tbl = gf.Graphic.GraphicData.Tbl
		if it.Tbl != nil {
			it.Kind = "tbl"
		}
	case "grpSp":
		var g struct {
			Items []shapeItem `xml:",any"`
		}
		if err := d.DecodeElement(&g, &start); err != nil {
			return err
		}
		it.Kind = "group"
		it.Children = g.Items
	case "AlternateContent":
		it.Kind = "AlternateContent"
		return d.Skip()
	default:
		// nvGrpSpPr, grpSpPr, extLst, cxnSp (connectors carry no text), …
		it.Kind = start.Name.Local
		return d.Skip()
	}
	return nil
}

type xSp struct {
	NvSpPr struct {
		NvPr struct {
			Ph struct {
				Type string `xml:"type,attr"`
			} `xml:"ph"`
		} `xml:"nvPr"`
	} `xml:"nvSpPr"`
	TxBody struct {
		Paras []xPara `xml:"p"`
	} `xml:"txBody"`
}

type xPic struct {
	BlipFill struct {
		Blip struct {
			Embed string `xml:"embed,attr"`
		} `xml:"blip"`
	} `xml:"blipFill"`
}

type xGraphicFrame struct {
	Graphic struct {
		GraphicData struct {
			Tbl *xTbl `xml:"tbl"`
		} `xml:"graphicData"`
	} `xml:"graphic"`
}

type xPara struct {
	PPr *struct {
		Lvl       int     `xml:"lvl,attr"`
		BuNone    *xEmpty `xml:"buNone"`
		BuChar    *xEmpty `xml:"buChar"`
		BuAutoNum *xEmpty `xml:"buAutoNum"`
	} `xml:"pPr"`
	Nodes []xTextNode `xml:",any"`
}

// xEmpty marks the presence of an element whose attributes we do not need.
type xEmpty struct{}

// xTextNode is a run (a:r), a field (a:fld) or a break (a:br) inside a
// paragraph. Only a:t matters.
type xTextNode struct {
	XMLName xml.Name
	Text    string `xml:"t"`
}

type xTbl struct {
	Rows []xTr `xml:"tr"`
}

type xTr struct {
	Cells []xTc `xml:"tc"`
}

type xTc struct {
	GridSpan int    `xml:"gridSpan,attr"`
	RowSpan  int    `xml:"rowSpan,attr"`
	HMerge   string `xml:"hMerge,attr"`
	VMerge   string `xml:"vMerge,attr"`
	TxBody   struct {
		Paras []xPara `xml:"p"`
	} `xml:"txBody"`
}

// isChromePlaceholder reports the placeholders that carry furniture rather than
// content. The notes path already skipped these; the slide path must agree.
func isChromePlaceholder(phType string) bool {
	switch strings.ToLower(phType) {
	case "sldnum", "hdr", "ftr", "dt":
		return true
	}
	return false
}
