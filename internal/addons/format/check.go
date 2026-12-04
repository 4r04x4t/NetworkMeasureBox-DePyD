package format

// Phases D and E of a theme (P-09 4.2, 4.4).

// Result is the checker's outcome: the accepted theme, or 1 to 8 issues.
type Result struct {
	Issues []Issue
	Theme  Theme
}

// Accepted: no issue.
func (r *Result) Accepted() bool { return len(r.Issues) == 0 }

type walker struct {
	issues []Issue
	colAt  [NumTokens]int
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

// CheckTheme reads and checks a theme file: phases A to E.
func CheckTheme(b []byte) Result {
	top, f := parseFile(b, ThemeLimit)
	if f != nil {
		return Result{Issues: []Issue{{Code: uint16(f.code), At: uint16(f.at)}}}
	}
	w := &walker{}
	t := w.members(top)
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

// members walks the top object in table order, then the unknown members in file order.
func (w *walker) members(top *node) Theme {
	var t Theme
	if v := w.str(top, "format", true); v != nil {
		switch v.str {
		case ThemeFormat:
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
	w.unknown(top, []string{"format", "id", "name", "version", "licence", "tokens", "colors"})
	return t
}

func (w *walker) checkID(v *node) {
	switch {
	case reserved(v.str):
		w.add(CodeIDReserved, v.at)
	case !ValidID(v.str):
		w.add(CodeIDGrammar, v.at)
	}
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
