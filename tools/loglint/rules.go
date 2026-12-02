package main

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// Rule names (brief C-03 3.11.6; part of T-C03-15 and T-C03-67).
const (
	RuleEvent      = "event"      // a Logger call's event code is not a constant of the grammar
	RuleReserved   = "reserved"   // a caller uses a values key the logger alone writes
	RuleName       = "name"       // a field name on C-04's secret or personal name list
	RuleStructMsg  = "struct-msg" // a whole value formatted into msg
	RuleStdLogger  = "std-logger" // the log or log/slog default logger outside the adapter
	RuleScrubber   = "scrubber"   // an implementation of the Scrubber interface outside C-04 and tests
	ignoreComment  = "loglint:ignore"
	logPkgSuffix   = "internal/obs/log"
	redactPkgDir   = "internal/redact" // C-04's package (its brief 5.1)
	testbedPkgDirs = "internal/testbed"
)

// Finding is one refused place.
type Finding struct {
	File string
	Line int
	Rule string
	Msg  string
}

// loggerMethods are the Logger methods that take (event, msg, ...).
func loggerMethods() []string {
	return []string{"Trace", "Debug", "Info", "Warn", "WarnErr", "Error", "Crit"}
}

// fieldFuncs are the field constructors of internal/obs/log; their first argument is the key.
func fieldFuncs() []string {
	return []string{"Str", "Int", "Uint", "Bool", "Dur", "Ts", "Code", "Iface", "Group"}
}

func reservedKeys() []string { return []string{"repeated", "refused_field", "withheld", "event_given"} }

// checker runs the rules over one module.
type checker struct {
	m     *module
	names []string // C-04's name list (spec/redact/names.json), when given
	out   []Finding
}

func (c *checker) add(f *file, pos token.Pos, rule, msg string) {
	line := c.m.fset.Position(pos).Line
	if c.ignored(f, line) {
		return
	}
	c.out = append(c.out, Finding{File: f.name, Line: line, Rule: rule, Msg: msg})
}

// ignored reports a "//loglint:ignore <reason>" comment on the line (a method of another type
// with a Logger method's name); the reason is required.
func (c *checker) ignored(f *file, line int) bool {
	for _, g := range f.ast.Comments {
		for _, cm := range g.List {
			text := strings.TrimSpace(strings.TrimPrefix(cm.Text, "//"))
			if rest, ok := strings.CutPrefix(text, ignoreComment); ok && strings.TrimSpace(rest) != "" &&
				c.m.fset.Position(cm.Pos()).Line == line {
				return true
			}
		}
	}
	return false
}

// logName is the local name of internal/obs/log in a file, or "" when the file is that package
// (its own calls) or does not import it.
func (c *checker) logName(f *file) (string, bool) {
	if strings.HasSuffix(f.pkgDir, logPkgSuffix) {
		return "", true
	}
	for name, p := range f.imports {
		if strings.HasSuffix(p, logPkgSuffix) {
			return name, true
		}
	}
	return "", false
}

func (c *checker) file(f *file) {
	logName, usesLog := c.logName(f)
	ast.Inspect(f.ast, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			c.call(f, call, logName, usesLog)
		}
		return true
	})
}

// call checks one call: a field constructor, a default logger, or a Logger method.
func (c *checker) call(f *file, call *ast.CallExpr, logName string, usesLog bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		if id, ok := call.Fun.(*ast.Ident); ok && usesLog && logName == "" && slices.Contains(fieldFuncs(), id.Name) {
			c.fieldCall(f, call)
		}
		return
	}
	c.stdLogger(f, sel)
	if !usesLog {
		return
	}
	x, isIdent := sel.X.(*ast.Ident)
	switch {
	case isIdent && x.Name == logName && logName != "" && slices.Contains(fieldFuncs(), sel.Sel.Name):
		c.fieldCall(f, call)
	case isIdent && f.imports[x.Name] != "":
		// a package's function (http.Error), not a method of a Logger
	case slices.Contains(loggerMethods(), sel.Sel.Name) && len(call.Args) >= 2:
		c.loggerCall(f, call, logName)
	}
}

// loggerCall checks the event code and msg of a Logger call.
func (c *checker) loggerCall(f *file, call *ast.CallExpr, logName string) {
	ev, ok := c.constString(f, call.Args[0], logName)
	if !ok || !eventOK(ev) {
		c.add(f, call.Args[0].Pos(), RuleEvent, "the event code is not a constant of [a-z][a-z0-9_.]{1,63}")
	}
	c.structMsg(f, call.Args[1])
}

// constString resolves a string literal, a constant of the file's package or a constant of
// internal/obs/log.
func (c *checker) constString(f *file, e ast.Expr, logName string) (string, bool) {
	if s, ok := stringLit(e); ok {
		return s, true
	}
	switch x := e.(type) {
	case *ast.Ident:
		v, ok := c.m.consts[f.pkgDir][x.Name]
		return v, ok
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		dir, ok := c.m.pkgDirOf(f.imports[id.Name])
		if !ok {
			return "", false
		}
		v, ok := c.m.consts[dir][x.Sel.Name]
		return v, ok
	}
	return "", false
}

// fieldCall checks a field constructor's key.
func (c *checker) fieldCall(f *file, call *ast.CallExpr) {
	if len(call.Args) == 0 {
		return
	}
	key, ok := stringLit(call.Args[0])
	if !ok {
		return
	}
	if slices.Contains(reservedKeys(), key) {
		c.add(f, call.Args[0].Pos(), RuleReserved, "the values key "+key+" is written by the logger alone")
	}
	if slices.Contains(c.names, key) {
		c.add(f, call.Args[0].Pos(), RuleName, "the field name "+key+" is on C-04's secret or personal list")
	}
}

// structMsg refuses fmt.Sprint, Sprintln and the struct verbs %v with + or # in msg.
func (c *checker) structMsg(f *file, e ast.Expr) {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok || f.imports[x.Name] != "fmt" {
		return
	}
	switch sel.Sel.Name {
	case "Sprint", "Sprintln":
		c.add(f, e.Pos(), RuleStructMsg, "fmt."+sel.Sel.Name+" into msg: use typed fields")
	case "Sprintf":
		if len(call.Args) > 0 {
			if format, ok := stringLit(call.Args[0]); ok && (strings.Contains(format, "%+v") || strings.Contains(format, "%#v")) {
				c.add(f, e.Pos(), RuleStructMsg, "a whole value formatted into msg: use typed fields")
			}
		}
	}
}

// stdLogger refuses the default loggers of log and log/slog outside internal/obs/log.
func (c *checker) stdLogger(f *file, sel *ast.SelectorExpr) {
	x, ok := sel.X.(*ast.Ident)
	if !ok || strings.HasSuffix(f.pkgDir, logPkgSuffix) {
		return
	}
	switch f.imports[x.Name] {
	case "log":
		if strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fatal") ||
			strings.HasPrefix(sel.Sel.Name, "Panic") || sel.Sel.Name == "SetOutput" || sel.Sel.Name == "Default" {
			c.add(f, sel.Pos(), RuleStdLogger, "log."+sel.Sel.Name+": log through the component's Logger")
		}
	case "log/slog":
		switch sel.Sel.Name {
		case "Debug", "Info", "Warn", "Error", "Log", "LogAttrs", "Default", "SetDefault", "DebugContext",
			"InfoContext", "WarnContext", "ErrorContext":
			c.add(f, sel.Pos(), RuleStdLogger, "slog."+sel.Sel.Name+": log through the component's Logger")
		}
	}
}

// eventOK is the grammar of an event code (F-04c 3.6.1).
func eventOK(s string) bool {
	if len(s) < 2 || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}
