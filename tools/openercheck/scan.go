package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strconv"
	"strings"
)

// Finding is one place where a product package names the file without a row of the allow-list
// that allows it, or where a read-only opener's file also writes.
type Finding struct {
	File    string // slash path relative to the module root
	Line    int
	Package string
	Literal string // the text that names the file, or the write call
	Why     string // what the place does wrong
}

// The reasons of a finding.
const (
	whyNames     = "names %q but is not in the allow-list"
	whyEntry     = "names the entry %q, which none of its rows of the allow-list opens"
	whyParts     = "holds the parts of %q as constants (a name built from them)"
	whyEmbed     = "embeds a file that names %q"
	whyReadWrite = "is a read-only opener, but this file names the file and holds the write %q"
)

// Scan type-checks the module below root (module path mod) and returns the findings of its
// product packages: the non-test files outside the test bed (internal/testbed/) and the
// development tools (tools/), as for hermeticcheck.
func Scan(root, mod string, a *AllowList) ([]Finding, error) {
	fset := token.NewFileSet()
	pkgs, err := loadModule(root, mod, fset)
	if err != nil {
		return nil, err
	}
	ty := newTyper(fset, pkgs)
	m := newMatcher(a)
	var out []Finding
	for path, src := range pkgs {
		if !src.product {
			continue
		}
		for i, f := range src.files {
			s := &fileScan{fset: fset, info: ty.infos[path], naming: ty.naming, m: m, rel: src.rels[i], dir: src.dir,
				texts: map[string]bool{}}
			found, err := s.findings(f, a, path)
			if err != nil {
				return nil, err
			}
			out = append(out, found...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// hit is one place of a file that names a target.
type hit struct {
	pos    token.Pos
	text   string
	t      target
	why    string
	direct bool // the text itself names the target (not only its parts)
}

// fileScan collects the hits of one file.
type fileScan struct {
	fset   *token.FileSet
	info   *types.Info
	naming map[types.Object]string
	m      matcher
	rel    string
	dir    string
	hits   []hit
	texts  map[string]bool // the constant texts of the file, as parts (see piece)
	first  token.Pos       // the first constant text, where a parts finding is reported
}

func (s *fileScan) findings(f *ast.File, a *AllowList, pkg string) ([]Finding, error) {
	ast.Inspect(f, s.visit)
	if err := s.embeds(f); err != nil {
		return nil, err
	}
	if t, ok := s.m.partsOf(s.texts); ok && !s.hasDirect() {
		s.hits = append(s.hits, hit{pos: s.first, text: t.name, t: t, why: whyParts})
	}
	var out []Finding
	named := false
	for _, h := range s.hits {
		if a.mayName(pkg, h.t) {
			named = true
			continue
		}
		why := h.why
		if why == whyNames && h.t.entry && a.Allowed(pkg) {
			why = whyEntry
		}
		out = append(out, s.finding(h.pos, pkg, h.text, why))
	}
	if named && a.readOnly(pkg) {
		if pos, call, ok := writeMarker(f, s.info); ok {
			out = append(out, s.finding(pos, pkg, call, whyReadWrite))
		}
	}
	return out, nil
}

func (s *fileScan) finding(pos token.Pos, pkg, text, why string) Finding {
	return Finding{File: s.rel, Line: s.fset.Position(pos).Line, Package: pkg, Literal: text,
		Why: strings.Replace(why, "%q", strconv.Quote(text), 1)}
}

func (s *fileScan) hasDirect() bool {
	for _, h := range s.hits {
		if h.direct {
			return true
		}
	}
	return false
}

// visit looks at every expression: a constant text (a literal, a constant of any package of the
// module, a concatenation), a struct tag or other literal go/types does not record, a slice of
// constant characters, and a use of a module variable whose initial value is a constant text.
func (s *fileScan) visit(n ast.Node) bool {
	e, ok := n.(ast.Expr)
	if !ok {
		return true
	}
	if tv, ok := s.info.Types[e]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		s.text(e.Pos(), constant.StringVal(tv.Value))
		return false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if v, err := strconv.Unquote(x.Value); err == nil && x.Kind == token.STRING {
			s.text(x.Pos(), v)
		}
	case *ast.CompositeLit:
		if v, ok := s.chars(x); ok {
			s.text(x.Pos(), v)
			return false
		}
	case *ast.Ident:
		if v, ok := s.naming[s.info.Uses[x]]; ok {
			s.text(x.Pos(), v)
		}
	}
	return true
}

func (s *fileScan) text(pos token.Pos, v string) {
	if t, ok := s.m.match(v); ok {
		s.hits = append(s.hits, hit{pos: pos, text: v, t: t, why: whyNames, direct: true})
	}
	if p := piece(v); p != "" && !s.texts[p] {
		if len(s.texts) == 0 {
			s.first = pos
		}
		s.texts[p] = true
	}
}

// chars gives the text of a composite literal whose elements are all constant characters
// ([]byte{'n', 'm', 'b'} or []rune{...}).
func (s *fileScan) chars(c *ast.CompositeLit) (string, bool) {
	if len(c.Elts) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, e := range c.Elts {
		tv, ok := s.info.Types[e]
		if !ok || tv.Value == nil || tv.Value.Kind() != constant.Int {
			return "", false
		}
		r, exact := constant.Int64Val(tv.Value)
		if !exact || r < 0 || r > 0x10FFFF {
			return "", false
		}
		b.WriteRune(rune(r))
	}
	return b.String(), true
}
