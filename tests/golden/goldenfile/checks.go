package goldenfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// Files of the suite-wide checks of T-CASE-1.
const (
	// ManifestFile lists the Python-written database files (brief 5.2), relative to the repository.
	ManifestFile   = "spec/vectors/db/python/MANIFEST.tsv"
	manifestHeader = "file\tvariant\tsource\tsha256"
	// searchFile is written by tools/pyref.sh into each captured group's folder: the result of
	// the source search of 5.3 point 6 (host facts, SQL clock).
	searchFile   = "_search.tsv"
	searchHeader = "module\tline\tpattern\tstatus"
)

// FixtureDescription is the part of a database description (5.2) that the gate checks.
type FixtureDescription struct {
	Path    string
	Markers string
}

// FixtureDescriptions finds the database descriptions under inputs/: JSON objects with a
// "markers" and a "tables" key.
func FixtureDescriptions(golden string) ([]FixtureDescription, error) {
	root := filepath.Join(golden, inputsDir)
	var out []FixtureDescription
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return fs.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".json") {
			return nil
		}
		desc, ok, err := readDescription(p)
		if err != nil || !ok {
			return err
		}
		rel, _ := filepath.Rel(golden, p)
		desc.Path = filepath.ToSlash(rel)
		out = append(out, desc)
		return nil
	})
	return out, err
}

func readDescription(p string) (FixtureDescription, bool, error) {
	data, err := readSmall(p)
	if err != nil {
		return FixtureDescription{}, false, err
	}
	tree, err := ParseTree([]byte(data))
	if err != nil {
		return FixtureDescription{}, false, fmt.Errorf("%s: %w", p, err)
	}
	obj, ok := tree.(map[string]any)
	if !ok {
		return FixtureDescription{}, false, nil
	}
	markers, hasMarkers := obj["markers"].(string)
	if _, hasTables := obj["tables"]; !hasMarkers || !hasTables {
		return FixtureDescription{}, false, nil
	}
	switch markers {
	case "both", "markers", "nomarkers":
		return FixtureDescription{Markers: markers}, true, nil
	}
	return FixtureDescription{}, false, fmt.Errorf("%s: markers %q is not both, markers or nomarkers", p, markers)
}

// ManifestRow is one line of MANIFEST.tsv.
type ManifestRow struct {
	File, Variant, Source, SHA256 string
}

// CheckManifest is the manifest part of T-CASE-1 (REQ-RM-0208, REQ-CL-0141): a description that
// asks for both variants has exactly two files, variants markers and nomarkers; every listed file
// exists with its SHA-256.
func CheckManifest(root, golden string) error {
	descs, err := FixtureDescriptions(golden)
	if err != nil {
		return err
	}
	rows, err := readManifest(filepath.Join(root, ManifestFile))
	if err != nil {
		return err
	}
	for _, d := range descs {
		if err := checkVariants(d, rows); err != nil {
			return err
		}
	}
	for _, r := range rows {
		sum, err := fileSHA256(filepath.Join(root, filepath.Dir(ManifestFile), r.File))
		if err != nil {
			return fmt.Errorf("manifest: %s: %w", r.File, err)
		}
		if sum != r.SHA256 {
			return fmt.Errorf("manifest: %s has SHA-256 %s, the manifest says %s", r.File, sum, r.SHA256)
		}
	}
	return nil
}

func checkVariants(d FixtureDescription, rows []ManifestRow) error {
	var variants []string
	for _, r := range rows {
		if r.Source == d.Path {
			variants = append(variants, r.Variant)
		}
	}
	sort.Strings(variants)
	want := []string{d.Markers}
	if d.Markers == "both" {
		want = []string{"markers", "nomarkers"}
	}
	if strings.Join(variants, ",") != strings.Join(want, ",") {
		return fmt.Errorf("manifest: description %s needs the variants %v, the manifest lists %v", d.Path, want, variants)
	}
	return nil
}

func readManifest(path string) ([]ManifestRow, error) {
	data, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 0 || lines[0] != manifestHeader {
		return nil, fmt.Errorf("manifest: header must be %q", manifestHeader)
	}
	var rows []ManifestRow
	for i, l := range lines[1:] {
		c := strings.Split(l, "\t")
		if len(c) != 4 || !reSHA256.MatchString(c[3]) || (c[1] != "markers" && c[1] != "nomarkers") || checkInputPath("file", c[0]) != nil {
			return nil, fmt.Errorf("manifest line %d: want file, markers|nomarkers, source, SHA-256", i+2)
		}
		rows = append(rows, ManifestRow{c[0], c[1], c[2], c[3]})
	}
	return rows, nil
}

func fileSHA256(path string) (string, error) {
	f, err := openFile(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CheckSearch is the source-search part of T-CASE-1 (5.3 point 6): every group with a captured
// case has the _search.tsv the capture wrote, and it lists no hit that groups.tsv does not allow:
// an "allowed" row whose path:line:name the group's host_fact_allow column no longer lists fails
// at once, not only at the next capture (verifier F-05a round 3, minor 1).
func (s *Suite) CheckSearch(group string, cases []*Case) error {
	captured := false
	for _, c := range cases {
		captured = captured || c.Python != nil
	}
	if !captured {
		return nil
	}
	data, err := readSmall(filepath.Join(s.cfg.Golden, casesDir, group, searchFile))
	if err != nil {
		return fmt.Errorf("group %s has captured cases but no %s from tools/pyref.sh: %w", group, searchFile, err)
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if lines[0] != searchHeader {
		return fmt.Errorf("%s/%s: header must be %q", group, searchFile, searchHeader)
	}
	g, ok := s.groups.ByName[group]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", group)
	}
	for i, l := range lines[1:] {
		c := strings.Split(l, "\t")
		if len(c) != 4 || !strings.HasPrefix(c[3], "allowed: ") {
			return fmt.Errorf("%s/%s line %d: a source-search hit that groups.tsv does not allow: %s", group, searchFile, i+2, l)
		}
		if _, listed := g.HostFactAllow[c[0]+":"+c[1]+":"+c[2]]; !listed {
			return fmt.Errorf("%s/%s line %d: hit %s:%s:%s is recorded as allowed, but groups.tsv no longer allows it", group, searchFile, i+2, c[0], c[1], c[2])
		}
	}
	return nil
}
