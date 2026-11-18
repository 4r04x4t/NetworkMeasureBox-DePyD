package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxEmbedRead bounds what is read of one embedded file.
const maxEmbedRead = 1 << 20

// embeds looks into the files a //go:embed directive of the file names: a path held there is a
// name the package carries in its binary.
func (s *fileScan) embeds(f *ast.File) error {
	for _, g := range f.Comments {
		for _, c := range g.List {
			rest, ok := strings.CutPrefix(c.Text, "//go:embed ")
			if !ok {
				continue
			}
			if err := s.embedPatterns(c.Pos(), rest); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *fileScan) embedPatterns(pos token.Pos, rest string) error {
	for _, pat := range strings.Fields(rest) {
		if u, err := strconv.Unquote(pat); err == nil {
			pat = u
		}
		pat = strings.TrimPrefix(pat, "all:")
		if !fs.ValidPath(pat) {
			continue // the go command refuses it too
		}
		matches, err := filepath.Glob(filepath.Join(s.dir, filepath.FromSlash(pat)))
		if err != nil {
			return fmt.Errorf("%s: go:embed %s: %w", s.rel, pat, err)
		}
		for _, m := range matches {
			if err := s.embedTree(pos, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// embedTree reads a matched file, or every file below a matched folder.
func (s *fileScan) embedTree(pos token.Pos, top string) error {
	return filepath.WalkDir(top, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		text, err := readBounded(p)
		if err != nil {
			return fmt.Errorf("%s: go:embed: %w", s.rel, err)
		}
		if t, ok := s.m.match(text); ok {
			s.hits = append(s.hits, hit{pos: pos, text: t.name, t: t, why: whyEmbed, direct: true})
		}
		return nil
	})
}

func readBounded(p string) (string, error) {
	f, err := os.Open(p) // #nosec G304 -- a file a go:embed directive of the scanned module names
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxEmbedRead))
	return string(b), err
}
