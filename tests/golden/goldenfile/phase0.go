package goldenfile

import (
	"fmt"
	"go/ast"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The Phase 0 table (tests/golden/PHASE0.md, brief section 7) and its checks T-CASE-4 and T-P0-2.

// Phase0Row is one row of PHASE0.md.
type Phase0Row struct {
	Line     int
	Req      string
	Owner    string
	Evidence []string
}

var (
	reRoadmapSource = regexp.MustCompile(`docs/DEPYTHONIZATION_ROADMAP\.md@ad3758c:([0-9]+)(?:-([0-9]+))?`)
	reEvidence      = regexp.MustCompile(`^(case:[a-z][a-z0-9-]*/[a-z0-9][a-z0-9._-]*|test:[a-z0-9_/]+\.Test[A-Za-z0-9_]*)$`)
	reStatusRow     = regexp.MustCompile(`^\| ([A-Z][0-9]?-[0-9]{2}[a-z]?) \| [^|]* \| ([^|]*) \|`)
)

// ParsePhase0 reads the table rows of PHASE0.md: | line | REQ id | owner | PC | guest | box |
// evidence |, evidence "—" or items "case:<id>" and "test:<folder>.<TestName>" joined by "; ".
func ParsePhase0(text string) ([]Phase0Row, error) {
	var rows []Phase0Row
	for n, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| Roadmap") || strings.HasPrefix(line, "| :") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 7 {
			return nil, fmt.Errorf("PHASE0.md line %d: %d cells, want 7", n+1, len(cells))
		}
		row, err := phase0Row(cells)
		if err != nil {
			return nil, fmt.Errorf("PHASE0.md line %d: %w", n+1, err)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("PHASE0.md: no rows")
	}
	return rows, nil
}

func phase0Row(cells []string) (Phase0Row, error) {
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	l, err := strconv.Atoi(cells[0])
	if err != nil {
		return Phase0Row{}, fmt.Errorf("roadmap line %q is not a number", cells[0])
	}
	row := Phase0Row{Line: l, Req: cells[1], Owner: cells[2]}
	if !reReqID.MatchString(row.Req) || !rePackage.MatchString(row.Owner) {
		return row, fmt.Errorf("%q, %q: not a requirement id and a package id", row.Req, row.Owner)
	}
	if cells[6] == "—" {
		return row, nil
	}
	for _, e := range strings.Split(cells[6], "; ") {
		if !reEvidence.MatchString(e) {
			return row, fmt.Errorf("evidence %q is not case:<id> or test:<folder>.<TestName>", e)
		}
		row.Evidence = append(row.Evidence, e)
	}
	return row, nil
}

// Requirement is what T-CASE-4 needs of an F-02 row: its owner and its roadmap source lines.
type Requirement struct {
	Owner      string
	First      int
	Last       int
	HasRoadmap bool
}

// ParseRequirements reads the rows of the register parts (docs/requirements/parts/*.md).
func ParseRequirements(texts []string) map[string]Requirement {
	out := map[string]Requirement{}
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			if id, req, ok := requirementRow(line); ok {
				out[id] = req
			}
		}
	}
	return out
}

// requirementRow reads | id | text | source | package | also | notes |; the text may hold a "|",
// so the last cells are counted from the end.
func requirementRow(line string) (string, Requirement, bool) {
	cells := strings.Split(line, "|")
	n := len(cells)
	if !strings.HasPrefix(line, "| REQ-") || n < 8 {
		return "", Requirement{}, false
	}
	req := Requirement{Owner: rePkgInRow.FindString(cells[n-4])}
	m := reRoadmapSource.FindStringSubmatch(cells[n-5])
	if m != nil {
		req.First, _ = strconv.Atoi(m[1])
		req.Last = req.First
		req.HasRoadmap = true
	}
	if m != nil && m[2] != "" {
		req.Last, _ = strconv.Atoi(m[2])
	}
	return strings.TrimSpace(cells[1]), req, true
}

// CheckPhase0Form is T-CASE-4: each row names a roadmap line, a requirement of F-02 whose roadmap
// source covers that line, and the owner F-02 gives it.
func CheckPhase0Form(rows []Phase0Row, reqs map[string]Requirement) error {
	for _, r := range rows {
		q, ok := reqs[r.Req]
		switch {
		case !ok:
			return fmt.Errorf("PHASE0.md: %s is not a requirement of the register", r.Req)
		case !q.HasRoadmap || r.Line < q.First || r.Line > q.Last:
			return fmt.Errorf("PHASE0.md: %s has its source at roadmap %d-%d, the row says %d", r.Req, q.First, q.Last, r.Line)
		case q.Owner != r.Owner:
			return fmt.Errorf("PHASE0.md: %s is owned by %s in the register, the row says %s", r.Req, q.Owner, r.Owner)
		}
	}
	return nil
}

// AcceptedPackages reads WORK_STATUS.md: the package ids whose state cell starts with "accepted".
func AcceptedPackages(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if m := reStatusRow.FindStringSubmatch(line); m != nil && strings.HasPrefix(strings.TrimSpace(m[2]), "accepted") {
			out[m[1]] = true
		}
	}
	return out
}

// CheckPhase0Covered is T-P0-2 (REQ-WP-0049): every row of an accepted package names at least one
// golden case that exists and gates, or a Go test that exists in the named folder.
func (s *Suite) CheckPhase0Covered(root string, rows []Phase0Row, accepted map[string]bool) error {
	for _, r := range rows {
		if !accepted[r.Owner] {
			continue
		}
		if len(r.Evidence) == 0 {
			return fmt.Errorf("PHASE0.md: %s of accepted package %s names no gating case and no test", r.Req, r.Owner)
		}
		for _, e := range r.Evidence {
			if err := s.checkEvidence(root, e); err != nil {
				return fmt.Errorf("PHASE0.md: %s: %w", r.Req, err)
			}
		}
	}
	return nil
}

func (s *Suite) checkEvidence(root, e string) error {
	kind, ref, _ := strings.Cut(e, ":")
	if kind == "case" {
		c, err := s.Load(filepath.Join(s.cfg.Golden, casesDir, filepath.FromSlash(ref)+".json"))
		if err != nil {
			return err
		}
		if !c.Gating() {
			return fmt.Errorf("case %s is %s, not gating", ref, c.Label())
		}
		return nil
	}
	dir, name, _ := cutLast(ref, ".")
	found, err := HasTest(filepath.Join(root, filepath.FromSlash(dir)), name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no test %s in %s", name, dir)
	}
	return nil
}

// HasTest reports whether a _test.go file of the folder that the build context of this platform
// selects defines func <name>(t *testing.T): the set that "go test -list" lists, found without
// starting a nested go command.
func HasTest(dir, name string) (bool, error) {
	files, err := testFiles(dir)
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if definesTest(f, name) {
			return true, nil
		}
	}
	return false, nil
}

func definesTest(f *ast.File, name string) bool {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == name && fn.Type.Params != nil && len(fn.Type.Params.List) == 1 {
			return true
		}
	}
	return false
}
