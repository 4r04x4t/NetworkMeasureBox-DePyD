package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The shared files the server's tests hold their answers against (package RT-WEB-1 round 2,
// finding f): copied into internal/web/lite/testdata, where the tests embed them, so that a test
// binary reads no file outside its package and runs from any folder (qemu-mips-static included).
// The copies are part of the build: -check fails on a copy that differs from web/.
var mirrored = []string{"test/data/record-status.json", "test/data/topics.json", "i18n/en.json"}

// mirrorName is a mirrored file's name in the test data folder (its path with "/" as "_").
func mirrorName(rel string) string {
	return filepath.Base(filepath.Dir(rel)) + "_" + filepath.Base(rel)
}

// mirror writes (check false) or compares (check true) the copies; the result is run's exit code.
// An empty dir mirrors nothing (the general build's UI has no server test that holds copies).
func mirror(web, dir string, check bool, stderr io.Writer) int {
	if dir == "" {
		return 0
	}
	for _, rel := range mirrored {
		want, err := os.ReadFile(filepath.Join(web, filepath.FromSlash(rel))) // #nosec G304 -- the shared sources
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "webbuild: %v\n", err)
			return 2
		}
		dst := filepath.Join(dir, mirrorName(rel))
		if check {
			have, err := os.ReadFile(dst) // #nosec G304 -- the tool's own output folder
			if err != nil || !bytes.Equal(have, want) {
				_, _ = fmt.Fprintf(stderr, "webbuild: %s is stale (%s): run go run ./tools/webbuild\n", dst, rel)
				return 1
			}
			continue
		}
		if err := writeInside(dir, mirrorName(rel), want); err != nil {
			_, _ = fmt.Fprintf(stderr, "webbuild: %v\n", err)
			return 2
		}
	}
	return 0
}

// writeInside writes the file name in the folder dir through an os.Root on it, so the write
// cannot leave dir (no "..", no symbolic link out of it).
func writeInside(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.WriteFile(name, data, 0o644) // #nosec G306 -- a source file of the module
}
