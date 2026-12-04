package format

import "strings"

// The style sheet of a theme package (format nmb-theme/2, package P-09t). The sheet is read by a
// small tokenizer and written again from its tokens (CanonCSS): comments go, white space shrinks,
// function and at-rule names are lower case and every data URI is re-encoded. Nothing that can
// fetch, run or escape is let through:
//
//   - bytes: printable ASCII, tab and line ends only; no backslash (no CSS escape can hide a
//     word), no "<" (no closing tag can appear if the sheet is ever inlined);
//   - at-rules: only @media, @supports, @keyframes and @container (no @import, @font-face,
//     @namespace, @charset, @page, @layer, @property);
//   - functions: a closed list (no expression(), image-set(), image(), element(), attr(), env(),
//     paint(), src()); url() only with a quoted data URI of a PNG, JPEG, GIF or WebP image whose
//     bytes start with the type's magic number, ImageLimit bytes each, ImagesLimit in all;
//   - strings: at most 64 letters, digits, spaces, "-" and "_" (font names);
//   - words: none holding "binding", "behavior", "expression" or "javascript", in any case;
//   - brackets balanced, blocks nested at most cssMaxDepth, at most cssMaxRules blocks.

// CSS limits.
const (
	// CSSLimit is the byte limit of a theme's style sheet.
	CSSLimit = 24576
	// ImageLimit is the decoded size limit of one data URI image; ImagesLimit of all of them.
	ImageLimit  = 8192
	ImagesLimit = 16384
	cssMaxDepth = 3
	cssMaxParen = 8
	cssMaxRules = 1000
	cssMaxStr   = 64
)

type ctok struct {
	kind byte // 'w' word, 'f' function name, '@' at-keyword, 's' string, 'u' url, 'p' punctuation, ' ' space
	text string
	at   int
}

type cssReader struct {
	b      []byte
	pos    int
	toks   []ctok
	images int
	fault  *fault
}

func (r *cssReader) fail(code, at int) {
	if r.fault == nil {
		r.fault = &fault{code, at}
	}
}

// cssBytes is the byte pass: the first byte that is not allowed, or nil.
func cssBytes(b []byte) *fault {
	for i, c := range b {
		switch {
		case c == '\\':
			return &fault{CodeBackslash, i}
		case c >= 0x80:
			return &fault{CodeNotASCII, i}
		case c == 0x7f || c < 0x20 && c != '\t' && c != '\n' && c != '\r':
			return &fault{CodeControlChar, i}
		case c == '<':
			return &fault{CodeCSSChar, i}
		}
	}
	return nil
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isWordByte(c byte) bool {
	return isAlnum(c) || c == '-' || c == '_' || c == '.' || c == '%' || c == '#' || c == '!'
}

func (r *cssReader) space() {
	if n := len(r.toks); n > 0 && r.toks[n-1].kind != ' ' {
		r.toks = append(r.toks, ctok{kind: ' ', text: " ", at: r.pos})
	}
}

// comment skips "/*...*/"; false when it is not closed.
func (r *cssReader) comment() bool {
	end := strings.Index(string(r.b[r.pos+2:]), "*/")
	if end < 0 {
		return false
	}
	r.pos += end + 4
	return true
}

// plainText: a string outside url() holds only letters, digits, space, "-" and "_" (font names;
// no markup, no at-rule or function can hide in it).
func plainText(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !isAlnum(c) && c != ' ' && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// tokens runs the tokenizer; r.fault holds the first fault.
func (r *cssReader) tokens() {
	for r.pos < len(r.b) && r.fault == nil {
		c, at := r.b[r.pos], r.pos
		switch {
		case isSpace(c):
			r.space()
			r.pos++
		case c == '/' && r.pos+1 < len(r.b) && r.b[r.pos+1] == '*':
			if !r.comment() {
				r.fail(CodeSyntax, at)
			}
			r.space()
		case c == '"' || c == '\'':
			s, ok := r.rawStr()
			switch {
			case !ok:
				r.fail(CodeSyntax, at)
			case len(s) > cssMaxStr:
				r.fail(CodeStringLength, at)
			case !plainText(s):
				r.fail(CodeCSSChar, at)
			}
			r.toks = append(r.toks, ctok{kind: 's', text: string(c) + s + string(c), at: at})
		case c == '@':
			r.pos++
			r.word('@', at)
		case isWordByte(c):
			r.word('w', at)
		default:
			r.pos++
			r.toks = append(r.toks, ctok{kind: 'p', text: string(c), at: at})
		}
	}
}

// word reads a run of word bytes; a word right before "(" is a function name.
func (r *cssReader) word(kind byte, at int) {
	start := r.pos
	for r.pos < len(r.b) && isWordByte(r.b[r.pos]) {
		r.pos++
	}
	w := string(r.b[start:r.pos])
	if bannedWord(strings.ToLower(w)) {
		r.fail(CodeCSSWord, at)
		return
	}
	switch {
	case kind == '@':
		if !allowedAt(strings.ToLower(w)) {
			r.fail(CodeCSSAtRule, at)
		}
		r.toks = append(r.toks, ctok{kind: '@', text: "@" + strings.ToLower(w), at: at})
	case r.pos < len(r.b) && r.b[r.pos] == '(':
		r.function(strings.ToLower(w), at)
	default:
		r.toks = append(r.toks, ctok{kind: 'w', text: w, at: at})
	}
}

func (r *cssReader) function(name string, at int) {
	if !allowedFunction(name) {
		r.fail(CodeCSSFunction, at)
		return
	}
	if name != "url" {
		r.toks = append(r.toks, ctok{kind: 'f', text: name, at: at})
		return
	}
	r.pos++ // "("
	for r.pos < len(r.b) && isSpace(r.b[r.pos]) {
		r.pos++
	}
	if r.pos >= len(r.b) || (r.b[r.pos] != '"' && r.b[r.pos] != '\'') {
		r.fail(CodeCSSURL, at)
		return
	}
	s, ok := r.rawStr()
	for r.pos < len(r.b) && isSpace(r.b[r.pos]) {
		r.pos++
	}
	if !ok || r.pos >= len(r.b) || r.b[r.pos] != ')' {
		r.fail(CodeCSSURL, at)
		return
	}
	r.pos++
	canon, n, ok := dataImage(s)
	if !ok || r.images+n > ImagesLimit {
		r.fail(CodeCSSURL, at)
		return
	}
	r.images += n
	r.toks = append(r.toks, ctok{kind: 'u', text: `url("` + canon + `")`, at: at})
}

// rawStr is a string of any length (a data URI); a line end inside ends it with false.
func (r *cssReader) rawStr() (string, bool) {
	q, start := r.b[r.pos], r.pos+1
	for i := start; i < len(r.b); i++ {
		switch r.b[i] {
		case q:
			r.pos = i + 1
			return string(r.b[start:i]), true
		case '\n', '\r':
			return "", false
		}
	}
	return "", false
}

// structure checks the brackets, the depth and the number of blocks.
func (r *cssReader) structure() {
	var stack []byte
	blocks, braces := 0, 0
	for _, t := range r.toks {
		if t.kind != 'p' {
			continue
		}
		switch t.text {
		case "{":
			blocks, braces = blocks+1, braces+1
			if braces > cssMaxDepth {
				r.fail(CodeDepth, t.at)
				return
			}
			if blocks > cssMaxRules {
				r.fail(CodeTooLarge, t.at)
				return
			}
			stack = append(stack, '}')
		case "(":
			stack = append(stack, ')')
		case "[":
			stack = append(stack, ']')
		case "}", ")", "]":
			if len(stack) == 0 || stack[len(stack)-1] != t.text[0] {
				r.fail(CodeSyntax, t.at)
				return
			}
			if t.text == "}" {
				braces--
			}
			stack = stack[:len(stack)-1]
		}
		if parens(stack) > cssMaxParen {
			r.fail(CodeDepth, t.at)
			return
		}
	}
	if len(stack) != 0 {
		r.fail(CodeSyntax, len(r.b))
	}
}

func parens(stack []byte) int {
	n := 0
	for _, c := range stack {
		if c != '}' {
			n++
		}
	}
	return n
}

// tight: no space is needed next to these.
func tight(t ctok) bool {
	return t.kind == 'p' && strings.Contains("{};,", t.text)
}

// write joins the tokens: one space only where the sheet had space and neither side is tight;
// a line feed after each "}".
func (r *cssReader) write() string {
	var b strings.Builder
	for i, t := range r.toks {
		if t.kind == ' ' {
			if i == 0 || i == len(r.toks)-1 || tight(r.toks[i-1]) || tight(r.toks[i+1]) {
				continue
			}
		}
		b.WriteString(t.text)
		if t.kind == 'p' && t.text == "}" {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// CanonCSS checks a style sheet and writes its canonical form; ok false with the fault's code
// and byte offset. The canonical form of a canonical sheet is itself.
func CanonCSS(b []byte) (string, Issue, bool) {
	if len(b) > CSSLimit {
		return "", Issue{Code: CodeTooLarge, At: CSSLimit}, false
	}
	if f := cssBytes(b); f != nil {
		return "", Issue{Code: uint16(f.code), At: uint16(f.at)}, false
	}
	r := &cssReader{b: b}
	r.tokens()
	if r.fault == nil {
		r.structure()
	}
	if r.fault != nil {
		return "", Issue{Code: uint16(r.fault.code), At: uint16(r.fault.at)}, false
	}
	out := r.write()
	if len(out) > CSSLimit {
		return "", Issue{Code: CodeTooLarge, At: CSSLimit}, false
	}
	return out, Issue{}, true
}
