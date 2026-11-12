package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nmb/tests/golden/goldenfile"
)

// cmdNewCase writes an open case of GROUP with the input of INPUTFILE: no python, no expected,
// review open with the reason that nobody reviewed it yet. A capture then fills python.
func cmdNewCase(args []string, out io.Writer) error {
	if err := needArgs(args, 4); err != nil {
		return err
	}
	group, name, inFile, dest := args[0], args[1], args[2], args[3]
	s, err := suite()
	if err != nil {
		return err
	}
	g, ok := s.Groups().ByName[group]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", group)
	}
	raw, err := goldenfile.ReadInput(filepath.Dir(inFile), filepath.Base(inFile))
	if err != nil {
		return err
	}
	c := &goldenfile.Case{ID: group + "/" + name, Group: group, Owner: g.Owner, Phase0: []string{}, Input: *raw,
		Review: goldenfile.Review{Verdict: goldenfile.VerdictOpen, KF: []string{}, CheckedKF: []string{},
			RegisterHashes: map[string]string{}, Note: "not reviewed yet"}}
	if err := mkdirAll(filepath.Dir(dest)); err != nil {
		return err
	}
	return writeCase(dest, c)
}

// cmdPlantReview is the self-test's planted reviewer (tools/pyref.sh selftest only): it writes a
// review "same" with expected equal to python (for a --help case, Python's properties), the hash
// of the python field and every register entry naming the owner. Real reviews are written by a person or agent who did not capture.
//
// With VERDICT KF ERRORKIND (python_wrong F05-P5 refused) it writes a python_wrong review whose
// expected output is that error kind.
func cmdPlantReview(args []string, out io.Writer) error {
	if len(args) != 1 && len(args) != 4 {
		return fmt.Errorf("want CASE [python_wrong KF ERRORKIND]")
	}
	if os.Getenv("NMB_PYREF_SELFTEST") != "1" {
		return fmt.Errorf("plant-review is the self-test's planted reviewer only")
	}
	s, err := suite()
	if err != nil {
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
	if c.Python == nil || c.Python.Run == nil {
		return fmt.Errorf("%s has no single python output", c.ID)
	}
	r := c.Python.Run
	c.Expected = &goldenfile.Expected{Output: r.Output, Encoding: r.Encoding, Calls: r.Calls, Frames: r.Frames}
	if goldenfile.IsHelp(&c.Input) {
		// A --help case states properties, never bytes (brief 3.8, 5.5).
		if c.Expected, err = goldenfile.PropertiesExpected(goldenfile.ObservedOfPython(r, c.ErrorKinds)); err != nil {
			return fmt.Errorf("%s: %w", c.ID, err)
		}
	}
	h, err := goldenfile.PythonSHA256(c.Python)
	if err != nil {
		return err
	}
	ids := s.Register().EntriesNaming(c.Owner)
	hashes := map[string]string{}
	for _, id := range ids {
		hashes[id] = s.Register().Entries[id].Hash
	}
	c.Review = goldenfile.Review{Verdict: goldenfile.VerdictSame, KF: []string{}, CheckedKF: append([]string{}, ids...),
		RegisterHashes: hashes, PythonSHA256: &h, Register: "self-test", Note: "planted review of the self-test"}
	if len(args) == 4 {
		kind := args[3]
		c.Review.Verdict, c.Review.KF = args[1], []string{args[2]}
		c.Expected = &goldenfile.Expected{Encoding: goldenfile.EncNone, ErrorKind: &kind}
	}
	return writeCase(args[0], c)
}
