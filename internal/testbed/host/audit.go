package host

import (
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"testing"
)

// Created is one file found under a root after a run.
type Created struct {
	Root       string
	Name       string // slash-separated, relative to the root
	Registered bool
}

// RootsAudit lists every file created under the roots of a layout, after a whole run in which
// every root was a fresh folder, and fails the test for each file that no entry of the register
// allows (F-04c T-SPEC-2, brief F-06 5.2.7). The register entries are "ROOT/<pattern>" with the
// patterns of path.Match (the file register spec/files/registry.json once it exists); folders
// are not listed. Reads by a separate binary are not seen: fanotify needs CAP_SYS_ADMIN.
func RootsAudit(t testing.TB, p *Paths, register []string) []Created {
	t.Helper()
	var out []Created
	for _, root := range AllRoots() {
		dir := p.roots[root]
		_ = filepath.WalkDir(dir, func(full string, e fs.DirEntry, err error) error {
			if err != nil {
				t.Errorf("host.RootsAudit: reading %s: %v", full, err)
				return nil
			}
			if e.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(dir, full)
			if rerr != nil {
				t.Errorf("host.RootsAudit: %v", rerr)
				return nil
			}
			c := Created{Root: root, Name: filepath.ToSlash(rel)}
			c.Registered = registered(register, root+"/"+c.Name)
			out = append(out, c)
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root+out[i].Name < out[j].Root+out[j].Name })
	for _, c := range out {
		if !c.Registered {
			t.Errorf("host.RootsAudit: %s/%s was created but is not in the file register", c.Root, c.Name)
		}
	}
	return out
}

func registered(register []string, name string) bool {
	for _, pat := range register {
		if ok, err := path.Match(pat, name); err == nil && ok {
			return true
		}
	}
	return false
}
