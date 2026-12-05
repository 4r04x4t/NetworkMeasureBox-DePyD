//go:build !router

package svc

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"nmb/internal/clock"
	"nmb/internal/ovpn"
	"nmb/platform/linux/rtnl"
)

// TestHarnessTunnel runs only from tools/ovpn-harness.sh: the controller and the real openvpn
// program under nmb-ovpn.service's sandbox in a network namespace. A real openvpn client in a
// second namespace connects with the profile this test writes; the test sees its session, deletes
// it and checks that the session ends and does not come back (REQ-RM-1132, REQ-CL-0394).
func TestHarnessTunnel(t *testing.T) {
	tier.Need(t, tier.Harness)
	out := tier.Require(t, "NMB_OVPN_HARNESS") // tools/ovpn-harness.sh
	dir := t.TempDir()
	mgmt := filepath.Join(out, "mgmt.sock")
	clk := clock.New(nil, nil)
	s := &Service{Clock: clk, Store: Store{Dir: dir}, Bin: FindBin(), MgmtPath: mgmt,
		User: tier.Require(t, "NMB_OVPN_USER"), Mgmt: ovpn.Mgmt{Path: mgmt, Clock: clk}, Rand: rand.Reader, Logf: func(c string) { t.Log(c) }}
	s.Runner = execRunner{bin: s.Bin, out: os.Stderr, clk: clk}
	rt, err := rtnl.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Close() }()
	s.Kernel = rtKernel{rt}
	if _, err := os.ReadFile("/etc/nmb/nmb.conf"); err == nil {
		t.Fatal("nmb.conf readable in the sandbox")
	}
	ctx := context.Background()
	if code := s.Start(ctx); code != "" {
		t.Fatal("start: ", code)
	}
	defer s.Stop(ctx, true)
	if l, err := rt.LinkByName(ctx, ovpn.Link); err != nil || l.Alias != ovpn.LinkAlias || !slices.Contains(ovpn.LinkKinds, l.Kind) {
		t.Fatalf("link %+v %v", l, err)
	}
	is, code := s.Add("phone", "192.0.2.1")
	if code != "" {
		t.Fatal(code)
	}
	if err := os.WriteFile(filepath.Join(out, "phone.ovpn"), []byte(is.Profile), 0o644); err != nil { // #nosec G306 G703 -- read by the harness's client
		t.Fatal(err)
	}
	if !waitOnline(t, s, true, 60*time.Second) {
		t.Fatal("client never connected")
	}
	t.Log("client connected through the sandboxed server")
	if code := s.Delete(ctx, "phone"); code != "" {
		t.Fatal(code)
	}
	if !waitOnline(t, s, false, 10*time.Second) {
		t.Fatal("session not ended after delete")
	}
	time.Sleep(20 * time.Second) // the client retries with its revoked certificate
	sess, err := s.Mgmt.Status(ctx)
	if err != nil || len(sess) != 0 {
		t.Fatalf("revoked client back: %v %v", sess, err)
	}
	t.Log("revoked client refused")
}

func waitOnline(t *testing.T, s *Service, want bool, d time.Duration) bool {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
		sess, err := s.Mgmt.Status(context.Background())
		if err == nil && (len(sess) > 0) == want {
			return true
		}
	}
	return false
}
