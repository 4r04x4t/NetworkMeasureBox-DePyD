package goldenfile

import (
	"fmt"
	"regexp"
	"strings"
)

// Group is one row of tests/golden/groups.tsv (brief F-05 5.1): read by goldenfile, by
// tools/pyref.sh and by tools/differential.sh.
type Group struct {
	Name  string
	Owner string
	// GoPackage is the import path of the package whose _test.go holds the adapter; "" when the
	// component is not built yet.
	GoPackage string
	// Calls are the names of the group's calls (kind call), commands (kind command) and parsers
	// (kinds text and bytes); the Python driver dispatches only these.
	Calls []string
	// Kinds are the input kinds the group's cases use.
	Kinds []string
	// LocalTime maps a call whose intended behaviour reads local time to its time argument
	// (5.3 point 4).
	LocalTime map[string]string
	// Sinks are the recording fakes the group may use: which, run, write (3.9).
	Sinks []string
	// Patch are the constants a case of the group may point into /tmp/case/, as module.NAME.
	Patch []string
	// HostFactAllow are the source-search hits allowed for the group, "path:line:name", each
	// with its reason (5.3 point 6).
	HostFactAllow map[string]string
	// Bridge are the calls a mixed state accepts (5.5).
	Bridge []string
	// Errors maps a Python exception type to the native error kind for inputs that are not cases.
	Errors map[string]string
}

// Groups is the parsed table.
type Groups struct {
	ByName map[string]*Group
	Order  []string
}

// groupsHeader is the header line of groups.tsv; the columns are fixed.
const groupsHeader = "group\towner\tgo_package\tkinds\tcalls\tlocal_time\tsinks\tpatch\thost_fact_allow\tbridge\terrors"

var reGoPackage = regexp.MustCompile(`^nmb(/[a-z0-9_]+)+$`)

// ParseGroups reads groups.tsv: comment lines start with '#', then the header, then one row per
// group; an empty cell is "-".
func ParseGroups(text string) (*Groups, error) {
	g := &Groups{ByName: map[string]*Group{}}
	header := false
	for n, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !header {
			if line != groupsHeader {
				return nil, fmt.Errorf("groups.tsv line %d: header must be %q", n+1, groupsHeader)
			}
			header = true
			continue
		}
		row, err := parseGroupRow(strings.Split(line, "\t"))
		if err != nil {
			return nil, fmt.Errorf("groups.tsv line %d: %w", n+1, err)
		}
		if _, dup := g.ByName[row.Name]; dup {
			return nil, fmt.Errorf("groups.tsv line %d: group %q twice", n+1, row.Name)
		}
		g.ByName[row.Name] = row
		g.Order = append(g.Order, row.Name)
	}
	if !header {
		return nil, fmt.Errorf("groups.tsv: no header")
	}
	return g, nil
}

func parseGroupRow(cells []string) (*Group, error) {
	if len(cells) != strings.Count(groupsHeader, "\t")+1 {
		return nil, fmt.Errorf("%d columns, want %d", len(cells), strings.Count(groupsHeader, "\t")+1)
	}
	g := &Group{Name: cells[0], Owner: cells[1], GoPackage: dash(cells[2])}
	if !reGroup.MatchString(g.Name) || !rePackage.MatchString(g.Owner) {
		return nil, fmt.Errorf("group %q, owner %q: not a group name and a package id", g.Name, g.Owner)
	}
	if g.GoPackage != "" && !reGoPackage.MatchString(g.GoPackage) {
		return nil, fmt.Errorf("go_package %q is not a package of module nmb", g.GoPackage)
	}
	g.Kinds = list(cells[3])
	g.Calls = list(cells[4])
	g.Sinks = list(cells[6])
	g.Patch = list(cells[7])
	g.Bridge = list(cells[9])
	var err error
	if g.LocalTime, err = pairs(cells[5], ",", ":"); err != nil {
		return nil, fmt.Errorf("local_time: %w", err)
	}
	if g.HostFactAllow, err = pairs(cells[8], ";", "="); err != nil {
		return nil, fmt.Errorf("host_fact_allow: %w", err)
	}
	if g.Errors, err = pairs(cells[10], ",", "="); err != nil {
		return nil, fmt.Errorf("errors: %w", err)
	}
	return g, g.check()
}

func (g *Group) check() error {
	for _, k := range g.Kinds {
		if kindFields(k) == nil {
			return fmt.Errorf("kind %q unknown", k)
		}
	}
	for _, c := range g.Calls {
		if !reCallName.MatchString(c) && !reCommand.MatchString(c) {
			return fmt.Errorf("call %q is not a call or command name", c)
		}
	}
	for _, s := range g.Sinks {
		if s != "which" && s != "run" && s != "write" {
			return fmt.Errorf("sink %q is not which, run or write", s)
		}
	}
	return g.checkReferences()
}

// checkReferences: local-time and bridge calls are calls of the group; patches are module.NAME.
func (g *Group) checkReferences() error {
	for call := range g.LocalTime {
		if !contains(g.Calls, call) {
			return fmt.Errorf("local-time call %q is not in the call list", call)
		}
	}
	for _, b := range g.Bridge {
		if !contains(g.Calls, b) {
			return fmt.Errorf("bridge call %q is not in the call list", b)
		}
	}
	for _, p := range g.Patch {
		mod, name, ok := cutLast(p, ".")
		if !ok || !reModule.MatchString(mod) || !reConstant.MatchString(name) {
			return fmt.Errorf("patch %q is not module.NAME", p)
		}
	}
	return nil
}

func dash(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

func list(cell string) []string {
	if cell == "-" || cell == "" {
		return nil
	}
	return strings.Split(cell, ",")
}

func pairs(cell, sep, kv string) (map[string]string, error) {
	out := map[string]string{}
	if cell == "-" || cell == "" {
		return out, nil
	}
	for _, item := range strings.Split(cell, sep) {
		item = strings.TrimSpace(item)
		k, v, ok := strings.Cut(item, kv)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("%q is not key%svalue", item, kv)
		}
		out[k] = v
	}
	return out, nil
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}
