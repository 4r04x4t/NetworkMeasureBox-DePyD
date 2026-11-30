package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"sort"
	"testing"

	"nmb/internal/config/schema"
)

// TestLoadNonUTF8Line: a line that is not UTF-8 is dropped with the code encoding; the other lines
// are read (load/reader-codes; a JSON vector cannot carry such bytes, so this case is a Go test,
// declared in docs/briefs/C-01-impl-scope.md).
func TestLoadNonUTF8Line(t *testing.T) {
	l := load(schema.Load(), []byte("[web]\nport = 8081\nhost = \xff\xfe\n"), OriginNative)
	if l.values["web.port"] != "8081" || !hasIssue(l.issues, "web", "encoding", 3, "") {
		t.Fatalf("values %v issues %+v", l.values, l.issues)
	}
}

// TestArchDigest: the load/ results and the save/ outputs of every vector give one SHA-256 that is
// the same on amd64, arm64 and armv7 (spec/vectors/config/arch, REQ-RM-1018). The test binary of
// each target runs it (qemu-user for arm64 and armv7, tools/build-matrix.sh).
func TestArchDigest(t *testing.T) {
	var want struct {
		SHA256 string `json:"sha256"`
	}
	vs := storeVectors(t, "arch")
	decodeTo(t, vs[0].Expect.Output, &want)
	if got := archDigest(t); got != want.SHA256 {
		t.Fatalf("digest %s, want %s", got, want.SHA256)
	}
}

// archDigest hashes, in a fixed order, every load vector's values and issues and every save
// vector's resulting file text and error code.
func archDigest(t *testing.T) string {
	t.Helper()
	h := sha256.New()
	tab := schema.Load()
	loads := loadVectors(t, "load")
	sort.Slice(loads, func(i, j int) bool { return loads[i].ID < loads[j].ID })
	for _, v := range loads {
		origin := OriginNative
		if v.Input.Origin == "python" {
			origin = OriginPython
		}
		l := load(tab, []byte(v.Input.File), origin)
		l.loadRules(tab)
		writeLoad(h, v.ID, l)
	}
	saves := storeVectors(t, "save")
	sort.Slice(saves, func(i, j int) bool { return saves[i].ID < saves[j].ID })
	for _, v := range saves {
		var in saveIn
		decodeTo(t, v.Input, &in)
		if in.Fail != "" || in.Groups != "" || in.Bridge != nil {
			continue // fault injection and bridge facts: not a pure function of the vector
		}
		b := newBed(t)
		b.write(in.File)
		s := b.open()
		_, err := s.Writer(in.Channel).Update(t.Context(), toChanges(in.Changes))
		_, _ = fmt.Fprintf(h, "save %s %q %q\n", v.ID, codeOf(err), b.read())
		_ = s.Close()
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeLoad(w io.Writer, id string, l *loaded) {
	keys := make([]string, 0, len(l.values))
	for k := range l.values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	_, _ = fmt.Fprintf(w, "load %s\n", id)
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "%s=%q\n", k, l.values[k])
	}
	for _, is := range l.issues {
		_, _ = fmt.Fprintf(w, "issue %q %s %d %s\n", is.Key, is.Code, is.Line, is.Severity)
	}
}
