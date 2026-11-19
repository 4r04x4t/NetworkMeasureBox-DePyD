package redact

import (
	"math"
	"sort"
)

// automaton is an Aho-Corasick automaton over bytes (brief 5.3 point 5): the root keeps a dense
// 256-entry row (the hot path for text without matches); every other state keeps a sorted edge
// list searched by binary search (the brief's fallback form, about 12 bytes per state plus 5 per
// edge), with fail links and the dictionary link to the next state on the fail chain that ends a
// pattern. States are int32: their number is bounded by the needle-byte limit of 4.11.
type automaton struct {
	root  [256]int32
	first []int32 // edges of state s: edgeB/edgeN[first[s]:first[s+1]]
	edgeB []byte
	edgeN []int32
	fail  []int32
	own   []int32 // the pattern ending in s, or -1
	dict  []int32 // next state on the fail chain with own >= 0, or 0
	pats  []pattern
}

// pattern is one needle form in the automaton.
type pattern struct {
	kind     Kind
	length   int  // bytes of the form as fed to the automaton
	runes    int  // runes of the form (folded automaton: to find the start in the text)
	boundary bool // a 3-byte folding needle: token boundaries only
	key      int  // index of the needle it came from
}

// i32 converts a state or index that the needle limits keep far below 2^31.
func i32(n int) int32 {
	if n < 0 || n > math.MaxInt32 {
		panic("redact: automaton index out of range")
	}
	return int32(n) // #nosec G115 -- range checked on the line above
}

type buildEdge struct {
	b    byte
	next int
}

// newAutomaton builds the automaton over the forms; pats[i] describes forms[i]. Identical forms
// keep the pattern of the higher kind (the lower Kind value).
func newAutomaton(forms [][]byte, pats []pattern) *automaton {
	children := [][]buildEdge{nil}
	own := []int32{-1}
	a := &automaton{}
	for i, f := range forms {
		s := 0
		for _, c := range f {
			s = childOrAdd(&children, &own, s, c)
		}
		if own[s] < 0 || pats[i].kind < a.pats[own[s]].kind {
			own[s] = i32(len(a.pats))
			a.pats = append(a.pats, pats[i])
		}
	}
	a.own = own
	a.compact(children)
	a.links(children)
	return a
}

func childOrAdd(children *[][]buildEdge, own *[]int32, s int, c byte) int {
	for _, e := range (*children)[s] {
		if e.b == c {
			return e.next
		}
	}
	n := len(*children)
	*children = append(*children, nil)
	*own = append(*own, -1)
	(*children)[s] = append((*children)[s], buildEdge{c, n})
	return n
}

func (a *automaton) compact(children [][]buildEdge) {
	a.first = make([]int32, len(children)+1)
	for s, es := range children {
		sort.Slice(es, func(i, j int) bool { return es[i].b < es[j].b })
		a.first[s] = i32(len(a.edgeB))
		for _, e := range es {
			a.edgeB = append(a.edgeB, e.b)
			a.edgeN = append(a.edgeN, i32(e.next))
		}
	}
	a.first[len(children)] = i32(len(a.edgeB))
	for _, e := range children[0] {
		a.root[e.b] = i32(e.next)
	}
}

// links sets the fail and dictionary links breadth first.
func (a *automaton) links(children [][]buildEdge) {
	a.fail = make([]int32, len(children))
	a.dict = make([]int32, len(children))
	queue := make([]int, 0, len(children))
	for _, e := range children[0] {
		queue = append(queue, e.next)
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, e := range children[s] {
			f := a.step(a.fail[s], e.b)
			a.fail[e.next] = f
			if a.own[f] >= 0 {
				a.dict[e.next] = f
			} else {
				a.dict[e.next] = a.dict[f]
			}
			queue = append(queue, e.next)
		}
	}
}

// edge returns the child of s over c, or -1.
func (a *automaton) edge(s int32, c byte) int32 {
	lo, hi := int(a.first[s]), int(a.first[s+1])
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		switch {
		case a.edgeB[m] == c:
			return a.edgeN[m]
		case a.edgeB[m] < c:
			lo = m + 1
		default:
			hi = m
		}
	}
	return -1
}

// step is the automaton's transition.
func (a *automaton) step(s int32, c byte) int32 {
	for s != 0 {
		if t := a.edge(s, c); t >= 0 {
			return t
		}
		s = a.fail[s]
	}
	return a.root[c]
}

// matches calls fn for every pattern that ends in state s.
func (a *automaton) matches(s int32, fn func(p *pattern)) {
	if a.own[s] < 0 {
		s = a.dict[s]
	}
	for s != 0 {
		fn(&a.pats[a.own[s]])
		s = a.dict[s]
	}
}

// states is the number of states (for the resource figures).
func (a *automaton) states() int { return len(a.fail) }
