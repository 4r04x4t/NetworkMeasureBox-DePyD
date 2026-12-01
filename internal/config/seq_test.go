package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// reasonOf is the reason detail of a refusal ("" when none).
func reasonOf(err error) string {
	var ve *ValidationError
	if errors.As(err, &ve) && len(ve.Issues) > 0 {
		r, _ := ve.Issues[0].Details["reason"].(string)
		return r
	}
	return ""
}

// TestPlantedVersionSeq: a planted version name with a huge seq neither wraps the sequence nor
// lets two saves share a name; a planted file is never overwritten (security review, F-04a
// 3.10.5).
func TestPlantedVersionSeq(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	planted := filepath.Join(b.verDir, "nmb.conf.18446744073709551615.20261130T100000Z.save")
	taken := filepath.Join(b.verDir, "nmb.conf.000002.20261130T100000Z.save")
	for f, text := range map[string]string{planted: "planted", taken: "taken"} {
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := b.open()
	for _, p := range []string{"8081", "8082", "8083"} {
		if _, err := update(s, "api", set("web.port", p)); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := s.Versions()
	want := []string{"nmb.conf.000002.20261130T100000Z.save", "nmb.conf.000003.20261130T100000Z.save",
		"nmb.conf.000004.20261130T100000Z.save", "nmb.conf.000005.20261130T100000Z.save"}
	if !slices.Equal(vs, want) {
		t.Fatalf("versions %v", vs)
	}
	for f, text := range map[string]string{planted: "planted", taken: "taken"} {
		data, _ := os.ReadFile(f) // #nosec G304 -- the test's own folder
		if string(data) != text {
			t.Fatalf("%s overwritten", f)
		}
	}
}
