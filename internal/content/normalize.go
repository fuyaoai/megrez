package content

import (
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// normalizeGlyph fixes the two most common text-layer defects without touching
// legitimate full-width punctuation:
//   - Kangxi radicals (U+2E80–U+2FDF) that encoders use instead of ideographs
//   - CJK compatibility ideographs (U+F900–U+FAFF)
func normalizeGlyph(s string) string {
	if s == "" {
		return s
	}
	needs := false
	for _, r := range s {
		if (r >= 0x2E80 && r <= 0x2FDF) || (r >= 0xF900 && r <= 0xFAFF) {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case (r >= 0x2E80 && r <= 0x2FDF) || (r >= 0xF900 && r <= 0xFAFF):
			m := []rune(norm.NFKC.String(string(r)))
			if len(m) == 1 && unicode.Is(unicode.Han, m[0]) {
				out = append(out, m[0])
				continue
			}
		}
		out = append(out, r)
	}
	return string(out)
}
