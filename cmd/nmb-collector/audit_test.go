//go:build !router

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	tbclock "nmb/internal/testbed/clock"
)

// audit-rotate, check's audit findings, box-delete of log lines and their retention (brief S-13
// 7.1, 7.3, 9.4; T-COL-72, -73).

const tchain = "00112233445566778899aabbccddeeff"

func auditPost(t *testing.T, st *store.Store, note string, at int64) wire.Refusal {
	t.Helper()
	line, _ := wire.SealAudit([]byte(`{"seq":1,"ts":1,"action":"check","values":{"r":"` + note + `"},"prev":"` + wire.ZeroHash + `","hash":""}`))
	b, _ := json.Marshal(map[string]any{"protocol": 1, "box_uid": tuid, "share_diagnostics": true, "kind": "audit",
		"chain": tchain, "first_seq": 1, "lines": []string{string(line)}})
	l, ref := wire.ParseLogs(b)
	if ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	_, ref, err := st.Audit(store.Who{Token: "shop-1", MaxBoxes: 1, NowMs: at}, l)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestAuditRotateAndCheck(t *testing.T) {
	dir := seeded(t)
	at := testClock().Wall().UnixMilli()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	auditPost(t, st, "forged", at)
	if ref := auditPost(t, st, "ok", at); ref != wire.RefAuditConflict {
		t.Fatalf("%s", ref.Code())
	}
	_ = st.Close()
	_, out, _ := runCmd(t, dir, "check")
	if !strings.Contains(out, "audit conflict") || !strings.Contains(out, "audit-rotate "+tuid+" --yes") {
		t.Fatalf("check: %q", out)
	}
	if code, _, msg := runCmd(t, dir, "audit-rotate", tuid); code != exitRefused || !strings.Contains(msg, "--yes") {
		t.Fatalf("without --yes: %d %q", code, msg)
	}
	for _, a := range [][]string{{"audit-rotate", "nmb-/../x", "--yes"}, {"audit-rotate", "--yes"}} {
		if code, _, _ := runCmd(t, dir, a...); code != exitUsage {
			t.Errorf("%v: %d", a, code)
		}
	}
	if code, out, msg := runCmd(t, dir, "audit-rotate", tuid, "--yes"); code != exitOK || !strings.Contains(out, "1 audit streams closed") {
		t.Fatalf("%d %q %q", code, out, msg)
	}
	if _, out, _ = runCmd(t, dir, "check"); strings.Contains(out, "audit conflict") {
		t.Fatalf("the conflict is still listed after audit-rotate: %q", out)
	}
	st, _ = store.Open(dir)
	defer func() { _ = st.Close() }()
	if ref := auditPost(t, st, "ok", at); ref != wire.RefNone {
		t.Fatalf("after rotate: %s", ref.Code())
	}
}

func TestBoxDeleteRemovesLogLines(t *testing.T) {
	dir := seeded(t)
	logs, err := logstore.Open(dir, logstore.DefaultCaps())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := logs.Append(tuid, time.Now(), [][]byte{[]byte(`{}`)}, logstore.Quota{}); err != nil {
		t.Fatal(err)
	}
	_ = logs.Close()
	if code, _, msg := runCmd(t, dir, "box-delete", tuid, "--yes", "--no-vacuum"); code != exitOK {
		t.Fatalf("%d %s", code, msg)
	}
	if _, err := os.Stat(filepath.Join(dir, logstore.Folder, tuid)); !os.IsNotExist(err) {
		t.Fatal("the box's log lines were kept")
	}
}

func TestUpkeepPrunesLogs(t *testing.T) {
	dir := seeded(t)
	st, _ := store.Open(dir)
	defer func() { _ = st.Close() }()
	logs, _ := logstore.Open(dir, logstore.DefaultCaps())
	defer func() { _ = logs.Close() }()
	now := time.UnixMilli(nowMs)
	_, _ = logs.Append(tuid, now.AddDate(0, 0, -40), [][]byte{[]byte(`{}`)}, logstore.Quota{})
	var out bytes.Buffer
	lg, _ := svclog.Open(obslog.CompCollectorSrv(), svclog.Options{Out: &out})
	u := newUpkeep(st, tbclock.New(now, time.UTC), lg.Logger(), 0, 0)
	u.logs, u.logKeepDays = logs, defLogKeepDays
	u.pass()
	lg.Close()
	if !strings.Contains(out.String(), evLogsPruned) || !strings.Contains(out.String(), `"files":1`) {
		t.Fatalf("%s", out.String())
	}
}
