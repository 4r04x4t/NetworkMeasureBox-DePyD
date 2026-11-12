package goldenfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Paths of the golden files inside the native repository.
const (
	GoldenDir      = "tests/golden"
	RegisterFile   = "KNOWN_PYTHON_FAULTS.md"
	BriefFile      = "docs/briefs/F-05.md"
	groupsFile     = "groups.tsv"
	casesDir       = "cases"
	inputsDir      = "inputs"
	gatePackageEnv = "NMB_GATE_PACKAGE"
)

// Config names the files a Suite reads; tests point it at planted copies.
type Config struct {
	// Golden is the folder holding groups.tsv, cases/ and inputs/.
	Golden string
	// Register is the path of KNOWN_PYTHON_FAULTS.md.
	Register string
	// Brief is the path of the F-05 brief, whose section 12 lists the proposal ids.
	Brief string
	// GatePackage is the package under gate (NMB_GATE_PACKAGE), "" for the whole-build gate.
	GatePackage string
}

// Suite holds what the checks of every case need.
type Suite struct {
	cfg       Config
	groups    *Groups
	register  *FaultRegister
	proposals map[string]bool
}

// RepoRoot finds the native repository root: the nearest folder upwards from the working folder
// whose go.mod declares module nmb (test binaries run in their package folder, also under QEMU).
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		data, err := readFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(data), "module nmb\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("goldenfile: no go.mod of module nmb above the working folder")
		}
		dir = parent
	}
}

// DefaultConfig is the configuration of the repository the test runs in, with NMB_GATE_PACKAGE
// from the environment (validated).
func DefaultConfig() (Config, error) {
	root, err := RepoRoot()
	if err != nil {
		return Config{}, err
	}
	pkg := os.Getenv(gatePackageEnv)
	if pkg != "" && !rePackage.MatchString(pkg) {
		return Config{}, fmt.Errorf("goldenfile: %s=%q is not a package id (usage error, never a pass)", gatePackageEnv, pkg)
	}
	return Config{
		Golden:      filepath.Join(root, GoldenDir),
		Register:    filepath.Join(root, RegisterFile),
		Brief:       filepath.Join(root, BriefFile),
		GatePackage: pkg,
	}, nil
}

// NewSuite reads the groups table, the register and the proposal list.
func NewSuite(cfg Config) (*Suite, error) {
	if cfg.GatePackage != "" && !rePackage.MatchString(cfg.GatePackage) {
		return nil, fmt.Errorf("goldenfile: gate package %q is not a package id", cfg.GatePackage)
	}
	groups, err := readSmall(filepath.Join(cfg.Golden, groupsFile))
	if err != nil {
		return nil, err
	}
	s := &Suite{cfg: cfg}
	if s.groups, err = ParseGroups(groups); err != nil {
		return nil, err
	}
	reg, err := readFile(cfg.Register)
	if err != nil {
		return nil, fmt.Errorf("goldenfile: %w", err)
	}
	if s.register, err = ParseRegister(string(reg)); err != nil {
		return nil, err
	}
	brief, err := readFile(cfg.Brief)
	if err != nil {
		return nil, fmt.Errorf("goldenfile: %w", err)
	}
	s.proposals = ParseProposals(string(brief))
	return s, nil
}

// readSmall reads a file of at most MaxFileBytes.
func readSmall(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("goldenfile: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("goldenfile: %s is not a regular file", path)
	}
	if info.Size() > MaxFileBytes {
		return "", fmt.Errorf("goldenfile: %s: %w", path, ErrTooLarge)
	}
	data, err := readFile(path)
	return string(data), err
}

// Groups returns the parsed groups table.
func (s *Suite) Groups() *Groups { return s.groups }

// Register returns the parsed fault register.
func (s *Suite) Register() *FaultRegister { return s.register }

// Config returns the suite's configuration.
func (s *Suite) Config() Config { return s.cfg }

// CaseFiles lists the case files of a group ("" for all), sorted; a file that is not a regular
// file (a symbolic link, for example) is an error.
func (s *Suite) CaseFiles(group string) ([]string, error) {
	root := filepath.Join(s.cfg.Golden, casesDir)
	if group != "" {
		root = filepath.Join(root, group)
	}
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == root {
				return fs.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("goldenfile: %s is not a regular file", path)
		}
		out = append(out, path)
		return nil
	})
	sort.Strings(out)
	return out, err
}

// Load reads, parses and validates one case file and works out its state (gating, open or
// stale) for this suite.
func (s *Suite) Load(path string) (*Case, error) {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	data, err := readSmall(path)
	if err != nil {
		return nil, err
	}
	c, err := ParseCase([]byte(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.path = path
	if err := s.Validate(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.state = s.stateOf(c)
	return c, nil
}

// LoadGroup loads every case of a group; the first bad file is an error.
func (s *Suite) LoadGroup(group string) ([]*Case, error) {
	if _, ok := s.groups.ByName[group]; !ok {
		return nil, fmt.Errorf("goldenfile: group %q is not in groups.tsv", group)
	}
	files, err := s.CaseFiles(group)
	if err != nil {
		return nil, err
	}
	var out []*Case
	for _, f := range files {
		c, err := s.Load(f)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// readFile and openFile clean the path first: every path of this package is built from the
// repository root or a test's temporary folder and a fixed relative path or a listed file.
func readFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path))
}

func openFile(path string) (*os.File, error) {
	return os.Open(filepath.Clean(path))
}
