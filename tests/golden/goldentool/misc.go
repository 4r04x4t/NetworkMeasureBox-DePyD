package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"nmb/tests/golden/goldenfile"
)

// cmdValidate loads each case with the suite (all rules of T-CASE-1 and T-REV-2/3), so the
// capture never runs a case the gate would refuse.
func cmdValidate(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("no case named")
	}
	s, err := suite()
	if err != nil {
		return err
	}
	for _, path := range args {
		c, err := s.Load(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\t%s\n", c.ID, c.Label())
	}
	return nil
}

// cmdCaseInput writes the case's input object, canonical, for the driver.
func cmdCaseInput(args []string, out io.Writer) error {
	if err := needArgs(args, 2); err != nil {
		return err
	}
	data, err := readFile(args[0])
	if err != nil {
		return err
	}
	c, err := goldenfile.ParseCase(data)
	if err != nil {
		return err
	}
	return writeCanonical(args[1], c.Input)
}

// cmdField prints the value at a dotted path of a JSON file (object keys; array indexes as
// numbers), canonical, for the self-test's assertions.
func cmdField(args []string, out io.Writer) error {
	if err := needArgs(args, 2); err != nil {
		return err
	}
	data, err := readFile(args[0])
	if err != nil {
		return err
	}
	tree, err := goldenfile.ParseTree(data)
	if err != nil {
		return err
	}
	v, err := walk(tree, args[1])
	if err != nil {
		return err
	}
	line, err := goldenfile.CanonicalLine(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", line)
	return err
}

func walk(v any, path string) (any, error) {
	if path == "" || path == "." {
		return v, nil
	}
	for _, part := range strings.Split(path, ".") {
		switch t := v.(type) {
		case map[string]any:
			next, ok := t[part]
			if !ok {
				return nil, fmt.Errorf("no key %q", part)
			}
			v = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(t) {
				return nil, fmt.Errorf("no index %q", part)
			}
			v = t[i]
		default:
			return nil, fmt.Errorf("%q: not an object or array", part)
		}
	}
	return v, nil
}

// cmdHashKF prints "<id> <hash>" for register entries, for the reviewer's register_hashes.
func cmdHashKF(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("no id named")
	}
	s, err := suite()
	if err != nil {
		return err
	}
	for _, id := range args {
		e, ok := s.Register().Entries[id]
		if !ok {
			return fmt.Errorf("%s is not an entry of the register", id)
		}
		fmt.Fprintf(out, "%s %s\n", id, e.Hash)
	}
	return nil
}

// cmdHashPython prints the hash of a case's python field (of an exchange case, its recording),
// for the reviewer's python_sha256.
func cmdHashPython(args []string, out io.Writer) error {
	if err := needArgs(args, 1); err != nil {
		return err
	}
	data, err := readFile(args[0])
	if err != nil {
		return err
	}
	c, err := goldenfile.ParseCase(data)
	if err != nil {
		return err
	}
	h, ok, err := goldenfile.ReferenceSHA256(c)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s has no python field yet", c.ID)
	}
	_, err = fmt.Fprintln(out, h)
	return err
}

// cmdHarnessHash prints the hash of the harness files that PYREF_SELFTEST.tsv records.
func cmdHarnessHash(args []string, out io.Writer) error {
	if err := needArgs(args, 0); err != nil {
		return err
	}
	root, err := goldenfile.RepoRoot()
	if err != nil {
		return err
	}
	h, err := goldenfile.HarnessHash(root)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, h)
	return err
}

// cmdHarnessFiles prints the harness files and folders (relative to the repository), one per
// line: tools/pyref.sh names the commit that last changed them as the capture's driver.
func cmdHarnessFiles(args []string, out io.Writer) error {
	if err := needArgs(args, 0); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, strings.Join(goldenfile.HarnessFiles(), "\n"))
	return err
}
