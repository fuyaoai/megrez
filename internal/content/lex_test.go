package content

import "testing"

func TestLexerBasics(t *testing.T) {
	src := []byte(`(a\(b\)c) <414243> /Name [1 2 -3.5] Tj 0.5 TJ`)
	lx := NewLexer(src)
	want := []struct {
		kind Kind
		str  string
	}{
		{KString, "a(b)c"},
		{KString, "ABC"},
		{KName, "Name"},
		{KArrayOpen, ""},
		{KNumber, ""},
		{KNumber, ""},
		{KNumber, ""},
		{KArrayClose, ""},
		{KOp, "Tj"},
		{KNumber, ""},
		{KOp, "TJ"},
	}
	for i, w := range want {
		tok := lx.Next()
		if tok.Kind != w.kind {
			t.Fatalf("token %d kind = %v, want %v", i, tok.Kind, w.kind)
		}
		if w.str != "" && string(tok.Str) != w.str {
			t.Fatalf("token %d = %q, want %q", i, tok.Str, w.str)
		}
	}
}

func TestLexerInlineImage(t *testing.T) {
	src := []byte("BI /W 1 /H 1 ID \x00\x01 EI Q")
	lx := NewLexer(src)
	var ops []string
	var images int
	for {
		tok := lx.Next()
		if tok.Kind == KEOF {
			break
		}
		if tok.Kind == KOp {
			ops = append(ops, string(tok.Str))
			if string(tok.Str) == "EI" {
				images++
			}
		}
	}
	if images != 1 {
		t.Fatalf("expected 1 inline image to be skipped, got %d (%v)", images, ops)
	}
}

func TestNormalizeGlyph(t *testing.T) {
	// Kangxi radical 目 (U+2F6C) must become 目 (U+76EE)
	if got := normalizeGlyph("\u2F6C"); got != "目" {
		t.Fatalf("kangxi normalization failed: %q", got)
	}
	// full-width punctuation must be preserved
	if got := normalizeGlyph("，。！"); got != "，。！" {
		t.Fatalf("full-width punctuation was changed: %q", got)
	}
}
