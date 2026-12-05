package log

// Component is a component code of the registry (F-04c 3.2, spec/log/components.json).
type Component struct{ code string }

// String is the code.
func (c Component) String() string { return c.code }

// componentRow is one row of the registry as the log needs it (B7: file_sink, persist_level).
type componentRow struct {
	comp         Component
	fileSink     bool
	persistLevel Level
}

// rowOf returns the registry row of c.
func rowOf(c Component) (componentRow, bool) {
	for _, r := range componentRows() {
		if r.comp == c {
			return r, true
		}
	}
	return componentRow{}, false
}

// Components lists every registered component.
func Components() []Component {
	rows := componentRows()
	out := make([]Component, len(rows))
	for i, r := range rows {
		out[i] = r.comp
	}
	return out
}

// ComponentByCode returns the component of a code, for codes that arrive as data (a socket's
// folder name, a stored record); false for an unknown code.
func ComponentByCode(code string) (Component, bool) {
	for _, r := range componentRows() {
		if r.comp.code == code {
			return r.comp, true
		}
	}
	return Component{}, false
}

// FileSink reports whether the component keeps a log file where the target has a log RAM disk
// (B7): the components that count as writers in the rotation budget.
func (c Component) FileSink() bool {
	r, ok := rowOf(c)
	return ok && r.fileSink
}

// PersistLevel is the lowest level of the component's persistent tail (B7: warn, info for update,
// sandbox and maint).
func (c Component) PersistLevel() Level {
	if r, ok := rowOf(c); ok {
		return r.persistLevel
	}
	return LevelWarn
}
