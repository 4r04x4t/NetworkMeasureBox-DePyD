package goldenfile

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// The record of the last tools/pyref.sh selftest (brief 5.3 point 9) and the hash of the harness
// files it tested; T-CASE-5 checks both in every gate.

// SelftestFile is the record, relative to the repository.
const SelftestFile = "tests/golden/PYREF_SELFTEST.tsv"

// HarnessFiles are the files whose hash the self-test records (the four of brief 5.3 point 9,
// goldentool, which the scripts run, goldenfile, whose comparison, protocol lines and loader
// goldentool runs for T-DIFF-1..9, and the selftest package, the Go adapter those tests run
// against); every regular file below a folder entry counts. The selftest row of groups.tsv
// counts too (HarnessHash): its call list, sinks and patch are what the self-test ran with.
func HarnessFiles() []string {
	return []string{"tools/pyref.sh", "tools/differential.sh", "tests/golden/ADAPTER_PROTOCOL.md", "tests/golden/capture",
		"tests/golden/goldentool", "tests/golden/goldenfile", "tests/golden/selftest"}
}

// harnessGroup is the group of groups.tsv whose row is part of the harness hash.
const harnessGroup = "selftest"

// SelftestTests are the tests the self-test must have passed.
func SelftestTests() []string {
	var out []string
	for i := 1; i <= 16; i++ {
		out = append(out, fmt.Sprintf("T-CAP-%d", i))
	}
	for _, i := range []int{1, 2, 5, 6, 7, 8, 9} {
		out = append(out, fmt.Sprintf("T-DIFF-%d", i))
	}
	return out
}

// HarnessHash is the SHA-256 over the lines "<path>\t<SHA-256 of the file>\n" of every harness
// file, sorted by path, and the line "tests/golden/groups.tsv#selftest\t<SHA-256 of that row>\n";
// a symbolic link or another non-regular file is an error, and so is a table without the row.
func HarnessHash(root string) (string, error) {
	var paths []string
	for _, h := range HarnessFiles() {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(h)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("harness file %s is not a regular file", p)
			}
			rel, _ := filepath.Rel(root, p)
			paths = append(paths, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		sum, err := fileSHA256(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return "", err
		}
		b.WriteString(p + "\t" + sum + "\n")
	}
	row, err := groupRowSHA256(root, harnessGroup)
	if err != nil {
		return "", err
	}
	b.WriteString(GoldenDir + "/" + groupsFile + "#" + harnessGroup + "\t" + row + "\n")
	return sha256Hex([]byte(b.String())), nil
}

// groupRowSHA256 is the SHA-256 of the row of group in the repository's groups.tsv.
func groupRowSHA256(root, group string) (string, error) {
	text, err := readSmall(filepath.Join(root, filepath.FromSlash(GoldenDir), groupsFile))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, group+"\t") {
			return sha256Hex([]byte(line)), nil
		}
	}
	return "", fmt.Errorf("%s/%s has no row of group %s", GoldenDir, groupsFile, group)
}

// Selftest is the parsed record.
type Selftest struct {
	Meta    map[string]string
	Results map[string]string
}

// selftestMeta are the facts the record must state.
func selftestMeta() []string {
	return []string{"native_commit", "reference", "python", "packages", "snapshot", "date", "harness_sha256"}
}

// ParseSelftest reads "meta\t<key>\t<value>" and "test\t<name>\t<result>" lines; '#' starts a
// comment line.
func ParseSelftest(text string) (*Selftest, error) {
	s := &Selftest{Meta: map[string]string{}, Results: map[string]string{}}
	for n, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		c := strings.Split(line, "\t")
		if len(c) != 3 || (c[0] != "meta" && c[0] != "test") {
			return nil, fmt.Errorf("%s line %d: want meta|test, key, value", SelftestFile, n+1)
		}
		target := s.Meta
		if c[0] == "test" {
			target = s.Results
		}
		if _, dup := target[c[1]]; dup {
			return nil, fmt.Errorf("%s line %d: %s twice", SelftestFile, n+1, c[1])
		}
		target[c[1]] = c[2]
	}
	return s, nil
}

// CheckSelftest is T-CASE-5: every required test passed, the record names its facts, and the
// harness has not changed since the record was made.
func CheckSelftest(s *Selftest, harnessHash string) error {
	for _, k := range selftestMeta() {
		if strings.TrimSpace(s.Meta[k]) == "" {
			return fmt.Errorf("%s: no %s; run tools/pyref.sh selftest", SelftestFile, k)
		}
	}
	for _, name := range SelftestTests() {
		if r, ok := s.Results[name]; !ok || r != "pass" {
			return fmt.Errorf("%s: %s is %q, not pass; run tools/pyref.sh selftest", SelftestFile, name, r)
		}
	}
	if s.Meta["harness_sha256"] != harnessHash {
		return fmt.Errorf("%s: the harness changed since the self-test of %s (recorded %s, now %s); run tools/pyref.sh selftest", SelftestFile, s.Meta["date"], s.Meta["harness_sha256"], harnessHash)
	}
	return nil
}
