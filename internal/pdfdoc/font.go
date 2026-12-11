package pdfdoc

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// loadFont builds a Font from a resource entry.
func (d *Doc) loadFont(name string, obj types.Object) (*Font, error) {
	o, err := d.ctx.XRefTable.Dereference(obj)
	if err != nil {
		return nil, err
	}
	fd, ok := asDict(o)
	if !ok {
		return nil, fmt.Errorf("font %s is not a dict", name)
	}
	f := &Font{Name: name, ToUni: map[uint32]string{}, Widths: map[uint32]float64{}}
	if s := fd.NameEntry("Subtype"); s != nil {
		f.Subtype = *s
	}
	if s := fd.NameEntry("BaseFont"); s != nil {
		f.BaseFont = *s
	}

	// ToUnicode CMap (works for both simple and composite fonts)
	if obj, ok := fd.Find("ToUnicode"); ok {
		if content, err := d.streamBytes(obj); err == nil {
			f.ToUni = parseToUnicode(content)
		}
	}

	if f.Subtype == "Type0" {
		f.Vertical = true // refined below: Identity-V means vertical
		if enc := fd.NameEntry("Encoding"); enc != nil {
			f.Vertical = strings.HasSuffix(*enc, "-V")
		}
		descs := fd.ArrayEntry("DescendantFonts")
		if len(descs) > 0 {
			if dd, ok := d.derefDict(descs[0]); ok {
				// default width
				if dw := dd.IntEntry("DW"); dw != nil {
					f.Widths[0] = float64(*dw)
				} else {
					f.Widths[0] = 1000
				}
				// W array: [ c [w1 w2 ...] | cFirst cLast w ]
				if w := dd.ArrayEntry("W"); len(w) > 0 {
					parseWArray(d, w, f.Widths)
				}
				if info := dd.DictEntry("FontDescriptor"); len(info) > 0 {
					if fl := info.IntEntry("Flags"); fl != nil {
						f.Flags = uint32(*fl)
					}
				}
			}
		}
		return f, nil
	}

	// simple fonts: FirstChar + Widths
	first := 0
	if fc := fd.IntEntry("FirstChar"); fc != nil {
		first = *fc
	}
	if w := fd.ArrayEntry("Widths"); len(w) > 0 {
		for i, obj := range w {
			if n, err := d.ctx.XRefTable.DereferenceNumber(obj); err == nil {
				f.Widths[uint32(first+i)] = float64(n)
			}
		}
	}
	if dsc := fd.DictEntry("FontDescriptor"); len(dsc) > 0 {
		if fl := dsc.IntEntry("Flags"); fl != nil {
			f.Flags = uint32(*fl)
		}
	}
	return f, nil
}

func (d *Doc) derefDict(o types.Object) (types.Dict, bool) {
	v, err := d.ctx.XRefTable.Dereference(o)
	if err != nil {
		return nil, false
	}
	return asDict(v)
}

func asDict(o types.Object) (types.Dict, bool) {
	switch t := o.(type) {
	case types.Dict:
		return t, true
	case *types.Dict:
		return *t, true
	}
	return nil, false
}

func (d *Doc) streamBytes(obj types.Object) ([]byte, error) {
	o, err := d.ctx.XRefTable.Dereference(obj)
	if err != nil {
		return nil, err
	}
	var sd *types.StreamDict
	switch t := o.(type) {
	case *types.StreamDict:
		sd = t
	case types.StreamDict:
		sd = &t
	default:
		return nil, fmt.Errorf("not a stream: %T", o)
	}
	if err := sd.Decode(); err != nil {
		return nil, err
	}
	return sd.Content, nil
}

func parseWArray(d *Doc, arr types.Array, out map[uint32]float64) {
	i := 0
	for i < len(arr) {
		c0, err := d.ctx.XRefTable.DereferenceInteger(arr[i])
		if err != nil {
			i++
			continue
		}
		if i+1 >= len(arr) {
			break
		}
		if sub := arr[i+1]; true {
			if a, ok := sub.(types.Array); ok {
				for j, obj := range a {
					if w, err := d.ctx.XRefTable.DereferenceNumber(obj); err == nil {
						out[uint32(int(*c0)+j)] = float64(w)
					}
				}
				i += 2
				continue
			}
		}
		if i+2 >= len(arr) {
			break
		}
		c1, err1 := d.ctx.XRefTable.DereferenceInteger(arr[i+1])
		w, err2 := d.ctx.XRefTable.DereferenceNumber(arr[i+2])
		if err1 == nil && err2 == nil {
			for c := *c0; c <= *c1 && c-*c0 < 65536; c++ {
				out[uint32(c)] = float64(w)
			}
		}
		i += 3
	}
}

// parseToUnicode parses a CMap (bfchar / bfrange sections).
func parseToUnicode(b []byte) map[uint32]string {
	m := make(map[uint32]string, 256)
	toks := tokenizeCMap(b)
	for i := 0; i < len(toks); i++ {
		switch toks[i] {
		case "beginbfchar":
			i++
			for i+1 < len(toks) && toks[i] != "endbfchar" {
				src := toks[i]
				dst := toks[i+1]
				if code, ok := hexCode(src); ok {
					m[code] = utf16HexToString(dst)
				}
				i += 2
			}
		case "beginbfrange":
			i++
			for i+2 < len(toks) && toks[i] != "endbfrange" {
				lo, ok1 := hexCode(toks[i])
				hi, ok2 := hexCode(toks[i+1])
				if !ok1 || !ok2 || hi < lo || hi-lo > 65535 {
					i++
					continue
				}
				if toks[i+2] == "[" {
					j := i + 3
					for c := lo; j < len(toks) && toks[j] != "]" && c <= hi; c, j = c+1, j+1 {
						m[c] = utf16HexToString(toks[j])
					}
					i = j
					continue
				}
				base := utf16HexToRunes(toks[i+2])
				for c := lo; c <= hi; c++ {
					if len(base) > 0 {
						r := append([]rune(nil), base...)
						r[len(r)-1] += rune(c - lo)
						m[c] = string(r)
					}
				}
				i += 3
			}
		}
	}
	return m
}

func tokenizeCMap(b []byte) []string {
	var out []string
	i := 0
	for i < len(b) {
		c := b[i]
		switch {
		case c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0:
			i++
		case c == '<':
			j := i + 1
			for j < len(b) && b[j] != '>' {
				j++
			}
			out = append(out, string(b[i:min(j+1, len(b))]))
			i = j + 1
		case c == '[' || c == ']':
			out = append(out, string(c))
			i++
		case c == '%':
			for i < len(b) && b[i] != '\n' {
				i++
			}
		default:
			j := i
			for j < len(b) && !strings.ContainsRune(" \n\r\t\f<>[]%", rune(b[j])) {
				j++
			}
			if j == i {
				i++
				continue
			}
			out = append(out, string(b[i:j]))
			i = j
		}
	}
	return out
}

func hexCode(s string) (uint32, bool) {
	if !strings.HasPrefix(s, "<") {
		// octal-free: CMap codes are hex strings; accept bare integers too
		if n, err := strconv.ParseUint(s, 10, 32); err == nil {
			return uint32(n), true
		}
		return 0, false
	}
	h := strings.Trim(s, "<>")
	if h == "" || len(h) > 8 {
		return 0, false
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return 0, false
	}
	return uint32(n), true
}

func utf16HexToString(s string) string {
	return string(utf16HexToRunes(s))
}

func utf16HexToRunes(s string) []rune {
	h := strings.Trim(s, "<>")
	if h == "" {
		return nil
	}
	if len(h)%4 != 0 {
		// pad to 4
		h = strings.Repeat("0", (4-len(h)%4)%4) + h
	}
	var out []rune
	for i := 0; i+4 <= len(h); i += 4 {
		n, err := strconv.ParseUint(h[i:i+4], 16, 32)
		if err != nil {
			return out
		}
		r := rune(n)
		// surrogate pair
		if r >= 0xD800 && r <= 0xDBFF && i+8 <= len(h) {
			n2, err := strconv.ParseUint(h[i+4:i+8], 16, 32)
			if err == nil && n2 >= 0xDC00 && n2 <= 0xDFFF {
				out = append(out, 0x10000+((r-0xD800)<<10)+(rune(n2)-0xDC00))
				i += 4
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
