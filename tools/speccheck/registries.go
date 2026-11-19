package main

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/spectree"
)

// maxRegisterBytes bounds a Markdown register read for its ids (the fault register is about
// 440 KB today).
const maxRegisterBytes = 16 << 20

// errNoSource is the error of a registry whose source file is not in the tree.
var errNoSource = errors.New("its source file is not in the tree")

// jsonRegistry is a registry held in a spec file: the values of one member of the items of a
// top-level list.
type jsonRegistry struct {
	file, list, member string
}

// jsonRegistries are the registries of spec files that x-ref-kind and x-keys may name (F-04.md
// 1.5; brief F-07 4.1, 4.5). A package that adds a registry adds its row here.
func jsonRegistries() map[string]jsonRegistry {
	return map[string]jsonRegistry{
		"kind":      {spectree.KindsPath, "kinds", "kind"},
		"module":    {"spec/modules.json", "modules", "module"},
		"route":     {"spec/api/routes.json", "routes", "id"},
		"api_error": {"spec/api/errors.json", "codes", "code"},
		"compare":   {"spec/vectors/compare.json", "kinds", "kind"},
	}
}

// packageSource is the list of the work packages: the requirements register by package (F-02),
// one heading "### <id> <name>" per package of the work plan.
const packageSource = "docs/requirements/BY_PACKAGE.md"

// patterns are the grammars the registries read with, compiled once per run.
type patterns struct {
	codeList, kf, req, local, kfHeading, firstCell, pkgHeading *regexp.Regexp
}

func newPatterns() patterns {
	return patterns{
		// codeList: the name of a code list, the file name of spec/codes/<list>.json.
		codeList: regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`),
		// Ids cited in spec files (F-04.md 1.5: "every F04x-R/REQ/KF id cited in a spec file
		// exists"): fault ids, requirement ids of F-02 and the local requirement ids of a brief.
		kf:    regexp.MustCompile(`\bKF-[0-9]{4}\b`),
		req:   regexp.MustCompile(`\bREQ-[A-Z]{2}-[0-9]{4}\b`),
		local: regexp.MustCompile(`\b([A-Z])([0-9]{2})([a-z]?)-R[0-9]{2,3}\b`),
		// Where the registers define them: a heading of the fault register, the first cell of a
		// table row of the requirements register and of a brief.
		kfHeading: regexp.MustCompile(`(?m)^### (KF-[0-9]{4}):`),
		firstCell: regexp.MustCompile(`(?m)^\| ([A-Z0-9a-z-]+) \|`),
		// pkgHeading: a package of the register by package (C-01, X2-01).
		pkgHeading: regexp.MustCompile(`(?m)^### ([A-Z][A-Z0-9]?-[0-9]{2}) `),
	}
}

// reqSources is the folder of the requirements register (F-02).
const reqSources = "docs/requirements/parts"

// registries answers the lookups of one tree; each registry is read once.
type registries struct {
	tree  *spectree.Tree
	pat   patterns
	cache map[string]map[string]bool
	errs  map[string]error
}

func newRegistries(t *spectree.Tree) *registries {
	return &registries{tree: t, pat: newPatterns(), cache: map[string]map[string]bool{}, errs: map[string]error{}}
}

// Lookup implements schema.Resolver. A part of a package (F-04e, F-07a) is in the package
// registry when its package is.
func (r *registries) Lookup(registry, value string) (bool, bool, error) {
	set, known, err := r.set(registry)
	if !known || err != nil {
		return known, false, err
	}
	if registry == "package" && packageID().MatchString(value) {
		value = strings.TrimRight(value, "abcdefghijklmnopqrstuvwxyz")
	}
	return true, set[value], nil
}

func (r *registries) set(registry string) (map[string]bool, bool, error) {
	if s, ok := r.cache[registry]; ok {
		return s, true, r.errs[registry]
	}
	s, known, err := r.read(registry)
	if !known {
		return nil, false, nil
	}
	r.cache[registry], r.errs[registry] = s, err
	return s, true, err
}

func (r *registries) read(registry string) (map[string]bool, bool, error) {
	if list, ok := strings.CutPrefix(registry, "code:"); ok {
		if !r.pat.codeList.MatchString(list) {
			return nil, false, nil
		}
		s, err := r.fromJSON(jsonRegistry{file: "spec/codes/" + list + ".json", list: "values", member: "value"})
		return s, true, err
	}
	switch registry {
	case "meta":
		return r.metaNames(), true, nil
	case "code_list":
		return r.codeListNames(), true, nil
	case "package":
		s, err := readPackages(r.tree.Repo, r.pat)
		return s, true, err
	case "kf", "req", "local_req":
		return nil, true, fmt.Errorf("registry %s holds ids, read by the ids check", registry)
	}
	jr, ok := jsonRegistries()[registry]
	if !ok {
		return nil, false, nil
	}
	s, err := r.fromJSON(jr)
	return s, true, err
}

func (r *registries) fromJSON(jr jsonRegistry) (map[string]bool, error) {
	f := r.tree.ByPath[jr.file]
	if f == nil || f.Value == nil {
		return nil, fmt.Errorf("%s: %w", jr.file, errNoSource)
	}
	out := map[string]bool{}
	if list := f.Value.Get(jr.list); list != nil {
		for _, it := range list.Items {
			if v := it.Get(jr.member); v != nil && v.Kind == specjson.String {
				out[v.Str] = true
			}
		}
	}
	return out, nil
}

// metaNames: the kinds of the meta-schemas of the tree (spec/meta/<name>.schema.json).
func (r *registries) metaNames() map[string]bool {
	out := map[string]bool{}
	for _, f := range r.tree.Files {
		if dir, name := path.Split(f.Path); dir == "spec/meta/" && strings.HasSuffix(name, ".schema.json") {
			out[spectree.MetaName(f.Path)] = true
		}
	}
	return out
}

// codeListNames: the code lists of the tree, the files spec/codes/<list>.json with the codes
// meta-schema (an event parameter of type code:<list> names one, F-04.md 1.5).
func (r *registries) codeListNames() map[string]bool {
	out := map[string]bool{}
	for _, f := range r.tree.Spec() {
		name, ok := strings.CutPrefix(f.Path, codesDir)
		if ok && f.Meta == codesMetaPath && !strings.Contains(name, "/") {
			out[strings.TrimSuffix(name, ".json")] = true
		}
	}
	return out
}

// readPackages reads the package ids of the register by package (each file of
// spec/files/registry.json and each folder of spec/kinds.json has an owner package, F-04.md 1.5).
func readPackages(repo *specfs.Repo, pat patterns) (map[string]bool, error) {
	data, err := repo.ReadFile(packageSource, maxRegisterBytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", packageSource, err)
	}
	out := map[string]bool{}
	for _, m := range pat.pkgHeading.FindAllSubmatch(data, -1) {
		out[string(m[1])] = true
	}
	return out, nil
}

// idSet returns the ids of one id registry, reading its Markdown source.
func (r *registries) idSet(key string, read func(*specfs.Repo, patterns) (map[string]bool, error)) (map[string]bool, error) {
	if s, ok := r.cache["ids:"+key]; ok {
		return s, r.errs["ids:"+key]
	}
	s, err := read(r.tree.Repo, r.pat)
	r.cache["ids:"+key], r.errs["ids:"+key] = s, err
	return s, err
}

func readKF(repo *specfs.Repo, pat patterns) (map[string]bool, error) {
	data, err := repo.ReadFile("KNOWN_PYTHON_FAULTS.md", maxRegisterBytes)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range pat.kfHeading.FindAllSubmatch(data, -1) {
		out[string(m[1])] = true
	}
	return out, nil
}

func readREQ(repo *specfs.Repo, pat patterns) (map[string]bool, error) {
	entries, err := repo.Walk(reqSources)
	if err != nil || len(entries) == 0 {
		return nil, fmt.Errorf("%s: %w", reqSources, errNoSource)
	}
	out := map[string]bool{}
	for _, e := range entries {
		if e.Link || e.Odd || !strings.HasSuffix(e.Path, ".md") {
			continue
		}
		data, err := repo.ReadFile(e.Path, maxRegisterBytes)
		if err != nil {
			return nil, err
		}
		for _, m := range pat.firstCell.FindAllSubmatch(data, -1) {
			out[string(m[1])] = true
		}
	}
	return out, nil
}

// readLocal reads the local requirement list of the brief an id belongs to: F04f-R15 is a row
// of docs/briefs/F-04f.md.
func readLocal(brief string) func(*specfs.Repo, patterns) (map[string]bool, error) {
	return func(repo *specfs.Repo, pat patterns) (map[string]bool, error) {
		data, err := repo.ReadFile("docs/briefs/"+brief+".md", maxRegisterBytes)
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for _, m := range pat.firstCell.FindAllSubmatch(data, -1) {
			out[string(m[1])] = true
		}
		return out, nil
	}
}
