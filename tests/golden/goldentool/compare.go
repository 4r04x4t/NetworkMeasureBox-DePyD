package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"nmb/tests/golden/goldenfile"
)

func jsonUnmarshal(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// sideFiles is one SIDE=IN:FILE argument: the inputs the side was sent and its output.
type sideFiles struct {
	side, in, file string
}

func parseSides(args []string) ([]sideFiles, error) {
	var out []sideFiles
	for _, a := range args {
		side, rest, ok := strings.Cut(a, "=")
		in, file, ok2 := strings.Cut(rest, ":")
		if !ok || !ok2 || !goldenfile.ValidSide(side) {
			return nil, fmt.Errorf("%q is not SIDE=IN:FILE", a)
		}
		out = append(out, sideFiles{side, in, file})
	}
	if len(out) < 2 || len(out) > 3 {
		return nil, fmt.Errorf("compare two or three sides, not %d", len(out))
	}
	return out, nil
}

// cmdCompare reads every side's lines (checked against the inputs it was sent), compares each
// pair on each input and each side with the recording of an exchange, classifies the differences
// with the group's case reviews and writes the report; exit 1 when there is a finding.
func cmdCompare(args []string, out io.Writer) error {
	if len(args) < 5 {
		return fmt.Errorf("want GROUP ALLIN REPORTDIR and two or three SIDE=IN:FILE")
	}
	group, allIn, reportDir := args[0], args[1], args[2]
	sides, err := parseSides(args[3:])
	if err != nil {
		return err
	}
	inputs, err := diffInputs(allIn)
	if err != nil {
		return err
	}
	lines, accepted, names := map[string][]*goldenfile.Line{}, map[string][]string{}, []string{}
	for _, sf := range sides {
		sent, err := goldenfile.InputFiles(sf.in)
		if err != nil {
			return err
		}
		if lines[sf.side], err = goldenfile.ReadLines(sf.file, sf.side, sent); err != nil {
			return err
		}
		accepted[sf.side] = sent
		names = append(names, sf.side)
	}
	known, err := knownFaults(group, inputs)
	if err != nil {
		return err
	}
	res := goldenfile.CompareSides(group, inputs, names, lines, accepted, known)
	if err := goldenfile.WriteReport(reportDir, res); err != nil {
		return err
	}
	c := goldenfile.Counts(res)
	fmt.Fprintf(out, "group %s: %d inputs, %d findings, %d known, %d not applicable; report %s\n", group, len(inputs), c[goldenfile.ClassFinding], c[goldenfile.ClassKnown], c[goldenfile.ClassNotApplicable], reportDir)
	if c[goldenfile.ClassFinding] > 0 {
		return errExit{exitFindings, fmt.Sprintf("%d findings", c[goldenfile.ClassFinding])}
	}
	return nil
}

// diffInputs reads every input of a differential run, in byte order of the file names, with the
// same strict loader as a case's input.
func diffInputs(dir string) ([]goldenfile.DiffInput, error) {
	ids, err := goldenfile.InputFiles(dir)
	if err != nil {
		return nil, err
	}
	out := make([]goldenfile.DiffInput, 0, len(ids))
	for _, id := range ids {
		raw, err := goldenfile.ReadInput(dir, id)
		if err != nil {
			return nil, err
		}
		out = append(out, goldenfile.DiffInput{ID: id, Input: raw})
	}
	return out, nil
}

// knownFaults maps <name>.json of each case of the group that has an expected output to its
// verdict, faults and expected output, when the input file of that name is the case's own input
// (a generated input that only shares the name is not the case).
func knownFaults(group string, inputs []goldenfile.DiffInput) (goldenfile.Known, error) {
	s, err := suite()
	if err != nil {
		return nil, err
	}
	if _, ok := s.Groups().ByName[group]; !ok {
		return nil, fmt.Errorf("group %q is not in groups.tsv", group)
	}
	cases, err := s.LoadGroup(group)
	if err != nil {
		return nil, err
	}
	byName := map[string]*goldenfile.RawInput{}
	for _, in := range inputs {
		byName[in.ID] = in.Input
	}
	known := goldenfile.Known{}
	for _, c := range cases {
		name := strings.TrimPrefix(c.ID, group+"/") + ".json"
		raw, ok := byName[name]
		if c.Expected == nil || !ok {
			continue
		}
		same, err := sameInput(raw, c)
		if err != nil {
			return nil, err
		}
		if same {
			known[name] = goldenfile.KnownCase{Verdict: c.Review.Verdict, Faults: c.Review.KF, Expected: goldenfile.ObservedOfExpected(c.Expected)}
		}
	}
	return known, nil
}

// sameInput: the input file holds the case's input (compared in canonical form).
func sameInput(raw *goldenfile.RawInput, c *goldenfile.Case) (bool, error) {
	a, err := canonicalOf(raw)
	if err != nil {
		return false, err
	}
	b, err := canonicalOf(c.Input)
	return err == nil && bytes.Equal(a, b), err
}

func canonicalOf(v any) ([]byte, error) {
	tree, err := goldenfile.ToTree(v)
	if err != nil {
		return nil, err
	}
	return goldenfile.Canonical(tree)
}
