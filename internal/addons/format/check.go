package format

import "strings"

// Phases D and E of a theme (P-09 4.2, 4.4).

// Result is the checker's outcome: the accepted theme, or 1 to 8 issues.
type Result struct {
	Issues []Issue
	Theme  Theme
}

// Accepted: no issue.
func (r *Result) Accepted() bool { return len(r.Issues) == 0 }

type walker struct {
	issues  []Issue
	colAt   [NumTokens]int
	builtIn bool
}

func (w *walker) add(code, at int) {
	if len(w.issues) < maxIssues {
		w.issues = append(w.issues, Issue{Code: uint16(code), At: uint16(at)})
	}
}

func find(obj *node, name string) *node {
	for _, m := range obj.mems {
		if m.name == name {
			return m.val
		}
	}
	return nil
}

// str is a required (or optional) string member: nil when missing or of another type (issued).
func (w *walker) str(obj *node, name string, required bool) *node {
	v := find(obj, name)
	switch {
	case v == nil && required:
		w.add(CodeMissingMember, obj.end)
	case v == nil:
	case v.kind != valStr:
		w.add(CodeType, v.at)
		return nil
	}
	return v
}

// CheckTheme reads and checks a theme file (phases A to E) or a theme package: the manifest
// up to CSSSeparator and the style sheet after it (CanonCSS).
func CheckTheme(b []byte) Result { return checkTheme(b, false) }

// CheckBuiltIn is CheckTheme for the box's own theme packages, whose ids are reserved.
func CheckBuiltIn(b []byte) Result { return checkTheme(b, true) }

func checkTheme(b []byte, builtIn bool) Result {
	if len(b) > PackageLimit {
		return refused(CodeTooLarge, PackageLimit)
	}
	manifest, sheet, hasSheet := splitPackage(b)
	top, f := parseFile(manifest, ThemeLimit)
	if f != nil {
		return refused(f.code, f.at)
	}
	w := &walker{builtIn: builtIn}
	t := w.members(top)
	switch {
	case hasSheet && !t.Package:
		w.add(CodeFormat, len(manifest))
	case hasSheet && len(w.issues) == 0:
		css, is, ok := CanonCSS(sheet)
		if !ok {
			w.add(int(is.Code), len(manifest)+len(CSSSeparator)+int(is.At))
		}
		t.CSS = css
	}
	if len(w.issues) == 0 {
		for _, tok := range RuleFailures(&t.Colors) {
			w.add(CodeContrast, w.colAt[tok])
		}
	}
	if len(w.issues) > 0 {
		return Result{Issues: w.issues}
	}
	return Result{Theme: t}
}

func refused(code, at int) Result {
	return Result{Issues: []Issue{{Code: uint16(code), At: uint16(at)}}}
}

// splitPackage cuts b at the first CSSSeparator.
func splitPackage(b []byte) (manifest, sheet []byte, ok bool) {
	i := strings.Index(string(b), CSSSeparator)
	if i < 0 {
		return b, nil, false
	}
	return b[:i], b[i+len(CSSSeparator):], true
}

// members walks the top object in table order, then the unknown members in file order.
func (w *walker) members(top *node) Theme {
	var t Theme
	if v := w.str(top, "format", true); v != nil {
		switch v.str {
		case ThemeFormat:
		case PackageFormat:
			t.Package = true
		case ColorsFormat:
			w.add(CodeKindMismatch, v.at)
		default:
			w.add(CodeFormat, v.at)
		}
	}
	if v := w.str(top, "id", true); v != nil {
		t.ID = v.str
		w.checkID(v)
	}
	w.text(top, "name", CodeName, ValidName, &t.Name)
	w.text(top, "version", CodeVersion, ValidVersion, &t.Version)
	if v := w.str(top, "licence", false); v != nil {
		if t.Licence = licenceNumber(v.str); t.Licence == 0 {
			w.add(CodeLicenceID, v.at)
		}
	}
	w.tokens(top)
	w.colors(top, &t)
	known := []string{"format", "id", "name", "version", "licence", "tokens", "colors"}
	if t.Package {
		t.Layout = w.choice(top, "layout", Layouts(), true)
		t.Density = w.choice(top, "density", Densities(), false)
		t.Icons = w.choice(top, "icons", IconSets(), false)
		known = append(known, "layout", "density", "icons")
	}
	w.unknown(top, known)
	return t
}

func (w *walker) checkID(v *node) {
	switch {
	case reserved(v.str) && !w.builtIn:
		w.add(CodeIDReserved, v.at)
	case !validIDGrammar(v.str):
		w.add(CodeIDGrammar, v.at)
	}
}

// choice is a member whose value is a word of list; a missing optional member is the first word.
func (w *walker) choice(obj *node, name string, list []string, required bool) uint8 {
	v := w.str(obj, name, required)
	if v == nil {
		return 0
	}
	i, ok := index(list, v.str)
	if !ok {
		w.add(CodeLayout, v.at)
	}
	return i
}

func (w *walker) text(obj *node, name string, code int, ok func(string) bool, out *string) {
	if v := w.str(obj, name, true); v != nil {
		if *out = v.str; !ok(v.str) {
			w.add(code, v.at)
		}
	}
}

func (w *walker) tokens(top *node) {
	v := find(top, "tokens")
	switch {
	case v == nil:
		w.add(CodeMissingMember, top.end)
	case v.kind != valInt:
		w.add(CodeType, v.at)
	case v.num != TokensVersion:
		w.add(CodeOtherVersion, v.at)
	}
}

func (w *walker) colors(top *node, t *Theme) {
	v := find(top, "colors")
	switch {
	case v == nil:
		w.add(CodeMissingMember, top.end)
		return
	case v.kind != valObj:
		w.add(CodeType, v.at)
		return
	}
	names := TokenNames()
	for i, name := range names {
		c := w.str(v, name, true)
		if c == nil {
			continue
		}
		w.colAt[i] = c.at
		rgb, ok := parseColour(c.str)
		if !ok {
			w.add(CodeColor, c.at)
		}
		t.Colors[i] = rgb
	}
	w.unknown(v, names[:])
}

func (w *walker) unknown(obj *node, known []string) {
	for _, m := range obj.mems {
		if !contains(known, m.name) {
			w.add(CodeUnknownMember, m.nameAt)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
