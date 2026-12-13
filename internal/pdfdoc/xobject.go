package pdfdoc

import (
	"context"
	"fmt"
	"os"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// XObject is a Form XObject: a self-contained content stream with its own
// resources and a transform matrix. Publishers wrap whole pages of text in
// them, so skipping them loses most of the document.
type XObject struct {
	Name     string
	Matrix   [6]float64
	Content  []byte
	Fonts    []Font
	XObjects map[string]XObject
}

const maxXObjectDepth = 8

// loadXObjects reads every Form XObject in a resource dictionary, recursively.
func (d *Doc) loadXObjects(res types.Dict, depth int) map[string]XObject {
	if len(res) == 0 || depth > maxXObjectDepth {
		return nil
	}
	xd := res.DictEntry("XObject")
	if len(xd) == 0 {
		return nil
	}
	out := make(map[string]XObject, len(xd))
	for name, obj := range xd {
		xo, err := d.loadXObject(name, obj, depth)
		if err != nil || xo == nil {
			continue
		}
		out[name] = *xo
	}
	return out
}

func (d *Doc) loadXObject(name string, obj types.Object, depth int) (*XObject, error) {
	deref, err := d.ctx.XRefTable.Dereference(obj)
	if err != nil {
		return nil, err
	}
	sd, ok := deref.(types.StreamDict)
	if !ok {
		return nil, nil
	}
	if sub := sd.NameEntry("Subtype"); sub == nil || *sub != "Form" {
		return nil, nil // images are handled elsewhere
	}
	if err := sd.Decode(); err != nil {
		return nil, err
	}
	x := &XObject{Name: name, Matrix: [6]float64{1, 0, 0, 1, 0, 0}, Content: sd.Content}
	if m := sd.ArrayEntry("Matrix"); m != nil && len(m) >= 6 {
		for i := 0; i < 6; i++ {
			if f, ok := m[i].(types.Float); ok {
				x.Matrix[i] = float64(f)
			} else if n, ok := m[i].(types.Integer); ok {
				x.Matrix[i] = float64(n)
			}
		}
	}
	// resources local to this XObject; a form may inherit the page's when absent
	res := sd.DictEntry("Resources")
	if len(res) == 0 {
		return x, nil
	}
	if fdict := res.DictEntry("Font"); fdict != nil {
		for fname, fobj := range fdict {
			fp, err := d.loadFont(fname, fobj)
			if err != nil || fp == nil {
				continue
			}
			x.Fonts = append(x.Fonts, *fp)
		}
	}
	x.XObjects = d.loadXObjects(res, depth+1)
	if os.Getenv("MEGREZ_DEBUG_XOBJ") != "" {
		fmt.Fprintf(os.Stderr, "xobj %s depth=%d content=%d fonts=%d nested=%d\n",
			name, depth, len(x.Content), len(x.Fonts), len(x.XObjects))
	}
	return x, nil
}

var _ = context.Background
var _ = fmt.Sprintf
var _ = model.NewDefaultConfiguration
