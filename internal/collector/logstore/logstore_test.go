//go:build !router

package logstore

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/wire"
)

// T-COL-74 (brief S-13 7.3): one file per box and UTC day, caps that delete the oldest day
// first and refuse at today's cap, retention, and box ids that never become a path.

const (
	boxA = "nmb-aaaa-bbbb-cccc"
	boxB = "nmb-dddd-eeee-ffff"
)

func day(d int) time.Time { return time.Date(2026, 12, d, 23, 30, 0, 0, time.UTC) }

func openStore(t *testing.T, caps Caps) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, caps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func line(n int) []byte { return []byte(`{"m":"` + strings.Repeat("x", n-9) + `"}`) } // n bytes

func appendOK(t *testing.T, s *Store, uid string, at time.Time, lines ...[]byte) wire.Refusal {
	t.Helper()
	ref, err := s.Append(uid, at, lines, Quota{})
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestAppendFilesAndModes(t *testing.T) {
	s, dir := openStore(t, DefaultCaps())
	appendOK(t, s, boxA, day(5), []byte(`{"a":1}`), []byte(`{"b":2}`))
	appendOK(t, s, boxA, day(5), []byte(`{"c":3}`))
	got, err := os.ReadFile(filepath.Join(dir, Folder, boxA, "20261205.jsonl")) // #nosec G304 -- a file the test made in its own temporary folder
	if err != nil || string(got) != "{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n" {
		t.Fatalf("%q %v", got, err)
	}
	fi, _ := os.Stat(filepath.Join(dir, Folder, boxA, "20261205.jsonl"))
	di, _ := os.Stat(filepath.Join(dir, Folder, boxA))
	if fi.Mode().Perm() != fileMode || di.Mode().Perm() != dirMode {
		t.Errorf("modes %v %v", fi.Mode(), di.Mode())
	}
	lines, err := s.Read(boxA, Filter{}, 2)
	if err != nil || len(lines) != 2 || lines[0].Text != `{"c":3}` || lines[0].Day != "20261205" {
		t.Fatalf("newest first: %+v %v", lines, err)
	}
}

func TestCapsRotateOldestThenRefuse(t *testing.T) {
	s, dir := openStore(t, Caps{PerDay: 300, PerBox: 500, Total: 10_000})
	if ref := appendOK(t, s, boxA, day(1), line(199)); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	appendOK(t, s, boxA, day(2), line(199))
	// day 3: the box would pass 500, so day 1 goes
	if ref := appendOK(t, s, boxA, day(3), line(199)); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, err := os.Stat(filepath.Join(dir, Folder, boxA, "20261201.jsonl")); !os.IsNotExist(err) {
		t.Error("the oldest day was not deleted first")
	}
	if ref := appendOK(t, s, boxA, day(3), line(199)); ref != wire.RefStorageBox {
		t.Errorf("today's file at its cap: %s", ref.Code())
	}
}

func TestGlobalAndTokenCaps(t *testing.T) {
	s, dir := openStore(t, Caps{PerDay: 1000, PerBox: 1000, Total: 600})
	appendOK(t, s, boxB, day(1), line(299))
	appendOK(t, s, boxB, day(2), line(199))
	if ref := appendOK(t, s, boxA, day(3), line(199)); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, err := os.Stat(filepath.Join(dir, Folder, boxB, "20261201.jsonl")); !os.IsNotExist(err) {
		t.Error("the largest box's oldest day was not deleted")
	}
	ref, err := s.Append(boxA, day(3), [][]byte{line(299)}, Quota{Boxes: []string{boxA}, Cap: 400})
	if err != nil || ref != wire.RefStorageToken {
		t.Errorf("token cap: %s %v", ref.Code(), err)
	}
	if ref := appendOK(t, s, boxA, day(3), line(499)); ref != wire.RefLogsFull {
		t.Errorf("all boxes at the cap with only today's files: %s", ref.Code())
	}
}

func TestPruneAndDeleteBox(t *testing.T) {
	s, dir := openStore(t, DefaultCaps())
	appendOK(t, s, boxA, day(1), line(20))
	appendOK(t, s, boxA, day(4), line(20))
	n, err := s.Prune(day(5), 2)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d %v", n, err)
	}
	if err := s.DeleteBox(boxA); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, Folder, boxA)); !os.IsNotExist(err) {
		t.Error("box folder kept")
	}
}

// T-COL-75: a hostile id never reaches a path; a link planted in the folder is not followed.
func TestHostileNames(t *testing.T) {
	s, dir := openStore(t, DefaultCaps())
	for _, uid := range []string{"nmb-/../../x", "../etc", "nmb-aaaa/../../b", ""} {
		if _, err := s.Append(uid, day(1), [][]byte{[]byte("{}")}, Quota{}); err != ErrBoxID {
			t.Errorf("%q: %v", uid, err)
		}
		if err := s.DeleteBox(uid); err != ErrBoxID {
			t.Errorf("delete %q: %v", uid, err)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, Folder, boxB)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(boxB, day(1), [][]byte{[]byte("{}")}, Quota{}); err == nil {
		t.Error("wrote through a link")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Error("a file was made outside the logs folder")
	}
}

func TestReadFilter(t *testing.T) {
	s, _ := openStore(t, DefaultCaps())
	appendOK(t, s, boxA, day(1), []byte(`{"level":"warn","comp":"web","m":1}`), []byte(`{"level":"info","comp":"web"}`))
	got, err := s.Read(boxA, Filter{Level: "warn"}, 10)
	if err != nil || len(got) != 1 || !bytes.Contains([]byte(got[0].Text), []byte(`"m":1`)) || got[0].Comp != "web" {
		t.Fatalf("%+v %v", got, err)
	}
}

// Package AUDIT-2: the folder is listed once, at Open; uploads and prunes move the per-box
// counters and never list every day file again; a new Open rebuilds them from the files.
func TestIndexListedOnceAndRebuilt(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Caps{PerDay: 1 << 20, PerBox: 300, Total: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	line := [][]byte{[]byte(strings.Repeat("x", 99))}
	for i := range 5 {
		if ref, err := s.Append(boxA, day.AddDate(0, 0, i), line, Quota{}); ref != wire.RefNone || err != nil {
			t.Fatal(ref.Code(), err)
		}
	}
	if s.scans != 1 {
		t.Fatalf("listed %d times", s.scans)
	}
	if got := s.idx.boxes[boxA]; got != 300 {
		t.Fatalf("box counter %d, want 300 (the cap kept the 3 newest days)", got)
	}
	_ = s.Close()
	s2, err := Open(dir, DefaultCaps())
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.idx.boxes[boxA]; got != 300 || len(s2.idx.files[boxA]) != 3 {
		t.Fatalf("rebuilt counter %d over %d files", got, len(s2.idx.files[boxA]))
	}
}
