package schema

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/tools/speccheck/specjson"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeResolver knows the registries it is given; "broken" cannot be read.
type fakeResolver map[string][]string

func (f fakeResolver) Lookup(registry, value string) (bool, bool, error) {
	if registry == "broken" {
		return true, false, os.ErrNotExist
	}
	vals, ok := f[registry]
	return ok, slices.Contains(vals, value), nil
}

func decode(t testing.TB, text string) *specjson.Value {
	t.Helper()
	v, err := specjson.Decode([]byte(text), specjson.DefaultLimits())
	if err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return v
}

// realMetas reads the meta-schemas of the repository's spec/meta.
func realMetas(t testing.TB) map[string]*specjson.Value {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "spec", "meta", "*.schema.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no meta-schemas: %v", err)
	}
	docs := map[string]*specjson.Value{}
	for _, p := range paths {
		data, err := os.ReadFile(p) // #nosec G304 -- the repository's own spec files, read by a fixed relative path
		if err != nil {
			t.Fatal(err)
		}
		docs["spec/meta/"+filepath.Base(p)] = decode(t, string(data))
	}
	return docs
}

// setOf builds a set from the real meta-schemas plus the given documents (path → text).
func setOf(t *testing.T, extra map[string]string) *Set {
	t.Helper()
	docs := realMetas(t)
	for p, text := range extra {
		docs[p] = decode(t, text)
	}
	return NewSet(docs, fakeResolver{"route": {"auth.login", "status"}, "code:color": {"red"}}, 8)
}

func codes(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		if !slices.Contains(out, f.Code) {
			out = append(out, f.Code)
		}
	}
	sort.Strings(out)
	return out
}

func joined(fs []Finding) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString(f.Code + " " + f.File + f.Pointer + ": " + f.Msg + "\n")
	}
	return b.String()
}

// schemaDoc wraps a schema as a schema file of the tree.
func schemaDoc(body string) string {
	return `{"$schema": "meta/schema.schema.json", ` + strings.TrimPrefix(body, "{")
}
