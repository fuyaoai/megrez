// Package content tokenizes and interprets PDF page content streams.
package content

import (
	"bytes"
	"strconv"
)

// Kind of token.
type Kind int

const (
	KEOF Kind = iota
	KNumber
	KString // literal or hex string (decoded bytes)
	KName   // /Name without the slash
	KArrayOpen
	KArrayClose
	KDictOpen
	KDictClose
	KOp // operator
)

// Token is a lexical unit.
type Token struct {
	Kind Kind
	Num  float64
	Str  []byte // KString raw bytes, KName name, KOp operator
	IsInt bool
}

// Lexer walks a content stream.
type Lexer struct {
	b   []byte
	i   int
	buf []Token // pending tokens emitted by helpers (inline images)
}

// NewLexer returns a lexer over b.
func NewLexer(b []byte) *Lexer { return &Lexer{b: b} }

func isSpace(c byte) bool {
	switch c {
	case 0, 9, 10, 12, 13, 32:
		return true
	}
	return false
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

// Next returns the next token.
func (l *Lexer) Next() Token {
	if len(l.buf) > 0 {
		t := l.buf[0]
		l.buf = l.buf[1:]
		return t
	}
	for l.i < len(l.b) {
		c := l.b[l.i]
		if isSpace(c) {
			l.i++
			continue
		}
		if c == '%' {
			for l.i < len(l.b) && l.b[l.i] != '\n' && l.b[l.i] != '\r' {
				l.i++
			}
			continue
		}
		break
	}
	if l.i >= len(l.b) {
		return Token{Kind: KEOF}
	}
	c := l.b[l.i]
	switch {
	case c == '/':
		l.i++
		start := l.i
		for l.i < len(l.b) && !isSpace(l.b[l.i]) && !isDelim(l.b[l.i]) {
			l.i++
		}
		return Token{Kind: KName, Str: l.b[start:l.i]}
	case c == '(':
		return Token{Kind: KString, Str: l.readLiteral()}
	case c == '<':
		if l.i+1 < len(l.b) && l.b[l.i+1] == '<' {
			l.i += 2
			return Token{Kind: KDictOpen}
		}
		return Token{Kind: KString, Str: l.readHex()}
	case c == '>':
		if l.i+1 < len(l.b) && l.b[l.i+1] == '>' {
			l.i += 2
			return Token{Kind: KDictClose}
		}
		l.i++
		return l.Next()
	case c == '[':
		l.i++
		return Token{Kind: KArrayOpen}
	case c == ']':
		l.i++
		return Token{Kind: KArrayClose}
	case c == '{' || c == '}':
		l.i++ // PostScript procedure braces: skip
		return l.Next()
	case c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.':
		start := l.i
		l.i++
		for l.i < len(l.b) && !isSpace(l.b[l.i]) && !isDelim(l.b[l.i]) {
			l.i++
		}
		s := string(l.b[start:l.i])
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			// concatenated numbers like "1.2.3" — take the longest valid prefix
			for cut := len(s) - 1; cut > 0; cut-- {
				if v, e := strconv.ParseFloat(s[:cut], 64); e == nil {
					n, err = v, nil
					l.i = start + cut
					break
				}
			}
		}
		if err != nil {
			return Token{Kind: KOp, Str: []byte(s)}
		}
		return Token{Kind: KNumber, Num: n, IsInt: !bytes.ContainsRune([]byte(s), '.')}
	default:
		start := l.i
		l.i++
		for l.i < len(l.b) && !isSpace(l.b[l.i]) && !isDelim(l.b[l.i]) {
			l.i++
		}
		op := string(l.b[start:l.i])
		if op == "ID" {
			// inline image data: skip to EI
			j := l.i + 1
			for j+1 < len(l.b) {
				if isSpace(l.b[j]) && l.b[j+1] == 'E' && j+2 < len(l.b) && l.b[j+2] == 'I' {
					l.i = j + 3
					l.buf = append(l.buf, Token{Kind: KOp, Str: []byte("EI")})
					break
				}
				j++
			}
		}
		return Token{Kind: KOp, Str: []byte(op)}
	}
}

// readLiteral reads a (...) string with escapes and balanced parens.
func (l *Lexer) readLiteral() []byte {
	l.i++ // (
	depth := 1
	var out []byte
	for l.i < len(l.b) {
		c := l.b[l.i]
		switch {
		case c == '\\':
			l.i++
			if l.i >= len(l.b) {
				return out
			}
			e := l.b[l.i]
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '(', ')', '\\':
				out = append(out, e)
			case '\n', '\r':
				// line continuation
			case '0', '1', '2', '3', '4', '5', '6', '7':
				v := 0
				for k := 0; k < 3 && l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '7'; k++ {
					v = v*8 + int(l.b[l.i]-'0')
					l.i++
				}
				out = append(out, byte(v))
				l.i--
			default:
				out = append(out, e)
			}
			l.i++
		case c == '(':
			depth++
			out = append(out, c)
			l.i++
		case c == ')':
			depth--
			if depth == 0 {
				l.i++
				return out
			}
			out = append(out, c)
			l.i++
		default:
			out = append(out, c)
			l.i++
		}
	}
	return out
}

func (l *Lexer) readHex() []byte {
	l.i++ // <
	var hex []byte
	for l.i < len(l.b) && l.b[l.i] != '>' {
		c := l.b[l.i]
		if !isSpace(c) {
			hex = append(hex, c)
		}
		l.i++
	}
	l.i++ // >
	if len(hex)%2 == 1 {
		hex = append(hex, '0')
	}
	out := make([]byte, 0, len(hex)/2)
	for i := 0; i+1 < len(hex); i += 2 {
		v, err := strconv.ParseUint(string(hex[i:i+2]), 16, 8)
		if err != nil {
			continue
		}
		out = append(out, byte(v))
	}
	return out
}
