package bottest

import (
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Equal fails the test when got is not want (compared deeply; the types must be the same).
func Equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// Sources reads the Go files below the folder root: their paths below root (with slashes) and
// their text. The tests that hold a rule over the bot's sources use it.
func Sources(root string) (map[string]string, error) {
	fsys := os.DirFS(root)
	out := map[string]string{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out[p] = string(b)
		return nil
	})
	return out, err
}

// ProductSources is Sources without the test files and without this package.
func ProductSources(root string) (map[string]string, error) {
	all, err := Sources(root)
	if err != nil {
		return nil, err
	}
	for p := range all {
		if strings.HasSuffix(p, "_test.go") || strings.HasPrefix(p, "bottest/") || strings.Contains(p, "/bottest/") {
			delete(all, p)
		}
	}
	return all, nil
}
