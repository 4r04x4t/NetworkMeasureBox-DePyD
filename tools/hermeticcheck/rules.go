package main

import (
	"go/ast"
	"go/token"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/testbed/reserved"
)

// Rule names (brief F-06 5.8; manualsource from F-04d 4.9.5 and O-F04-453).
const (
	RuleRealClock     = "realclock"
	RuleExec          = "exec"
	RuleAbsPath       = "abspath"
	RuleDial          = "dial"
	RuleGetenv        = "getenv"
	RuleTestbedImport = "testbedimport"
	RuleBareSkip      = "bareskip"
	RuleLiteral       = "literal"
	RuleTestMain      = "testmain"
	RuleNetnsShape    = "netnsshape"
	RuleNetnsMain     = "netnsmain"
	RuleTierNeed      = "tierneed"
	RuleNlImport      = "nlimport"
	RuleInit          = "init"
	RuleManualSource  = "manualsource"
	RuleDotImport     = "dotimport"
)

// Rules lists every rule.
func Rules() []string {
	return []string{RuleRealClock, RuleExec, RuleAbsPath, RuleDial, RuleGetenv, RuleTestbedImport,
		RuleBareSkip, RuleLiteral, RuleTestMain, RuleNetnsShape, RuleNetnsMain, RuleTierNeed, RuleNlImport,
		RuleInit, RuleManualSource, RuleDotImport}
}

// Finding is one refused place.
type Finding struct {
	File string
	Line int
	Rule string
	Msg  string
}

// reporter collects findings for one file, dropping the rules an allowed place relaxes.
type reporter struct {
	m       *module
	f       *file
	relaxed []string
	out     *[]Finding
}

func (r reporter) add(pos token.Pos, rule, msg string) {
	if slices.Contains(r.relaxed, rule) {
		return
	}
	*r.out = append(*r.out, Finding{File: r.f.name, Line: r.m.fset.Position(pos).Line, Rule: rule, Msg: msg})
}

// addCall is add for a finding on one named call: an allowed place may relax the rule for that
// call only, written "rule:pkg.Name" (5.8 names one call for the clock's and the tier's tests).
func (r reporter) addCall(pos token.Pos, rule, call, msg string) {
	if slices.Contains(r.relaxed, rule+":"+call) {
		return
	}
	r.add(pos, rule, msg)
}

// unixPath is the import path of golang.org/x/sys/unix, whose names reach the clock, the
// environment and execve as the standard library's do.
const unixPath = "golang.org/x/sys/unix"

// selector lists of the rules.
func realClockCalls() map[string][]string {
	return map[string][]string{
		"time":    {"Now", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker", "Since", "Until"},
		"context": {"WithTimeout", "WithDeadline", "WithTimeoutCause", "WithDeadlineCause"},
		"syscall": {"Gettimeofday", "Time"},
		unixPath:  {"ClockGettime", "Gettimeofday", "Time", "Nanosleep", "ClockNanosleep"},
	}
}

func execCalls() map[string][]string {
	return map[string][]string{"os": {"StartProcess"}, "syscall": {"Exec", "ForkExec", "StartProcess"}, unixPath: {"Exec"}}
}

func getenvCalls() map[string][]string {
	return map[string][]string{"os": {"Getenv", "LookupEnv", "Environ", "ExpandEnv"}, "syscall": {"Getenv", "Environ"}, unixPath: {"Getenv"}}
}

// nlPath is the test bed's own netlink package: a test that used it directly would make links
// past the builders' module check (box mode, brief F-06 5.4.7), so only the bed and nl itself
// import it.
const nlPath = "nmb/internal/testbed/nl"

// nlImporters are the folders that may import nlPath.
func nlImporters() []string {
	return []string{"internal/testbed/nl", "internal/testbed/netns", "internal/testbed/netns/armprobe"}
}

// absPrefixes are the machine folders a test file may not name (5.8).
func absPrefixes() []string { return []string{"/proc", "/sys", "/run", "/etc", "/var", "/dev", "/tmp"} }

func inList(lists map[string][]string, p, name string) bool {
	return slices.Contains(lists[p], name)
}

// checkFile runs the per-file rules.
func checkFile(r reporter) {
	f := r.f
	checkImports(r)
	ast.Inspect(f.ast, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			checkSelector(r, x)
		case *ast.CallExpr:
			if f.test {
				checkDial(r, x)
			}
		case *ast.BasicLit:
			if f.test && x.Kind == token.STRING {
				checkLiteral(r, x)
			}
		}
		return true
	})
}

// checkImports runs the per-import rules of a file.
func checkImports(r reporter) {
	f := r.f
	for _, im := range f.ast.Imports {
		if im.Name != nil && im.Name.Name == "." {
			r.add(im.Pos(), RuleDotImport, "a dot import hides which package a name comes from, so no rule could see it")
		}
	}
	for _, p := range f.imports {
		if p == "os/exec" {
			r.add(importPos(f, p), RuleExec, "imports os/exec")
		}
		if p == nlPath && !slices.Contains(nlImporters(), filepath.ToSlash(filepath.Dir(f.name))) {
			r.add(importPos(f, p), RuleNlImport, "imports the test bed's netlink package; make links through netns.Bed, whose builders check the kernel modules (5.4.7)")
		}
		if !f.test && isTestbed(p) && isProduct(f.name) {
			r.add(importPos(f, p), RuleTestbedImport, "product code imports the test bed ("+p+")")
		}
	}
}

// isProduct reports whether a non-test file belongs to the product: everything except the test
// bed itself and the development tools under tools/.
func isProduct(name string) bool {
	return !strings.HasPrefix(name, "internal/testbed/") && !strings.HasPrefix(name, "tools/")
}

func isTestbed(p string) bool {
	return p == "nmb/internal/testbed" || strings.HasPrefix(p, "nmb/internal/testbed/")
}

func importPos(f *file, p string) token.Pos {
	for _, im := range f.ast.Imports {
		if s, _ := strconv.Unquote(im.Path.Value); s == p {
			return im.Pos()
		}
	}
	return f.ast.Pos()
}

func checkSelector(r reporter, s *ast.SelectorExpr) {
	p := r.f.pkgOf(s.X)
	if p == "" {
		return
	}
	name := p + "." + s.Sel.Name
	switch {
	case inList(realClockCalls(), p, s.Sel.Name):
		r.addCall(s.Pos(), RuleRealClock, name, name+" reads the real clock; use the Clock (FakeClock in tests)")
	case inList(execCalls(), p, s.Sel.Name):
		r.addCall(s.Pos(), RuleExec, name, name+" starts a process")
	case inList(getenvCalls(), p, s.Sel.Name):
		r.addCall(s.Pos(), RuleGetenv, name, name+" reads the environment; tests set values, components get configuration")
	case p == "nmb/internal/clock" && s.Sel.Name == "NewManualSource":
		r.add(s.Pos(), RuleManualSource, "clock.NewManualSource is for the test bed's fakes only")
	}
}

func checkLiteral(r reporter, lit *ast.BasicLit) {
	v, err := strconv.Unquote(lit.Value)
	if err != nil {
		return
	}
	for _, p := range absPrefixes() {
		if (v == p || strings.HasPrefix(v, p+"/")) && v != "/dev/null" {
			r.add(lit.Pos(), RuleAbsPath, "names the machine path "+strconv.Quote(v)+"; use fakesys, host.Layout or t.TempDir")
			break
		}
	}
	for _, tok := range literalTokens(v) {
		r.add(lit.Pos(), RuleLiteral, tok+" is not a reserved value (internal/testbed/reserved)")
	}
}

// literalTokens finds IPv4, IPv6 and MAC addresses in a string that are not reserved, loopback
// or unspecified, and host names that are not reserved (hostTokens).
func literalTokens(v string) []string {
	out := hostTokens(v)
	macs := regexp.MustCompile(`[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}`).FindAllStringIndex(v, -1)
	for _, m := range macs {
		if tok := v[m[0]:m[1]]; bounded(v, m, ":") && !reserved.IsReservedMAC(tok) {
			out = append(out, tok)
		}
	}
	for _, m := range regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`).FindAllStringIndex(v, -1) {
		if a, err := netip.ParseAddr(v[m[0]:m[1]]); err == nil && bounded(v, m, ".") && !allowedAddr(a) {
			out = append(out, v[m[0]:m[1]])
		}
	}
	for _, m := range regexp.MustCompile(`[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}`).FindAllStringIndex(v, -1) {
		if insideAny(m, macs) {
			continue
		}
		if a, err := netip.ParseAddr(v[m[0]:m[1]]); err == nil && a.Is6() && !allowedAddr(a) {
			out = append(out, v[m[0]:m[1]])
		}
	}
	return out
}

func allowedAddr(a netip.Addr) bool { return reserved.IsReserved(a) || a.IsUnspecified() }

// bounded reports whether a match is not part of a longer run of digits and separators.
func bounded(v string, m []int, sep string) bool {
	edge := func(i int) bool {
		c := v[i]
		return (c >= '0' && c <= '9') || strings.ContainsRune(sep, rune(c))
	}
	return (m[0] == 0 || !edge(m[0]-1)) && (m[1] == len(v) || !edge(m[1]))
}

func insideAny(m []int, spans [][]int) bool {
	for _, s := range spans {
		if m[0] < s[1] && s[0] < m[1] {
			return true
		}
	}
	return false
}
