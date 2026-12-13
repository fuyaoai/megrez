// Package pdfdoc wraps pdfcpu to expose exactly what an extractor needs:
// page count, page geometry, decoded content streams and fonts.
package pdfdoc

import (
	"strings"
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// Doc is an opened PDF.
type Doc struct {
	ctx  *model.Context
	path string
}

// Page is page-level geometry and resources.
type Page struct {
	Number  int      // 1-based
	Width   float64  // pdf points, already rotation-aware for display
	Height  float64
	Rotate  int      // /Rotate value normalized to 0/90/180/270
	Fonts   []Font   // fonts declared in page resources
	Content []byte   // decoded content stream
	XObjects map[string]XObject // Form XObjects declared in page resources
}

// Font is a font resource.
type Font struct {
	Name     string // resource name, e.g. "F1"
	Subtype  string // Type0, TrueType, Type1, Type3
	BaseFont string
	ToUni    map[uint32]string // code -> text
	Widths   map[uint32]float64 // code -> advance width in 1/1000 em
	Flags    uint32             // descriptor flags (1=fixed pitch, 2=serif, 4=symbolic...)
	Vertical bool
}

// Open reads a PDF.
func Open(path string) (*Doc, error) {
	c, err := api.ReadContextFile(context.Background(), path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Doc{ctx: c, path: path}, nil
}

// Close releases resources held by the document.
func (d *Doc) Close() error { return nil }

// PageCount returns the number of pages.
func (d *Doc) PageCount() int { return d.ctx.PageCount }

// LoadPage returns geometry, fonts and the decoded content stream of page n (1-based).
func (d *Doc) LoadPage(n int) (*Page, error) {
	dctx := context.Background()
	dict, _, attrs, err := d.ctx.PageDict(dctx, n, true)
	if err != nil {
		return nil, fmt.Errorf("page %d dict: %w", n, err)
	}
	p := &Page{Number: n}

	// geometry: MediaBox (inherited) with 0,0 origin, then /Rotate
	var res types.Dict
	if attrs != nil {
		if attrs.MediaBox != nil {
			p.Width = float64(attrs.MediaBox.Width())
			p.Height = float64(attrs.MediaBox.Height())
		}
		res = attrs.Resources
		p.Rotate = ((attrs.Rotate % 360) + 360) % 360
	}
	if p.Width <= 0 || p.Height <= 0 {
		if mb := dict.ArrayEntry("MediaBox"); mb != nil {
			if r := types.RectForArray(mb); r != nil {
				p.Width = float64(r.Width())
				p.Height = float64(r.Height())
			}
		}
	}
	if p.Width <= 0 || p.Height <= 0 {
		p.Width, p.Height = 595, 842 // A4 fallback
	}
	if rot := dict.IntEntry("Rotate"); rot != nil {
		p.Rotate = ((*rot % 360) + 360) % 360
	}
	if len(res) == 0 {
		res = dict.DictEntry("Resources")
	}
	if len(res) == 0 && attrs != nil {
		res = attrs.Resources
	}
	if fdict := res.DictEntry("Font"); fdict != nil {
		for name, obj := range fdict {
			fp, err := d.loadFont(name, obj)
			if err != nil || fp == nil {
				continue
			}
			p.Fonts = append(p.Fonts, *fp)
		}
		sort.Slice(p.Fonts, func(i, j int) bool { return p.Fonts[i].Name < p.Fonts[j].Name })
	}

	p.XObjects = d.loadXObjects(res, 0)

	// decoded page content. A page with no /Contents is legal (a blank page or
	// one drawn only from an annotation), and pdfcpu reports it as an error:
	// treat it as empty instead of failing the whole document.
	bb, err := d.ctx.XRefTable.PageContent(dict, n)
	if err != nil {
		if strings.Contains(err.Error(), "page without content") {
			p.Content = nil
			return p, nil
		}
		return nil, fmt.Errorf("page %d content: %w", n, err)
	}
	p.Content = bb
	return p, nil
}

// RawStream exposes a decoded stream (used for embedded files / images if needed).
func (d *Doc) RawStream(obj types.Object) ([]byte, error) {
	o, err := d.ctx.XRefTable.Dereference(obj)
	if err != nil {
		return nil, err
	}
	sd, ok := o.(types.StreamDict)
	if !ok {
		if sp, ok := o.(*types.StreamDict); ok {
			sd = *sp
		} else {
			return nil, fmt.Errorf("not a stream")
		}
	}
	if err := sd.Decode(); err != nil {
		return nil, err
	}
	return sd.Content, nil
}

var _ = io.Discard
var _ = bytes.MinRead
