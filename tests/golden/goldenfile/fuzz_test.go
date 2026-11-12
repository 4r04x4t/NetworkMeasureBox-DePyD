package goldenfile

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzLoadCase: the case loader never panics on arbitrary bytes, and whatever it accepts encodes
// back to the same bytes (brief section 8).
func FuzzLoadCase(f *testing.F) {
	if data, err := readTestFile("testdata/brief-example.json"); err == nil {
		f.Add(data)
	}
	f.Add([]byte(`{"id": "g/x", "input": {"kind": "exchange", "frames": []}}`))
	f.Add([]byte(`[1, 2.5e3, "\u0000", {"a": null}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := ParseCase(data)
		if err != nil {
			return
		}
		again, err := EncodeCase(c)
		if err != nil || string(again) != string(data) {
			t.Fatalf("accepted case does not encode back: %v", err)
		}
	})
}

// FuzzParseLine: a protocol line parser never panics, and an accepted line is canonical.
func FuzzParseLine(f *testing.F) {
	f.Add([]byte(`{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"utf-8","output":"A"},"side":"c"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		l, err := ParseLine(data)
		if err != nil {
			return
		}
		again, err := EncodeLine(l)
		if err != nil || string(again) != string(data) {
			t.Fatalf("accepted line does not encode back: %v", err)
		}
	})
}

// readTestFile reads a file of testdata/ or of a test's temporary folder.
func readTestFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path))
}
