package specjson

import (
	"strconv"
	"strings"
)

// Path is a JSON pointer built one step at a time without copying: a step costs one small
// allocation whatever the length of the names above it, and the text is written only when a
// finding needs it (String). A nil *Path is the document root ("").
type Path struct {
	parent *Path
	name   string
	index  int
	isItem bool
	depth  int
}

// Name returns the path of the member name below p.
func (p *Path) Name(name string) *Path {
	return &Path{parent: p, name: name, depth: p.Depth() + 1}
}

// Names returns the path of several member names below p.
func (p *Path) Names(names ...string) *Path {
	for _, n := range names {
		p = p.Name(n)
	}
	return p
}

// Index returns the path of the array item i below p.
func (p *Path) Index(i int) *Path {
	return &Path{parent: p, index: i, isItem: true, depth: p.Depth() + 1}
}

// Depth is the number of steps of p.
func (p *Path) Depth() int {
	if p == nil {
		return 0
	}
	return p.depth
}

// String writes the pointer (RFC 6901), escaping '~' and '/'.
func (p *Path) String() string {
	steps := make([]*Path, p.Depth())
	for q := p; q != nil; q = q.parent {
		steps[q.depth-1] = q
	}
	var b strings.Builder
	for _, s := range steps {
		if s.isItem {
			b.WriteString("/" + strconv.Itoa(s.index))
			continue
		}
		b.WriteString(Pointer(s.name))
	}
	return b.String()
}
