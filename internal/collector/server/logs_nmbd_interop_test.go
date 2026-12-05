//go:build !router

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/collector/client"
	"nmb/internal/obs/auditlog"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/remotewire"
)

// Package AUDIT-2: nmbd's wiring (remotewire under rule R-LOG, the audit chain of auditlog and
// maintenance mode) against this server over verified TLS. Maintenance mode starts only after
// the collector acknowledged the check record, and the stored stream is the box's chain id with
// the very records the box wrote.

type nmbdSide struct {
	wire  *remotewire.Wire
	chain *auditlog.Log
	mode  *auditlog.Mode
	sinks []obslog.RemoteSink
}

func newNmbdSide(t *testing.T, f *fixture, endpoint string, post client.Poster, logging map[string]string, share bool) *nmbdSide {
	t.Helper()
	n := &nmbdSide{}
	set := client.Settings{Enabled: true, URL: endpoint, Token: key1, ShareDiagnostics: share, IntervalMin: 60}
	l, err := auditlog.Open(filepath.Join(t.TempDir(), "audit"), auditlog.Deps{Clock: f.clk,
		Remote: func() auditlog.Remote { return n.wire.Remote() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	n.chain = l
	n.wire = remotewire.New(remotewire.Deps{Clock: f.clk, Logging: func() map[string]string { return logging },
		Collector: func() (client.Settings, error) { return set, nil }, BoxUID: func() string { return uid }, Post: post,
		Chain: l.Chain, Apply: func(s obslog.RemoteSink) { n.sinks = append(n.sinks, s) }})
	t.Cleanup(n.wire.Close)
	n.wire.Refresh()
	n.mode = auditlog.NewMode(l, n.wire.Confirmer)
	return n
}

func refusal(err error) string {
	var r *auditlog.Refused
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func TestInteropNmbdMaintenanceMode(t *testing.T) {
	f := newFixture(t)
	withLogs(t, f)
	addr, pool := liveTLS(t, f)
	post := client.NewHTTPS(pool, "test")
	n := newNmbdSide(t, f, "https://"+addr, post, map[string]string{"remote_target": "collector", "remote_level": "warning"}, true)
	if len(n.sinks) != 1 || n.sinks[0] == nil || n.sinks[0].MinLevel() != obslog.LevelWarn {
		t.Fatalf("sink not handed to the log core with remote_level: %v", n.sinks)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := n.mode.Start(ctx, "owner", auditlog.KindPerson, nil); err != nil || !n.mode.On() {
		t.Fatalf("maintenance mode not started: %v", err)
	}
	if err := n.mode.Stop("owner", auditlog.KindPerson, auditlog.ReasonOwner); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		ch, err := f.store.AuditChains(uid)
		if err == nil && len(ch) == 1 && ch[0].Chain == n.chain.Chain() && ch[0].LastSeq == n.chain.LastSeq() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored chains %+v, box chain %s at %d", ch, n.chain.Chain(), n.chain.LastSeq())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n.wire.State() != remotewire.StateOK {
		t.Fatalf("page state %q", n.wire.State())
	}
}

// R-LOG: without share_diagnostics (or with another target) no sink is built and the mode is
// refused with maint_no_remote_target.
func TestInteropNmbdRuleRLog(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		logging map[string]string
		share   bool
	}{{map[string]string{"remote_target": "collector"}, false}, {map[string]string{"remote_target": ""}, true}} {
		n := newNmbdSide(t, f, "https://127.0.0.1:1", client.NewHTTPS(nil, "test"), c.logging, c.share)
		if n.wire.State() != remotewire.StateOff || refusal(n.mode.Start(context.Background(), "owner", auditlog.KindPerson, nil)) != auditlog.CodeNoRemoteTarget {
			t.Fatalf("%+v: sink built or mode not refused", c)
		}
	}
}

// A Python collector (404): collector_no_logs on the page, and the mode refuses with
// maint_remote_unreachable because nothing acknowledged the check record.
func TestInteropNmbdPythonCollector(t *testing.T) {
	f := newFixture(t)
	py := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(py.Close)
	pool := py.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	n := newNmbdSide(t, f, py.URL, client.NewHTTPS(pool, "test"), map[string]string{"remote_target": "collector"}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if c := refusal(n.mode.Start(ctx, "owner", auditlog.KindPerson, nil)); c != auditlog.CodeRemoteUnreachable || n.mode.On() {
		t.Fatalf("refusal %q", c)
	}
	if n.wire.State() != "collector_no_logs" {
		t.Fatalf("page state %q", n.wire.State())
	}
}
