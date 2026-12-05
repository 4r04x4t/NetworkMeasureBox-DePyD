//go:build !router

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	tbclock "nmb/internal/testbed/clock"
)

const (
	tuid  = "nmb-abcd-efgh-jkmn"
	nowMs = int64(1_800_000_000_000)
)

// seeded is a folder with two keys (one revoked) and one box of shop-1 with one upload.
func seeded(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"shop-1", "shop-2"} {
		if code, _, _ := runCmd(t, dir, "token-add", n); code != exitOK {
			t.Fatal("token-add")
		}
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	body := `{"box_uid": "` + tuid + `", "speedtests": [{"id": 1, "ts": 1799999000000, "engine": "rtr"}]}`
	in, ref := wire.ParseIngest([]byte(body), wire.Options{Limits: wire.IngestLimits(), NowMs: nowMs})
	if ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, ref, err := st.Ingest(store.Who{Token: "shop-1", MaxBoxes: 1, NowMs: nowMs}, in); err != nil || ref != wire.RefNone {
		t.Fatal(err)
	}
	return dir
}

func TestBoxDeleteNeedsYesAndValidID(t *testing.T) {
	dir := seeded(t)
	if code, _, msg := runCmd(t, dir, "box-delete", tuid); code != exitRefused || !strings.Contains(msg, "--yes") {
		t.Fatalf("without --yes: %d %q", code, msg)
	}
	for _, a := range [][]string{{"box-delete", "../x", "--yes"}, {"box-delete", "--yes"}, {"box-delete", tuid, "--row", "1", "--yes"}} {
		if code, _, _ := runCmd(t, dir, a...); code != exitUsage {
			t.Errorf("%v: %d, want usage", a, code)
		}
	}
	if code, out, msg := runCmd(t, dir, "box-delete", tuid, "--yes"); code != exitOK || !strings.Contains(out, "rows deleted") {
		t.Fatalf("delete: %d %q %q", code, out, msg)
	}
	if code, _, _ := runCmd(t, dir, "box-delete", "--row", "1", "--yes"); code != exitRefused {
		t.Fatalf("row of a deleted box: %d", code)
	}
}

func TestBoxRebindOnlyToCurrentKey(t *testing.T) {
	dir := seeded(t)
	if code, _, _ := runCmd(t, dir, "token-revoke", "shop-2"); code != exitOK {
		t.Fatal("revoke")
	}
	if code, _, _ := runCmd(t, dir, "box-rebind", tuid, "shop-2", "--yes"); code != exitRefused {
		t.Fatalf("to a revoked key: %d", code)
	}
	if code, _, _ := runCmd(t, dir, "box-rebind", tuid, "nobody", "--yes"); code != exitRefused {
		t.Fatalf("to an unknown key: %d", code)
	}
	if code, _, _ := runCmd(t, dir, "token-add", "shop-3"); code != exitOK {
		t.Fatal("token-add")
	}
	if code, _, msg := runCmd(t, dir, "box-rebind", tuid, "shop-3", "--yes"); code != exitOK {
		t.Fatalf("to a current key: %d %s", code, msg)
	}
}

func TestUploadRemoveDryRunAndRefusals(t *testing.T) {
	dir := seeded(t)
	for _, a := range [][]string{{"upload-remove", tuid}, {"upload-remove", tuid, "--upload", "x", "--yes"},
		{"upload-remove", tuid, "--upload", "0", "--yes"}, {"upload-remove", "bad id", "--upload", "1", "--yes"}} {
		if code, _, _ := runCmd(t, dir, a...); code != exitUsage {
			t.Errorf("%v: %d, want usage", a, code)
		}
	}
	if code, out, _ := runCmd(t, dir, "upload-remove", tuid, "--upload", "1", "--dry-run"); code != exitOK ||
		!strings.Contains(out, "would remove 1 speed tests") {
		t.Fatalf("dry run: %d %q", code, out)
	}
	if code, out, _ := runCmd(t, dir, "upload-remove", tuid, "--upload", "1", "--yes"); code != exitOK || !strings.Contains(out, "removed 1") {
		t.Fatalf("remove: %d %q", code, out)
	}
	if code, _, _ := runCmd(t, dir, "upload-remove", tuid, "--upload", "999", "--yes"); code != exitRefused {
		t.Fatalf("an upload of no box: %d", code)
	}
}

func TestBackupAndCheck(t *testing.T) {
	dir := seeded(t)
	dst := filepath.Join(t.TempDir(), "c.db")
	if code, _, msg := runCmd(t, dir, "backup", dst); code != exitOK {
		t.Fatalf("backup: %d %s", code, msg)
	}
	if code, _, _ := runCmd(t, dir, "backup", dst); code != exitRefused {
		t.Fatal("backup over an existing file")
	}
	if code, _, _ := runCmd(t, dir, "token-revoke", "shop-1"); code != exitOK {
		t.Fatal("revoke")
	}
	code, out, _ := runCmd(t, dir, "check")
	for _, want := range []string{"no admin password", "box-rebind " + tuid} {
		if !strings.Contains(out, want) {
			t.Errorf("check misses %q in %q", want, out)
		}
	}
	if code != exitRefused {
		t.Fatalf("check with findings: %d", code)
	}
	if fs := boxFindings(settings.Empty(), []store.BoxEntry{{UID: tuid, LastSeen: 1}}, 2); len(fs) != 2 ||
		!strings.Contains(fs[1], "24 hours") {
		t.Fatalf("quiet box not found: %v", fs)
	}
}

func TestUpkeepQuietOnceAndPrune(t *testing.T) {
	dir := seeded(t)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var logs bytes.Buffer
	lg, err := svclog.Open(obslog.CompCollectorSrv(), svclog.Options{Out: &logs})
	if err != nil {
		t.Fatal(err)
	}
	clk := tbclock.New(time.UnixMilli(nowMs).Add(48*time.Hour), time.UTC)
	u := newUpkeep(st, clk, lg.Logger(), 1, 24)
	u.pass()
	u.pass()
	lg.Close()
	if n := strings.Count(logs.String(), evQuiet); n != 1 {
		t.Fatalf("quiet warning %d times, want once: %s", n, logs.String())
	}
	if !strings.Contains(logs.String(), evPruned) || !strings.Contains(logs.String(), tuid) {
		t.Fatalf("no prune line or box id: %s", logs.String())
	}
	if _, ok, _ := st.Box(tuid); !ok {
		t.Fatal("the box row itself was pruned")
	}
	if _, err := settings.Load(dir); err != nil {
		t.Fatal(err)
	}
}

// upload-remove by --since/--until and --from-address; the two kinds of choice never together.
func TestUploadRemoveBySelection(t *testing.T) {
	dir := seeded(t)
	for _, a := range [][]string{{"--upload", "1", "--since", "1799999999"}, {"--from-address", "not-an-ip"},
		{"--since", "yesterday"}, {"--until", "1800000001"}, {"--since", "1800000002", "--until", "1800000001"},
		{"--from-address", "fe80::1%eth0"}} {
		if code, _, _ := runCmd(t, dir, append([]string{"upload-remove", tuid, "--yes"}, a...)...); code != exitUsage {
			t.Errorf("%v: %d, want usage", a, code)
		}
	}
	if code, _, _ := runCmd(t, dir, "upload-remove", tuid, "--from-address", "192.0.2.9", "--since", "1799999999",
		"--until", "1800000001", "--yes"); code != exitRefused {
		t.Fatalf("an address that sent nothing: %d", code)
	}
	if code, out, _ := runCmd(t, dir, "upload-remove", tuid, "--since", "2027-01-15T07:59:59Z", "--until", "1800000001",
		"--dry-run"); code != exitOK || !strings.Contains(out, "uploads [1]: would remove 1 speed tests") {
		t.Fatalf("dry run: %d %q", code, out)
	}
	if code, out, _ := runCmd(t, dir, "upload-remove", tuid, "--since", "1799999999", "--until", "1800000001", "--yes"); code != exitOK ||
		!strings.Contains(out, "removed 1") {
		t.Fatalf("remove: %d %q", code, out)
	}
}

// row-swap: the kind and id are checked before the database is opened; --yes is needed; a
// stored row without a conflict is refused.
func TestRowSwapRefusals(t *testing.T) {
	dir := seeded(t)
	for _, a := range [][]string{{"row-swap", tuid, "ping_hour", "1", "--yes"}, {"row-swap", tuid, "speedtest", "x", "--yes"},
		{"row-swap", tuid, "speedtest", "-1", "--yes"}, {"row-swap", "bad id", "event", "1", "--yes"}, {"row-swap", tuid, "event"}} {
		if code, _, _ := runCmd(t, dir, a...); code != exitUsage {
			t.Errorf("%v: %d, want usage", a, code)
		}
	}
	if code, _, _ := runCmd(t, dir, "row-swap", tuid, "speedtest", "1"); code != exitRefused {
		t.Fatalf("without --yes: %d", code)
	}
	if code, _, msg := runCmd(t, dir, "row-swap", tuid, "speedtest", "1", "--yes"); code != exitRefused || !strings.Contains(msg, "no conflicting row") {
		t.Fatalf("no conflict: %d %q", code, msg)
	}
}
