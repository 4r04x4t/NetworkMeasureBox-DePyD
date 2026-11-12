package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nmb/tests/golden/goldenfile"
)

// kindsLine is the --kinds answer of a side.
type kindsLine struct {
	Calls []string `json:"calls"`
	Kinds []string `json:"kinds"`
}

// cmdKinds prints the --kinds line of side python or mixed:<id> from groups.tsv (5.5 table):
// python takes every kind of the group but exchange, with the group's calls; a mixed state takes
// command and exchange, and call only for the bridge calls.
func cmdKinds(args []string, out io.Writer) error {
	if err := needArgs(args, 2); err != nil {
		return err
	}
	g, err := groupOf(args[0])
	if err != nil {
		return err
	}
	k, err := sideKinds(g, args[1])
	if err != nil {
		return err
	}
	return printCanonical(out, k)
}

// cmdKindsWithin checks the --kinds line a side declared against what groups.tsv lets that side
// accept (5.5 table): a mixed state only the bridge surfaces. A kind or call beyond them stops the
// run (exit 2), so no function-level call input reaches a mixed state.
func cmdKindsWithin(args []string, out io.Writer) error {
	if err := needArgs(args, 3); err != nil {
		return err
	}
	g, err := groupOf(args[0])
	if err != nil {
		return err
	}
	allowed, err := sideKinds(g, args[1])
	if err != nil {
		return err
	}
	var k kindsLine
	if err := readJSON(args[2], &k); err != nil {
		return err
	}
	for _, kind := range k.Kinds {
		if !contains(allowed.Kinds, kind) {
			return fmt.Errorf("side %s declares kind %s, which groups.tsv does not give it for group %s", args[1], kind, g.Name)
		}
	}
	for _, call := range k.Calls {
		if !contains(allowed.Calls, call) {
			return fmt.Errorf("side %s declares call %s, which is not a bridge surface of group %s", args[1], call, g.Name)
		}
	}
	_, err = fmt.Fprintf(out, "side %s: kinds within the bridge surfaces of group %s\n", args[1], g.Name)
	return err
}

func groupOf(name string) (*goldenfile.Group, error) {
	s, err := suite()
	if err != nil {
		return nil, err
	}
	g, ok := s.Groups().ByName[name]
	if !ok {
		return nil, fmt.Errorf("group %q is not in groups.tsv", name)
	}
	return g, nil
}

func sideKinds(g *goldenfile.Group, side string) (kindsLine, error) {
	var k kindsLine
	switch {
	case side == "python":
		k = kindsLine{Calls: g.Calls, Kinds: without(g.Kinds, goldenfile.KindExchange)}
	case strings.HasPrefix(side, "mixed:") && goldenfile.ValidSide(side):
		k = kindsLine{Calls: g.Bridge, Kinds: []string{goldenfile.KindCommand, goldenfile.KindExchange}}
		if len(g.Bridge) > 0 {
			k.Kinds = append(k.Kinds, goldenfile.KindCall)
		}
		k.Calls = append(append([]string{}, k.Calls...), commandsOf(g)...)
	default:
		return k, fmt.Errorf("side %q: only python and mixed:<id> are answered from groups.tsv", side)
	}
	k.Calls = append([]string{}, k.Calls...)
	k.Kinds = append([]string{}, k.Kinds...)
	return k, nil
}

func commandsOf(g *goldenfile.Group) []string {
	if !contains(g.Kinds, goldenfile.KindCommand) {
		return nil
	}
	var out []string
	for _, c := range g.Calls {
		if strings.Contains(c, "-") {
			out = append(out, c)
		}
	}
	return out
}

func without(list []string, x string) []string {
	var out []string
	for _, s := range list {
		if s != x {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, x string) bool {
	for _, s := range list {
		if s == x {
			return true
		}
	}
	return false
}

func printCanonical(out io.Writer, v any) error {
	tree, err := goldenfile.ToTree(v)
	if err != nil {
		return err
	}
	sortLists(tree)
	line, err := goldenfile.CanonicalLine(tree)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", line)
	return err
}

// sortLists sorts the string lists of a kinds line.
func sortLists(tree any) {
	obj, ok := tree.(map[string]any)
	if !ok {
		return
	}
	for _, v := range obj {
		list, ok := v.([]any)
		if !ok {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return fmt.Sprint(list[i]) < fmt.Sprint(list[j]) })
	}
}

// cmdFilter copies the inputs of IN that a side's kinds line accepts into OUT.
func cmdFilter(args []string, out io.Writer) error {
	if err := needArgs(args, 3); err != nil {
		return err
	}
	var k kindsLine
	if err := readJSON(args[0], &k); err != nil {
		return err
	}
	names, err := goldenfile.InputFiles(args[1])
	if err != nil {
		return err
	}
	if err := mkdirAll(args[2]); err != nil {
		return err
	}
	n := 0
	for _, name := range names {
		raw, err := goldenfile.ReadInput(args[1], name)
		if err != nil {
			return err
		}
		if !acceptsRaw(k, raw) {
			continue
		}
		if err := copyFile(filepath.Join(args[1], name), filepath.Join(args[2], name)); err != nil {
			return err
		}
		n++
	}
	_, err = fmt.Fprintf(out, "%d of %d inputs accepted\n", n, len(names))
	return err
}

func acceptsRaw(k kindsLine, raw *goldenfile.RawInput) bool {
	if !contains(k.Kinds, raw.Kind) {
		return false
	}
	switch raw.Kind {
	case goldenfile.KindExchange:
		return true
	case goldenfile.KindCommand:
		return contains(k.Calls, raw.Command)
	}
	return contains(k.Calls, raw.Call)
}

func copyFile(from, to string) error {
	data, err := readFile(from)
	if err != nil {
		return err
	}
	return writeFile(to, data)
}

// cmdExportCases writes each case's input as <name>.json, so the cases are differential inputs
// and their reviews classify the differences.
func cmdExportCases(args []string, out io.Writer) error {
	if err := needArgs(args, 2); err != nil {
		return err
	}
	s, err := suite()
	if err != nil {
		return err
	}
	cases, err := s.LoadGroup(args[0])
	if err != nil {
		return err
	}
	if err := mkdirAll(args[1]); err != nil {
		return err
	}
	for _, c := range cases {
		name := strings.TrimPrefix(c.ID, args[0]+"/") + ".json"
		if err := writeCanonical(filepath.Join(args[1], name), c.Input); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "%d cases exported\n", len(cases))
	return err
}

func writeCanonical(path string, v any) error {
	tree, err := goldenfile.ToTree(v)
	if err != nil {
		return err
	}
	data, err := goldenfile.Canonical(tree)
	if err != nil {
		return err
	}
	return writeFile(path, data)
}

// cmdCorpus turns Go fuzz corpus files ("go test fuzz v1" with one string(...) or []byte(...)
// value) into text or bytes inputs of a parser (T-DIFF-5).
func cmdCorpus(args []string, out io.Writer) error {
	if err := needArgs(args, 5); err != nil {
		return err
	}
	group, call, kind, dir, dest := args[0], args[1], args[2], args[3], args[4]
	if kind != goldenfile.KindText && kind != goldenfile.KindBytes {
		return fmt.Errorf("kind must be text or bytes")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if err := mkdirAll(dest); err != nil {
		return err
	}
	for _, e := range entries {
		value, err := corpusValue(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		in := goldenfile.RawInput{Kind: kind, Call: call}
		if kind == goldenfile.KindText {
			in.Text = &value
		} else {
			h := hex.EncodeToString([]byte(value))
			in.Hex = &h
		}
		if err := writeCanonical(filepath.Join(dest, "corpus-"+e.Name()+".json"), in); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "group %s: %d corpus inputs\n", group, len(entries))
	return err
}

func corpusValue(path string) (string, error) {
	data, err := readFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || lines[0] != "go test fuzz v1" {
		return "", fmt.Errorf("%s: not a one-value Go fuzz corpus file", path)
	}
	v := lines[1]
	for _, prefix := range []string{"string(", "[]byte("} {
		if strings.HasPrefix(v, prefix) && strings.HasSuffix(v, ")") {
			return strconv.Unquote(v[len(prefix) : len(v)-1])
		}
	}
	return "", fmt.Errorf("%s: value is not string(...) or []byte(...)", path)
}

// cmdLines checks an adapter's output file against the inputs it was sent (exit 2 on a missing,
// extra, duplicate, foreign or non-canonical line).
func cmdLines(args []string, out io.Writer) error {
	if err := needArgs(args, 3); err != nil {
		return err
	}
	ids, err := goldenfile.InputFiles(args[1])
	if err != nil {
		return err
	}
	lines, err := goldenfile.ReadLines(args[2], args[0], ids)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "side %s: %d lines\n", args[0], len(lines))
	return err
}

func readJSON(path string, v any) error {
	data, err := readFile(path)
	if err != nil {
		return err
	}
	tree, err := goldenfile.ParseTree(data)
	if err != nil {
		return err
	}
	line, err := goldenfile.CanonicalLine(tree)
	if err != nil {
		return err
	}
	return jsonUnmarshal(line, v)
}
