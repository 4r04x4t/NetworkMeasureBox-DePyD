package config

import (
	"runtime"

	"context"
	"nmb/internal/testbed/tier"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestStoreVectorsStatus runs op status: what the status shows of a loaded file.
func TestStoreVectorsStatus(t *testing.T) {
	for _, v := range storeVectors(t, "status") {
		var in struct {
			File string `json:"file"`
		}
		var out struct {
			IssueKeys []string `json:"issue_keys"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		st := b.open().Status()
		keys := make([]string, 0, len(st.Issues))
		for _, is := range st.Issues {
			keys = append(keys, is.Key)
		}
		if missing := slices.DeleteFunc(slices.Clone(out.IssueKeys), func(k string) bool { return slices.Contains(keys, k) }); len(missing) > 0 {
			t.Errorf("%s: issue keys %v lack %v", v.ID, keys, missing)
		}
	}
}

// TestStoreVectorsRestore runs op restore: a whole restore, then the boot-copy request and mode.
func TestStoreVectorsRestore(t *testing.T) {
	for _, v := range storeVectors(t, "restore") {
		var in struct {
			File  string `json:"file"`
			Whole string `json:"whole"`
		}
		var out struct {
			fileOut
			SyncRequested bool   `json:"sync_requested"`
			Mode          string `json:"mode"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		opts := b.options()
		opts.BootCopySync = func(context.Context) error { return nil }
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := s.BeginRestore("owner")
		if _, err := s.ImportWhole(t.Context(), []byte(in.Whole), id); err != nil {
			t.Fatalf("%s: %v", v.ID, err)
		}
		out.check(t, v.ID, b, s)
		if (s.Status().BootCopy == "pending") != out.SyncRequested {
			t.Errorf("%s: boot copy %s", v.ID, s.Status().BootCopy)
		}
		if fi, err := os.Stat(b.file()); err != nil || strconv.FormatUint(uint64(fi.Mode().Perm()), 8) != strings.TrimPrefix(out.Mode, "0") {
			t.Errorf("%s: mode %v %v", v.ID, fi.Mode(), err)
		}
		_ = s.Close()
	}
}

// TestStoreVectorsSwitches runs op switches: forward (a start without a Python reader) and back
// (config.bridge_handover), each its own migration save.
func TestStoreVectorsSwitches(t *testing.T) {
	for _, v := range storeVectors(t, "switches") {
		var in struct {
			File        string   `json:"file"`
			VersionText string   `json:"version_text"`
			Steps       []string `json:"steps"`
		}
		var out struct {
			Files             []string `json:"files"`
			MigrationVersions int      `json:"migration_versions"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		var s *Store
		for i, step := range in.Steps {
			s = switchStep(t, b, in.VersionText, step)
			if got := b.read(); got != out.Files[i] {
				t.Errorf("%s: after %s: %q, want %q", v.ID, step, got, out.Files[i])
			}
			if i < len(in.Steps)-1 {
				_ = s.Close()
			}
		}
		vs, _ := s.Versions()
		n := len(slices.DeleteFunc(slices.Clone(vs), func(name string) bool { return !strings.HasSuffix(name, ".migration") }))
		if n != out.MigrationVersions {
			t.Errorf("%s: migration versions %v", v.ID, vs)
		}
		_ = s.Close()
	}
}

// TestStoreVectorsVersions runs op versions: saves on a clock that may be set back, then Reset.
func TestStoreVectorsVersions(t *testing.T) {
	for _, v := range storeVectors(t, "versions") {
		var in struct {
			File  string        `json:"file"`
			Steps []versionStep `json:"steps"`
		}
		var out struct {
			Names        []string `json:"names"`
			ResetRemoves bool     `json:"reset_removes"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		s := b.open()
		names := versionSteps(t, b, s, in.Steps)
		if !slices.Equal(names, out.Names) {
			t.Errorf("%s: names %v, want %v", v.ID, names, out.Names)
		}
		if vs, _ := s.Versions(); out.ResetRemoves && len(vs) != 0 {
			t.Errorf("%s: versions after Reset %v", v.ID, vs)
		}
	}
}

// switchStep opens the store at the start-up step (forward runs there) and, for "back", asks
// config.bridge_handover.
func switchStep(t *testing.T, b *bed, version, step string) *Store {
	t.Helper()
	opts := b.options()
	opts.Version, opts.Startup = version, true
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if step == "back" {
		if _, err := s.BridgeHandover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// versionStep is one step of op versions.
type versionStep struct {
	Value      string `json:"value"`
	ClockBackS int    `json:"clock_back_s"`
	Reset      bool   `json:"reset"`
}

// versionSteps saves, sets the wall clock back and resets as the steps say; it returns the kept
// version names seen before the Reset.
func versionSteps(t *testing.T, b *bed, s *Store, steps []versionStep) []string {
	t.Helper()
	var names []string
	for _, st := range steps {
		if st.ClockBackS > 0 {
			b.clock.StepWall(-time.Duration(st.ClockBackS) * time.Second)
		}
		if st.Reset {
			names, _ = s.Versions()
			if _, err := s.Reset(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := update(s, "api", set("web.port", st.Value)); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

// TestStoreVectorsSync runs op sync: a save, then boot-copy-sync answers that the copy was edited.
func TestStoreVectorsSync(t *testing.T) {
	for _, v := range storeVectors(t, "sync") {
		var in struct {
			File    string      `json:"file"`
			Changes []vecChange `json:"changes"`
			Sync    string      `json:"sync"`
		}
		var out struct {
			BootCopy string `json:"boot_copy"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newPendBed(t)
		b.write(in.File)
		opts := b.options()
		answered := make(chan struct{}, 1)
		opts.BootCopySync = func(context.Context) error {
			answered <- struct{}{}
			if in.Sync == "edited" {
				return ErrBootCopyEdited
			}
			return nil
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Writer("api").Update(t.Context(), toChanges(in.Changes)); err != nil {
			t.Fatal(err)
		}
		b.clock.Advance(BootCopyDebounce)
		waitSignal(t, answered, "boot-copy-sync")
		waitStatus(t, s, out.BootCopy)
		_ = s.Close()
	}
}

// waitStatus waits until the status boot_copy is want (the sync answer arrives on the fake
// clock's goroutine).
func waitStatus(t *testing.T, s *Store, want string) {
	t.Helper()
	hung := tier.RealDeadline(t, waitLimit)
	for s.Status().BootCopy != want {
		select {
		case <-hung.Done():
			t.Fatalf("boot_copy %s, want %s", s.Status().BootCopy, want)
		default:
			runtime.Gosched()
		}
	}
}
