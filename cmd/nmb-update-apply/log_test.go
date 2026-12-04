//go:build !router

package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"nmb/internal/update"
	fake "nmb/internal/testbed/clock"
)

// TestLogRing (SMALLGAPS a): the helper's lines reach the journal and the ring file nmbd reads;
// a secret in a line is masked in the ring.
func TestLogRing(t *testing.T) {
	dir := t.TempDir()
	var journal bytes.Buffer
	w, closeLog := openLogIn(fake.New(time.Unix(1700000000, 0), nil), dir, &journal)
	_, _ = fmt.Fprintf(w, "nmb-update: update %s: %s\n", "failed", "signature with key AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	closeLog()
	if !strings.Contains(journal.String(), "update failed") {
		t.Fatalf("journal %q", journal.String())
	}
	pg, ok := update.TailLog(dir, "info", "update failed", 0)
	if !ok || len(pg.Records) != 1 {
		t.Fatalf("ring %v %+v", ok, pg)
	}
	if strings.Contains(string(pg.Records[0]), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=") {
		t.Fatalf("key in the ring: %s", pg.Records[0])
	}
}
