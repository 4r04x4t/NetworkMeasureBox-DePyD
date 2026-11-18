package statefile

import (
	"testing"
)

// BenchmarkWriteAtomic: one atomic replacement of a 1 KiB state file on a persistent root
// (create, write, fchmod, fstat, fsync, rename, folder fsync). Figures for the notes, not a limit.
func BenchmarkWriteAtomic(b *testing.B) {
	f := newFixtureB(b)
	data := make([]byte, 1<<10)
	b.ReportAllocs()
	for b.Loop() {
		if err := f.WriteAtomic("box.json", data, fileRule()); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadJSON: one strict read of a small state file.
func BenchmarkReadJSON(b *testing.B) {
	f := newFixtureB(b)
	if err := f.WriteAtomic("box.json", []byte(`{"format":"nmb-x/1","until":1731340000.5}`), fileRule()); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var v cooldown
		if err := f.ReadJSON("box.json", fileRule(), &v); err != nil {
			b.Fatal(err)
		}
	}
}
