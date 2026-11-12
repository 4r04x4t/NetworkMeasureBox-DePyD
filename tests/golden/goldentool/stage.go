package main

import (
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"nmb/tests/golden/goldenfile"
)

// defaultMeminfo is the fixed /proc/meminfo of a run without its own (a Pi 4 with 4 GB); it
// chooses the reference's SQLite pragmas the same way on every capturing machine (5.3 point 5).
const defaultMeminfo = "MemTotal:        3884388 kB\nMemFree:         3000000 kB\nMemAvailable:    3400000 kB\nSwapTotal:             0 kB\nSwapFree:              0 kB\n"

// runConfig is run.json: what the driver needs of groups.tsv.
type runConfig struct {
	Group string   `json:"group"`
	Calls []string `json:"calls"`
	Sinks []string `json:"sinks"`
	Patch []string `json:"patch"`
}

// cmdStage fills a run folder of a batch: input.json (canonical), run.json, the input files the
// input names under inputs/ (copied from GOLDEN/inputs/, regular files only, never through a
// symbolic link), and .meminfo (the input's meminfo file or the fixed default). The input is
// checked first as the loader checks a case's input (brief section 9): the group's kinds, calls,
// patches and sinks, and no symbolic link anywhere in an input file's path below GOLDEN/inputs/;
// nothing is staged for an input that fails.
func cmdStage(args []string, out io.Writer) error {
	if err := needArgs(args, 4); err != nil {
		return err
	}
	inFile, golden, dir, group := args[0], args[1], args[2], args[3]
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
	if err := s.ValidateInput(group, raw); err != nil {
		return err
	}
	if err := goldenfile.CheckInputFiles(filepath.Join(golden, "inputs"), raw); err != nil {
		return err
	}
	if err := mkdirAll(dir); err != nil {
		return err
	}
	if err := writeCanonical(filepath.Join(dir, "input.json"), raw); err != nil {
		return err
	}
	cfg := runConfig{Group: group, Calls: append([]string{}, g.Calls...), Sinks: append([]string{}, g.Sinks...),
		Patch: append([]string{}, g.Patch...)}
	if err := writeCanonical(filepath.Join(dir, "run.json"), cfg); err != nil {
		return err
	}
	return stageFiles(raw, filepath.Join(golden, "inputs"), dir)
}

func stageFiles(raw *goldenfile.RawInput, inputs, dir string) error {
	for _, rel := range []string{raw.DB, raw.File, raw.Meminfo, raw.Tree} {
		if rel == "" {
			continue
		}
		if err := copyTree(filepath.Join(inputs, filepath.FromSlash(rel)), filepath.Join(dir, "inputs", filepath.FromSlash(rel))); err != nil {
			return err
		}
	}
	meminfo := []byte(defaultMeminfo)
	if raw.Meminfo != "" {
		data, err := readFile(filepath.Join(inputs, filepath.FromSlash(raw.Meminfo)))
		if err != nil {
			return err
		}
		meminfo = data
	}
	return writeFile(filepath.Join(dir, ".meminfo"), meminfo)
}

// copyTree copies a file or a folder; a symbolic link or any other special file is refused.
func copyTree(from, to string) error {
	return walkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		target := filepath.Join(to, rel)
		switch {
		case d.IsDir():
			return mkdirAll(target)
		case !d.Type().IsRegular():
			return fmt.Errorf("input %s is not a regular file", p)
		}
		if err := mkdirAll(filepath.Dir(target)); err != nil {
			return err
		}
		return copyFile(p, target)
	})
}

// cmdCaseRuns prints the four runs of an input as "zone<TAB>seed" lines: UTC and
// Pacific/Chatham with seeds 0 and 1, or, for an input that declares a zone, that zone with each
// seed twice (5.3 point 4).
func cmdCaseRuns(args []string, out io.Writer) error {
	if err := needArgs(args, 1); err != nil {
		return err
	}
	raw, err := goldenfile.ReadInput(filepath.Dir(args[0]), filepath.Base(args[0]))
	if err != nil {
		return err
	}
	var runs []string
	for _, r := range goldenfile.RunsOf(raw.Zone) {
		runs = append(runs, fmt.Sprintf("%s\t%d", r.Zone, r.Seed))
	}
	_, err = fmt.Fprintln(out, strings.Join(runs, "\n"))
	return err
}
