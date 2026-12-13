package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// isImage reports whether the path is a single-image file we can wrap into a PDF.
func isImage(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".tif", ".tiff", ".bmp", ".webp":
		return true
	}
	return false
}

// imageToPDF wraps an image into a one-page PDF so it goes through the ordinary
// pipeline: the page has no text layer, the router sends it to OCR, and the
// evidence file comes back with page 1 and a bounding box like any other PDF.
// Doing it here (instead of teaching every downstream component about images)
// keeps one code path.
func imageToPDF(src string) (string, func(), error) {
	tmp, err := os.CreateTemp("", "megrez-img-*.pdf")
	if err != nil {
		return "", nil, err
	}
	// pdfcpu appends to an existing file, so the destination must not exist yet
	tmp.Close()
	os.Remove(tmp.Name())
	conf := model.NewDefaultConfiguration()
	// "full" makes the page exactly the image, so the OCR sees it at its own
	// aspect ratio instead of being letterboxed onto A4.
	// "full" makes the image fill the page, so OCR sees it at its own aspect
	// ratio instead of being letterboxed onto A4.
	imp, err := api.Import("form:A4, pos:full", types.POINTS)
	if err != nil {
		os.Remove(tmp.Name())
		return "", nil, err
	}
	if err := api.ImportImagesFile(context.Background(), []string{src}, tmp.Name(), imp, conf); err != nil {
		os.Remove(tmp.Name())
		return "", nil, fmt.Errorf("wrap image: %w", err)
	}
	return tmp.Name(), func() { os.Remove(tmp.Name()) }, nil
}
