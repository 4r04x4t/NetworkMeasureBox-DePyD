// Command gen writes internal/config/schema/spec_gen.go from spec/config/keys.json, rules.json
// and codes.json (F04a-R24). Run it from the repository root:
//
//	go run ./internal/config/schema/gen
//
// It reads only the three files and writes only the output file; the gate's drift test runs the
// same generator and compares.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nmb/internal/config/schema/internal/keysgen"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("spec", filepath.Join("spec", "config"), "folder of keys.json, rules.json and codes.json")
	out := fs.String("out", filepath.Join("internal", "config", "schema", "spec_gen.go"), "file to write")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	src, err := generate(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "gen: %v\n", err)
		return 1
	}
	if err := os.WriteFile(*out, src, 0o644); err != nil { // #nosec G306 -- a Go source file of the tree, world-readable like every other
		fmt.Fprintf(stderr, "gen: %v\n", err)
		return 1
	}
	return 0
}

// generate reads the three files of dir and returns the generated source.
func generate(dir string) ([]byte, error) {
	var data [3][]byte
	for i, name := range []string{"keys.json", "rules.json", "codes.json"} {
		b, err := readBounded(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		data[i] = b
	}
	spec, err := keysgen.Parse(data[0], data[1], data[2])
	if err != nil {
		return nil, err
	}
	return keysgen.Generate(spec)
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- a spec file named by the developer running the tool
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, keysgen.MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(b) > keysgen.MaxFileBytes {
		return nil, fmt.Errorf("%s: more than %d bytes", path, keysgen.MaxFileBytes)
	}
	return b, nil
}
