package enhance

import (
	"image"
	"image/draw"
	"image/png"
	"io"
	"os"
)

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// CropPixels returns the sub-image for a box given in pixels, padded and clamped
// to the page. Re-reading a region rather than a whole page is what makes L2
// affordable: a dubious table cell costs a few hundred pixels, not an A4 page.
func CropPixels(src image.Image, x, y, w, h, pad int) image.Image {
	b := src.Bounds()
	x0, y0 := x-pad, y-pad
	x1, y1 := x+w+pad, y+h+pad
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	if x1 <= x0 || y1 <= y0 {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	draw.Draw(dst, dst.Bounds(), src, image.Pt(x0, y0), draw.Src)
	return dst
}

var _ io.Writer = (*os.File)(nil)
