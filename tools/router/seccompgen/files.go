package main

// The tool's only file access. Every path is a command-line argument of the gate or of the
// person running it (the internal/sandbox folder, trace logs, toolchain sources), or a fixed
// file name joined to such a folder; the tool runs on the PC only, with the caller's rights.

import (
	"os"
	"path/filepath"
)

func openFile(path string) (*os.File, error) {
	return os.Open(filepath.Clean(path)) // #nosec G304 G703 -- the tool's own argument, see the file comment
}

func readFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path)) // #nosec G304 G703 -- the tool's own argument, see the file comment
}

func writeFile(path string, data []byte) error {
	return os.WriteFile(filepath.Clean(path), data, 0o600) // #nosec G703 -- the tool's own argument, see the file comment
}
