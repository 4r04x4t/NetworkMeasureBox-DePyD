package main

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// initSafeMark marks a function of the module that package initialisation of another package may
// call; it must pass the same rule.
const initSafeMark = "//nmb:initsafe"

// initAllowAll are the standard-library packages package initialisation may call freely (5.8).
func initAllowAll() []string {
	return []string{"errors", "strings", "strconv", "bytes", "unicode", "unicode/utf8", "unicode/utf16",
		"regexp", "sort", "slices", "maps", "sync", "sync/atomic", "math", "math/bits", "math/big",
		"encoding/binary", "encoding/hex", "encoding/base64", "encoding/json", "net/netip",
		"crypto/sha256", "hash/crc32"}
}

// initAllowSome are packages of which only some names are allowed: called, or used as a value
// (a function value, a constant, a type).
func initAllowSome() map[string][]string {
	tmpl := []string{"New", "Must", "Template", "FuncMap", "HTML", "HTMLAttr", "JS", "JSStr", "CSS", "URL",
		"Srcset", "HTMLEscapeString", "JSEscapeString"}
	return map[string][]string{
		"fmt":           {"Sprintf", "Sprint", "Sprintln", "Errorf", "Append", "Appendf", "Appendln", "Stringer", "Formatter", "GoStringer", "State"},
		"time":          append([]string{"Date", "FixedZone", "Duration", "Month", "Weekday", "Time", "Location", "UTC"}, timeConstants()...),
		"text/template": tmpl,
		"html/template": tmpl,
		// RR types and classes (RFC 1035 3.2.2, 3.2.4): constants, CamelCase as the library names them.
		"github.com/miekg/dns": {"TypeA", "TypeAAAA", "ClassINET"},
	}
}

// timeConstants are the constants of the time package: units, months, weekdays and layouts.
func timeConstants() []string {
	return []string{"Nanosecond", "Microsecond", "Millisecond", "Second", "Minute", "Hour",
		"January", "February", "March", "April", "May", "June", "July", "August", "September", "October",
		"November", "December", "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
		"Layout", "ANSIC", "UnixDate", "RubyDate", "RFC822", "RFC822Z", "RFC850", "RFC1123", "RFC1123Z",
		"RFC3339", "RFC3339Nano", "Kitchen", "Stamp", "StampMilli", "StampMicro", "StampNano", "DateTime",
		"DateOnly", "TimeOnly"}
}

// initModuleAllowed are module packages whose functions count as marked: they do no I/O.
func initModuleAllowed() []string { return []string{"nmb/internal/testbed/reserved"} }

func builtins() []string {
	return []string{"make", "len", "cap", "append", "new", "copy", "delete", "panic", "min", "max",
		"complex", "real", "imag", "clear", "string", "byte", "rune", "int", "int64", "uint32", "uint64",
		"float64", "bool", "error", "any"}
}

// initChecker follows package initialisation through the module. It is strict where it has no
// types: every reference to a function counts as a call (a function value can be called later,
// through a variable, a closure or a standard-library helper such as sync.OnceValue), every
// closure written in initialisation code counts as run, and a call it cannot resolve to a checked
// function is refused.
type initChecker struct {
	m       *module
	rep     func(*file) reporter
	visited map[string]bool
	calls   map[*ast.SelectorExpr]*ast.CallExpr
}

// checkInit checks the init functions and package-level variable initialisers of a package.
func checkInit(m *module, pk *pkg, rep func(*file) reporter) {
	ic := &initChecker{m: m, rep: rep, visited: map[string]bool{}, calls: map[*ast.SelectorExpr]*ast.CallExpr{}}
	for _, f := range pk.files {
		for _, d := range f.ast.Decls {
			ic.decl(pk, f, d)
		}
	}
}

func (ic *initChecker) decl(pk *pkg, f *file, d ast.Decl) {
	switch x := d.(type) {
	case *ast.FuncDecl:
		if x.Recv == nil && x.Name.Name == "init" && x.Body != nil {
			ic.walk(pk, f, x.Body)
		}
	case *ast.GenDecl:
		ic.walkVars(pk, f, x)
	}
}

// walkVars walks the initialisers of a var declaration. A const declaration is skipped: Go
// allows only constants in it, so every name it refers to is a constant and runs no code.
func (ic *initChecker) walkVars(pk *pkg, f *file, gd *ast.GenDecl) {
	if gd.Tok == token.CONST {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, v := range vs.Values {
			ic.walk(pk, f, v)
		}
	}
}

// walk checks one piece of initialisation code of package pk, file f: closures inside it are
// walked as if they ran.
func (ic *initChecker) walk(pk *pkg, f *file, n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GoStmt:
			ic.rep(f).add(x.Pos(), RuleInit, "package initialisation starts a goroutine")
		case *ast.CallExpr:
			ic.call(f, x)
		case *ast.SelectorExpr:
			ic.selector(pk, f, x)
			return false
		case *ast.CompositeLit:
			walkAll(x.Elts, func(e ast.Expr) { ic.walk(pk, f, e) }) // its type is no reference to code
			return false
		case *ast.FuncLit:
			ic.walk(pk, f, x.Body) // the parameter and result types are no reference to code
			return false
		case *ast.KeyValueExpr:
			if _, isField := x.Key.(*ast.Ident); isField {
				ic.walk(pk, f, x.Value) // a field name of a composite literal is no reference
				return false
			}
		case *ast.Ident:
			ic.local(pk, x.Name)
		}
		return true
	})
}

func walkAll(es []ast.Expr, walk func(ast.Expr)) {
	for _, e := range es {
		walk(e)
	}
}

// call notes a call whose function is a selector, so that selector checks it as a call.
func (ic *initChecker) call(f *file, c *ast.CallExpr) {
	if s, ok := unwrap(c.Fun).(*ast.SelectorExpr); ok {
		ic.calls[s] = c
	}
}

// unwrap removes parentheses and type arguments around a called function (f[T] and f[T, U]).
func unwrap(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		default:
			return e
		}
	}
}

// local follows a reference to a function of the same package (a call or a function value);
// builtins, conversions and other names pass.
func (ic *initChecker) local(pk *pkg, name string) {
	if slices.Contains(builtins(), name) {
		return
	}
	if f, fd := findFunc(pk, name); fd != nil {
		ic.follow(pk, f, fd)
	}
}

func (ic *initChecker) follow(pk *pkg, f *file, fd *ast.FuncDecl) {
	key := pk.path + "." + funcKey(fd)
	if ic.visited[key] || fd.Body == nil {
		return
	}
	ic.visited[key] = true
	ic.walk(pk, f, fd.Body)
}

// funcKey names a function or a method (with a marker, so a method M and a function M differ).
func funcKey(fd *ast.FuncDecl) string {
	if fd.Recv != nil {
		return "(method)." + fd.Name.Name
	}
	return fd.Name.Name
}

func findFunc(pk *pkg, name string) (*file, *ast.FuncDecl) {
	for _, f := range pk.files {
		for _, d := range f.ast.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == name {
				return f, fd
			}
		}
	}
	return nil, nil
}

// selector checks x.Name: a name of an imported package (called or used as a value), or a
// method or field of a value. A method call cannot be followed without types and is refused; a
// method value of this package is followed (every method of that name).
func (ic *initChecker) selector(pk *pkg, f *file, s *ast.SelectorExpr) {
	c := ic.calls[s]
	if p := f.pkgOf(s.X); p != "" {
		ic.pkgRef(f, s, c, p)
		return
	}
	ic.walk(pk, f, s.X)
	if c != nil {
		ic.rep(f).add(c.Pos(), RuleInit, "package initialisation calls the method "+s.Sel.Name+", which the checker cannot follow")
		return
	}
	for _, mf := range pk.files {
		for _, d := range mf.ast.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && fd.Name.Name == s.Sel.Name {
				ic.follow(pk, mf, fd)
			}
		}
	}
}

// pkgRef checks a reference p.name; c is the call when the reference is called.
func (ic *initChecker) pkgRef(f *file, s *ast.SelectorExpr, c *ast.CallExpr, p string) {
	name := s.Sel.Name
	how := "refers to "
	if c != nil {
		how = "calls "
	}
	switch {
	case slices.Contains(initAllowAll(), p):
	case slices.Contains(initAllowSome()[p], name):
		if c != nil && p == "time" && name == "Date" && !lastArgIsUTC(f, c) {
			ic.rep(f).add(c.Pos(), RuleInit, "time.Date in package initialisation needs time.UTC")
		}
	case strings.HasPrefix(p, ic.m.path+"/"):
		ic.module(f, s, p, name)
	case c == nil && regexp.MustCompile(cConstantPattern).MatchString(name):
		// A constant in C style (unix.NS_GET_USERNS, syscall.SIGKILL): a value, never a function.
	default:
		ic.rep(f).add(s.Pos(), RuleInit, "package initialisation "+how+p+"."+name+", outside the initialisation list")
	}
}

// cConstantPattern is the form of a C-style constant name. Without types the checker cannot tell
// a constant from a function value; Go's functions never have this form, so a reference of this
// form that is not called is taken as a constant. Any other name of a refused package counts as a
// function value (a CamelCase constant such as os.ModePerm is refused too: strict).
const cConstantPattern = `^[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+$|^[A-Z]{2,}[0-9]*$`

func lastArgIsUTC(f *file, c *ast.CallExpr) bool {
	if len(c.Args) == 0 {
		return false
	}
	p, n, ok := f.selector(c.Args[len(c.Args)-1])
	return ok && p == "time" && n == "UTC"
}

// module checks a reference into another package of the module: allowed when the target is
// on initModuleAllowed, or marked //nmb:initsafe and its body passes the rule.
func (ic *initChecker) module(f *file, s *ast.SelectorExpr, p, name string) {
	if slices.Contains(initModuleAllowed(), p) {
		return // the list says its functions do no I/O; their bodies are not followed
	}
	target := ic.m.pkgs[p]
	if target == nil {
		ic.rep(f).add(s.Pos(), RuleInit, "package initialisation refers to "+p+"."+name+", a package the checker did not load")
		return
	}
	tf, fd := findFunc(target, name)
	if fd == nil {
		return // a type, a constant or a variable; nothing to follow
	}
	if !slices.Contains(initModuleAllowed(), p) && !marked(fd) {
		ic.rep(f).add(s.Pos(), RuleInit, "package initialisation refers to "+p+"."+name+", which is not marked "+initSafeMark)
		return
	}
	ic.follow(target, tf, fd)
}

func marked(fd *ast.FuncDecl) bool {
	if fd.Doc == nil {
		return false
	}
	for _, c := range fd.Doc.List {
		if strings.TrimSpace(c.Text) == initSafeMark {
			return true
		}
	}
	return false
}
