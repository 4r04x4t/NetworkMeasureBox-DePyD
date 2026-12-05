//go:build !router

package svc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	absvc "nmb/internal/adblock/svc"
	"nmb/internal/ovpn"
	"nmb/internal/testbed/clock"
	"nmb/internal/wg/ctlproto"
)

type fakeProc struct {
	done chan struct{}
	once sync.Once
}

func (p *fakeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProc) Stop()                 { p.once.Do(func() { close(p.done) }) }

type fakeRunner struct {
	confs []string
	procs []*fakeProc
	k     *fakeKernel
}

func (r *fakeRunner) Start(conf string) (Proc, error) {
	r.confs = append(r.confs, conf)
	p := &fakeProc{done: make(chan struct{})}
	r.procs = append(r.procs, p)
	if r.k != nil {
		r.k.link = true // OpenVPN makes its tun link
	}
	return p, nil
}

type fakeKernel struct {
	link    bool
	adopted string
}

func (k *fakeKernel) LinkExists(context.Context, string) (bool, error) { return k.link, nil }
func (k *fakeKernel) Adopt(_ context.Context, _, alias string) error {
	k.adopted = alias
	return nil
}

type fakeMgmt struct {
	sessions []ovpn.Session
	killed   []string
}

func (m *fakeMgmt) Status(context.Context) ([]ovpn.Session, error) { return m.sessions, nil }
func (m *fakeMgmt) Kill(_ context.Context, n string) (bool, error) {
	m.killed = append(m.killed, n)
	return true, nil
}

type fakeNetd struct{ reqs []NetdRequest }

func (n *fakeNetd) Report(_ context.Context, r NetdRequest) Forwarding {
	n.reqs = append(n.reqs, r)
	return Forwarding{State: "active"}
}

type rig struct {
	s *Service
	r *fakeRunner
	k *fakeKernel
	m *fakeMgmt
	n *fakeNetd
}

func newRig(t *testing.T) rig {
	t.Helper()
	k := &fakeKernel{}
	g := rig{r: &fakeRunner{k: k}, k: k, m: &fakeMgmt{}, n: &fakeNetd{}}
	g.s = &Service{Clock: clock.New(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), time.UTC),
		Store: Store{Dir: t.TempDir()}, Bin: "/usr/sbin/openvpn", Runner: g.r, Kernel: k, Mgmt: g.m,
		MgmtPath: "/run/nmb-ovpn/mgmt.sock", User: "nmb-ovpn", Netd: g.n, Rand: rand.Reader}
	set := ovpn.Defaults()
	set.PublicEndpoint = "vpn.example.net"
	if err := g.s.Store.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestStartWritesConfAndReports(t *testing.T) {
	g := newRig(t)
	if code := g.s.Start(context.Background()); code != "" {
		t.Fatal(code)
	}
	conf, _ := g.s.Store.Read(fileConf)
	if !bytes.Contains(conf, []byte("crl-verify "+filepath.Join(g.s.Store.Dir, ovpn.FileCRL))) || g.k.adopted != ovpn.LinkAlias {
		t.Fatalf("conf or alias:\n%s", conf)
	}
	if len(g.n.reqs) != 1 || g.n.reqs[0].Op != OpOVPNSet || g.n.reqs[0].Port != 1194 || g.n.reqs[0].LAN {
		t.Fatalf("netd %+v", g.n.reqs)
	}
	if !g.s.Store.Settings().Enabled || g.s.Status(context.Background()).State != StateRunning {
		t.Fatal("not running")
	}
	g.s.Stop(context.Background(), true)
	if g.n.reqs[len(g.n.reqs)-1].Op != OpOVPNClear || g.s.Store.Settings().Enabled {
		t.Fatal("stop did not clear")
	}
}

func TestStartRefusals(t *testing.T) {
	g := newRig(t)
	g.s.Bin = ""
	if code := g.s.Start(context.Background()); code != "not_installed" {
		t.Fatal(code)
	}
	if g.s.Status(context.Background()).State != StateNotInstalled {
		t.Fatal("state")
	}
	g = newRig(t)
	g.k.link = true // a foreign nmbovpn0
	if code := g.s.Start(context.Background()); code != "link_taken" || len(g.r.procs) != 0 {
		t.Fatal(code)
	}
}

func TestProfileOnlyRecorded(t *testing.T) {
	g := newRig(t)
	for _, n := range []string{"ca", "../pki/ca", "", "phone/../ca", "a.b"} {
		if _, code := g.s.Add(n, ""); code == "" {
			t.Fatalf("%q issued", n)
		}
	}
	is, code := g.s.Add("phone", "")
	if code != "" || !strings.Contains(is.Profile, "remote vpn.example.net 1194") {
		t.Fatal(code)
	}
	if _, code := g.s.Add("phone", ""); code != "exists" {
		t.Fatal(code)
	}
	ents, _ := os.ReadDir(filepath.Join(g.s.Store.Dir, ovpn.DirCCD))
	if len(ents) != 1 || ents[0].Name() != "phone" {
		t.Fatalf("ccd %v", ents)
	}
}

// The client key goes into the profile once and is in no file of the folder (owner Q3).
func TestClientKeyNotKept(t *testing.T) {
	g := newRig(t)
	is, _ := g.s.Add("phone", "")
	blk := is.Profile[strings.Index(is.Profile, "<key>")+6 : strings.Index(is.Profile, "</key>")]
	_ = filepath.Walk(g.s.Store.Dir, func(p string, fi os.FileInfo, _ error) error {
		if fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(strings.TrimSpace(blk))) { // #nosec G122 G304 -- the test's own temp folder; no other writer races the walk
				t.Fatalf("client key kept in %s", p)
			}
		}
		return nil
	})
}

func TestNoEndpointNoPlaceholder(t *testing.T) {
	g := newRig(t)
	set := g.s.Store.Settings()
	set.PublicEndpoint = ""
	_ = g.s.Store.SaveSettings(set)
	if _, code := g.s.Add("phone", ""); code != "no_endpoint" {
		t.Fatal(code)
	}
	if _, code := g.s.Add("phone", "203.0.113.9:443"); code != "" {
		t.Fatal(code)
	}
}

func TestMgmtKillOnDelete(t *testing.T) {
	g := newRig(t)
	g.s.Start(context.Background())
	_, _ = g.s.Add("phone", "")
	_, _ = g.s.Add("laptop", "")
	reg, _ := g.s.Store.Register()
	serial := reg.Clients[0].Serial
	if code := g.s.Delete(context.Background(), "phone"); code != "" {
		t.Fatal(code)
	}
	if len(g.m.killed) != 1 || g.m.killed[0] != "phone" || len(g.r.procs) != 1 || exited(g.r.procs[0]) {
		t.Fatal("not killed alone, or server restarted")
	}
	crlPEM, _ := g.s.Store.Read(ovpn.FileCRL)
	blk, _ := pem.Decode(crlPEM)
	crl, err := x509.ParseRevocationList(blk.Bytes)
	if err != nil || len(crl.RevokedCertificateEntries) != 1 || crl.RevokedCertificateEntries[0].SerialNumber.Text(16) != serial {
		t.Fatal("serial not on the CRL", err)
	}
	ents, _ := os.ReadDir(filepath.Join(g.s.Store.Dir, ovpn.DirCCD))
	if len(ents) != 1 || ents[0].Name() != "laptop" {
		t.Fatalf("ccd %v", ents)
	}
	if code := g.s.Delete(context.Background(), "phone"); code != "not_found" {
		t.Fatal(code)
	}
}

func TestReissueKeepsCA(t *testing.T) {
	g := newRig(t)
	now := g.s.Clock.Wall()
	p, err := ensurePKI(g.s.Store, rand.Reader, now, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	// An old server certificate without serverAuth, as older Python boxes issued (KF-0202).
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), NotBefore: now, NotAfter: now.Add(time.Hour * 24 * 400),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	old, _ := p.CA.IssueServer(rand.Reader, now)
	der, _ := x509.CreateCertificate(rand.Reader, tpl, p.CA.Cert, &old.Key.PublicKey, p.CA.Key)
	kp, _ := ovpn.KeyPEM(old.Key)
	_ = g.s.Store.Write(ovpn.FileKey, kp)
	_ = g.s.Store.Write(ovpn.FileCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	var logged []string
	p2, err := ensurePKI(g.s.Store, rand.Reader, now, func(c string) { logged = append(logged, c) })
	if err != nil || !p2.CA.Cert.Equal(p.CA.Cert) || len(logged) != 1 {
		t.Fatal("CA changed or not reissued", err, logged)
	}
	cb, _ := g.s.Store.Read(ovpn.FileCert)
	c, _ := ovpn.ParseCert(cb)
	if !ovpn.HasServerAuth(c) {
		t.Fatal("still without serverAuth")
	}
}

func TestStatusClients(t *testing.T) {
	g := newRig(t)
	g.s.Start(context.Background())
	_, _ = g.s.Add("phone", "")
	_, _ = g.s.Add("laptop", "")
	g.m.sessions = []ovpn.Session{{Name: "phone", RxBytes: 10, TxBytes: 20}}
	st := g.s.Status(context.Background())
	if len(st.Clients) != 2 || *st.Clients[0].Online != true || st.Clients[0].Session.TxBytes != 20 || *st.Clients[1].Online {
		t.Fatalf("%+v", st.Clients)
	}
	g.s.Stop(context.Background(), true)
	st = g.s.Status(context.Background())
	if st.State != StateOff || st.Clients[0].Online != nil {
		t.Fatal("online shown while off")
	}
}

func TestCallVerbs(t *testing.T) {
	g := newRig(t)
	if rep := g.s.Call(context.Background(), ctlproto.Request{Verb: "peer.add"}); rep.OK || rep.Code != "invalid" {
		t.Fatal("unknown verb")
	}
	raw, _ := json.Marshal(map[string]any{"proto": "tcp", "port": 443, "subnet": "10.10.0.0/24", "dns": []string{"9.9.9.9"}})
	if rep := g.s.Call(context.Background(), ctlproto.Request{Verb: "settings.set", Settings: raw}); !rep.OK {
		t.Fatal(rep.Code)
	}
	if s := g.s.Store.Settings(); s.Proto != "tcp" || s.Port != 443 {
		t.Fatal("settings")
	}
	bad, _ := json.Marshal(map[string]any{"proto": "udp", "port": 1194, "subnet": "10.10.0.0/24", "up": "/bin/sh"})
	if rep := g.s.Call(context.Background(), ctlproto.Request{Verb: "settings.set", Settings: bad}); rep.OK {
		t.Fatal("unknown key accepted")
	}
}

func TestReconcileRestartsChild(t *testing.T) {
	g := newRig(t)
	g.s.Start(context.Background())
	g.r.procs[0].Stop() // openvpn died
	g.k.link = false
	g.s.reconcile(context.Background())
	if len(g.r.procs) != 2 || g.s.Status(context.Background()).State != StateRunning {
		t.Fatal("not restarted")
	}
}

// N-14b: the box's tunnel address is pushed while the forwarder serves, else the list; the
// file form is nmb-adblock's.
func TestPushedDNS(t *testing.T) {
	dir := t.TempDir()
	lan := filepath.Join(dir, "lan.json")
	s := &Service{Forwarder: ForwarderFile(lan)}
	set := ovpn.Defaults()
	if d, src := s.pushedDNS(set); src != DNSList || len(d) != len(set.DNS) {
		t.Fatalf("no file: %v %s", d, src)
	}
	if err := os.WriteFile(lan, []byte(`{"link":"br0","addr":"192.168.8.1/24"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := absvc.ReadLAN(lan); !ok {
		t.Fatal("the test's file is not nmb-adblock's form")
	}
	d, src := s.pushedDNS(set)
	if src != DNSBox || len(d) != 1 || d[0] != set.Subnet4.Addr().Next() {
		t.Fatalf("forwarder: %v %s", d, src)
	}
	conf, err := ovpn.ServerConf{Settings: set, Dir: dir, Mgmt: filepath.Join(dir, "m"), User: "u", DNS: d}.Write()
	if err != nil || !strings.Contains(string(conf), `push "dhcp-option DNS 10.9.0.1"`) || strings.Contains(string(conf), "1.1.1.1") {
		t.Fatalf("%v\n%s", err, conf)
	}
	if err := os.WriteFile(lan, []byte(`{"addr":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, src := s.pushedDNS(set); src != DNSList {
		t.Fatal("a broken file counted as a forwarder")
	}
	if LANFile != absvc.LANFile {
		t.Fatal("lan.json path differs from nmb-adblock's")
	}
}
