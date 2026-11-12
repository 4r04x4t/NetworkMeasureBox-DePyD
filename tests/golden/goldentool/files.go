package main

import (
	"io/fs"
	"os"
	"path/filepath"
)

// File access of the tool. Its paths are its own command-line arguments, given by
// tools/pyref.sh and tools/differential.sh: files of the repository's tests/golden/ and of its
// build/ folder. The tool runs as the developer, without privilege, never on the box; each path
// is cleaned here, and the commands check the contents of every file they read.

func readFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path)) // #nosec G304 G703 -- the tool's own argument, see the file comment
}

func writeFile(path string, data []byte) error {
	return os.WriteFile(filepath.Clean(path), data, 0o600) // #nosec G703 -- the tool's own argument, see the file comment
}

func mkdirAll(path string) error {
	return os.MkdirAll(filepath.Clean(path), 0o700) // #nosec G703 -- the tool's own argument, see the file comment
}

func openFile(path string) (*os.File, error) {
	return os.Open(filepath.Clean(path)) // #nosec G304 G703 -- the tool's own argument, see the file comment
}

func rename(from, to string) error {
	return os.Rename(filepath.Clean(from), filepath.Clean(to)) // #nosec G703 -- the tool's own arguments, see the file comment
}

func walkDir(root string, fn fs.WalkDirFunc) error {
	return filepath.WalkDir(filepath.Clean(root), fn) // #nosec G703 -- the tool's own argument, see the file comment
}
