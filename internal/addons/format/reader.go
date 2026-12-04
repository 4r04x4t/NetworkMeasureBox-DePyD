package format

// The reader of the closed JSON subset of P-09 4.1 and the check phases of 4.2. Only the checker
// (internal/addons/check, a sandboxed process of its own) and the tests call it: the web
// component never parses an add-on file.

type valKind uint8

const (
	valStr valKind = iota + 1
	valInt
	valBool
	valObj
)

type node struct {
	kind valKind
	at   int // first byte of the value
	end  int // an object: its closing brace
	str  string
	num  int
	mems []member
}

type member struct {
	name   string
	nameAt int
	val    *node
}

type parser struct {
	b   []byte
	pos int
}

// fault ends parsing with one issue (phase C).
type fault struct{ code, at int }

func (p *parser) ws() {
	for p.pos < len(p.b) {
		switch p.b[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) peek() (byte, bool) {
	if p.pos >= len(p.b) {
		return 0, false
	}
	return p.b[p.pos], true
}

func (p *parser) syntax() *fault { return &fault{CodeSyntax, p.pos} }

func (p *parser) object(depth int) (*node, *fault) {
	if depth > maxDepth {
		return nil, &fault{CodeDepth, p.pos}
	}
	n := &node{kind: valObj, at: p.pos}
	p.pos++
	p.ws()
	if c, ok := p.peek(); ok && c == '}' {
		n.end = p.pos
		p.pos++
		return n, nil
	}
	for {
		m, f := p.member(n, depth)
		if f != nil {
			return nil, f
		}
		n.mems = append(n.mems, m)
		p.ws()
		c, ok := p.peek()
		switch {
		case ok && c == ',':
			p.pos++
			p.ws()
		case ok && c == '}':
			n.end = p.pos
			p.pos++
			return n, nil
		default:
			return nil, p.syntax()
		}
	}
}

func (p *parser) member(obj *node, depth int) (member, *fault) {
	var m member
	if c, ok := p.peek(); !ok || c != '"' {
		return m, p.syntax()
	}
	m.nameAt = p.pos
	name, f := p.str()
	if f != nil {
		return m, f
	}
	for _, o := range obj.mems {
		if o.name == name {
			return m, &fault{CodeDuplicateMember, m.nameAt}
		}
	}
	m.name = name
	p.ws()
	if c, ok := p.peek(); !ok || c != ':' {
		return m, p.syntax()
	}
	p.pos++
	p.ws()
	m.val, f = p.value(depth)
	return m, f
}

func (p *parser) value(depth int) (*node, *fault) {
	c, ok := p.peek()
	switch {
	case !ok:
		return nil, p.syntax()
	case c == '"':
		at := p.pos
		s, f := p.str()
		return &node{kind: valStr, at: at, str: s}, f
	case c == '{':
		return p.object(depth + 1)
	case c >= '0' && c <= '9':
		return p.integer()
	case c == 't' || c == 'f':
		return p.boolean()
	}
	return nil, p.syntax()
}

// str reads a string at its opening quote: printable ASCII without quote and backslash.
func (p *parser) str() (string, *fault) {
	p.pos++
	start := p.pos
	for n := 0; ; n++ {
		c, ok := p.peek()
		switch {
		case !ok:
			return "", p.syntax()
		case c == '"':
			p.pos++
			return string(p.b[start : p.pos-1]), nil
		case c < 0x20:
			return "", &fault{CodeControlChar, p.pos}
		case n == maxString:
			return "", &fault{CodeStringLength, p.pos}
		}
		p.pos++
	}
}

// integer: "0" / %x31-39 *2DIGIT.
func (p *parser) integer() (*node, *fault) {
	n := &node{kind: valInt, at: p.pos}
	if p.b[p.pos] == '0' {
		p.pos++
	} else {
		for d := 0; d < 3; d++ {
			c, ok := p.peek()
			if !ok || c < '0' || c > '9' {
				break
			}
			n.num = n.num*10 + int(c-'0')
			p.pos++
		}
	}
	if c, ok := p.peek(); ok && c >= '0' && c <= '9' {
		return nil, p.syntax()
	}
	return n, nil
}

func (p *parser) boolean() (*node, *fault) {
	n := &node{kind: valBool, at: p.pos}
	word := "false"
	if p.b[p.pos] == 't' {
		word, n.num = "true", 1
	}
	for i := 0; i < len(word); i++ {
		if c, ok := p.peek(); !ok || c != word[i] {
			return nil, p.syntax()
		}
		p.pos++
	}
	return n, nil
}

// phaseB: one pass over the bytes (P-09 4.2 phase B).
func phaseB(b []byte) *fault {
	for i, c := range b {
		switch {
		case c == '\\':
			return &fault{CodeBackslash, i}
		case c >= 0x80:
			return &fault{CodeNotASCII, i}
		case c == 0x7f || c < 0x20 && c != '\t' && c != '\n' && c != '\r':
			return &fault{CodeControlChar, i}
		}
	}
	return nil
}

// parseFile runs phases A to C; the top object or the one issue.
func parseFile(b []byte, limit int) (*node, *fault) {
	switch {
	case len(b) == 0:
		return nil, &fault{CodeEmpty, 0}
	case len(b) > limit:
		return nil, &fault{CodeTooLarge, limit}
	}
	if f := phaseB(b); f != nil {
		return nil, f
	}
	p := &parser{b: b}
	p.ws()
	if c, ok := p.peek(); !ok || c != '{' {
		return nil, p.syntax()
	}
	top, f := p.object(1)
	if f != nil {
		return nil, f
	}
	p.ws()
	if p.pos != len(b) {
		return nil, p.syntax()
	}
	return top, nil
}
