package officedoc

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

// ReadMedia returns the bytes of the images a document embeds, in the order the
// block list references them. A .docx full of screenshots carries no text at
// all — its content is those pictures, and the only way to get words out is to
// OCR them, which needs the bytes.
func ReadMedia(file string, rids []string) ([][]byte, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("officedoc: open %s: %w", file, err)
	}
	defer zr.Close()

	base := ""
	switch strings.ToLower(path.Ext(file)) {
	case ".docx", ".docm":
		base = "word/document.xml"
	case ".pptx", ".pptm":
		base = "ppt/presentation.xml"
	default:
		return nil, fmt.Errorf("officedoc: media extraction not supported for %s", path.Ext(file))
	}
	relsPath := path.Join(path.Dir(base), "_rels", path.Base(base)+".rels")

	relsFile, err := findZip(zr, relsPath)
	if err != nil {
		return nil, fmt.Errorf("officedoc: no relationships part: %w", err)
	}
	raw, err := readZip(relsFile)
	if err != nil {
		return nil, err
	}
	// rId → part name, resolved relative to the part that owns the rels file.
	var rels struct {
		Rels []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(raw, &rels); err != nil {
		return nil, fmt.Errorf("officedoc: parse relationships: %w", err)
	}
	targets := make(map[string]string, len(rels.Rels))
	for _, r := range rels.Rels {
		t := r.Target
		if strings.HasPrefix(t, "/") {
			t = strings.TrimPrefix(t, "/")
		} else {
			t = path.Join(path.Dir(base), t)
		}
		targets[r.ID] = t
	}

	out := make([][]byte, 0, len(rids))
	for _, rid := range rids {
		part, ok := targets[rid]
		if !ok {
			out = append(out, nil)
			continue
		}
		f, err := findZip(zr, part)
		if err != nil {
			out = append(out, nil)
			continue
		}
		b, err := readZip(f)
		if err != nil {
			out = append(out, nil)
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

func findZip(zr *zip.ReadCloser, name string) (*zip.File, error) {
	// package part names are case-insensitive in practice (WPS and LibreOffice
	// differ from Word), so compare folded.
	for _, f := range zr.File {
		if strings.EqualFold(f.Name, name) {
			return f, nil
		}
	}
	return nil, fmt.Errorf("part %q not found", name)
}

func readZip(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 64<<20))
}
