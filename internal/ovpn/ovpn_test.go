//go:build !router

package ovpn

import (
	"crypto/rand"
	"crypto/x509"
	"errors"
	"math/big"
	"net/netip"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// Python's tests/test_openvpn_names.py cases are the vectors (brief 4.4).
func TestClientNameGrammar(t *testing.T) {
	for _, ok := range []string{"laptop_work-2", "phone", "A", strings.Repeat("x", 64)} {
		if err := CheckName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	bad := map[string]error{"a b": ErrNameChars, strings.Repeat("x", 65): ErrNameLong, "ca": ErrNameReserved,
		"CA": ErrNameReserved, "server": ErrNameReserved, "tls-crypt": ErrNameReserved, "dh": ErrNameReserved,
		"../x": ErrNameChars, "a/b": ErrNameChars, "": ErrNameEmpty, "a.b": ErrNameChars, "phone\n": ErrNameChars,
		"Tls_Crypt": ErrNameReserved}
	for s, want := range bad {
		if err := CheckName(s); !errors.Is(err, want) {
			t.Errorf("%q: got %v want %v", s, err, want)
		}
	}
}

func TestDefaults(t *testing.T) {
	d := Defaults()
	if d.Port != 1194 || d.Proto != "udp" || d.Subnet4.String() != "10.9.0.0/24" || d.Subnet6.String() != "fd42:42:43::/64" || d.Enabled {
		t.Fatalf("defaults %+v", d)
	}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	ca := mustCA(t)
	if ca.Cert.PublicKeyAlgorithm != x509.ECDSA || ca.Key.Curve.Params().Name != "P-256" {
		t.Fatal("not EC P-256")
	}
	for _, s := range []func(*Settings){
		func(s *Settings) { s.Proto = "udp4" }, func(s *Settings) { s.Port = 0 },
		func(s *Settings) { s.Subnet4 = netip.MustParsePrefix("8.8.8.0/24") },
		func(s *Settings) { s.Subnet4 = netip.MustParsePrefix("10.9.0.1/24") },
		func(s *Settings) { s.Subnet6 = netip.MustParsePrefix("2001:db8::/64") },
		func(s *Settings) { s.PublicEndpoint = "a b" }, func(s *Settings) { s.PublicEndpoint = "x\nup /bin/sh" },
	} {
		v := Defaults()
		s(&v)
		if v.Check() == nil {
			t.Errorf("accepted %+v", v)
		}
	}
}

func mustCA(t testing.TB) Authority {
	t.Helper()
	ca, err := NewCA(rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func TestServerCertUsage(t *testing.T) {
	ca := mustCA(t)
	srv, err := ca.IssueServer(rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !HasServerAuth(srv.Cert) || srv.Cert.Subject.CommonName != ServerName || ca.SignedBy(srv.Cert) != nil {
		t.Fatal("server certificate without serverAuth or not from the CA")
	}
	cl, _ := ca.IssueClient(rand.Reader, t0, "phone")
	if HasServerAuth(cl.Cert) || cl.Cert.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatal("client certificate usage")
	}
	if got := cl.Cert.NotAfter.Sub(t0); got != LeafLifetime || ca.Cert.NotAfter.Sub(t0) != CALifetime {
		t.Fatalf("lifetimes %v", got)
	}
	if _, err := ca.IssueClient(rand.Reader, t0, "ca"); err == nil {
		t.Fatal("reserved name issued")
	}
}

func TestRevokeCRL(t *testing.T) {
	ca := mustCA(t)
	cl, _ := ca.IssueClient(rand.Reader, t0, "phone")
	p, err := ca.CRL(rand.Reader, t0, 2, []Revoked{{Serial: cl.Cert.SerialNumber, At: t0}})
	if err != nil {
		t.Fatal(err)
	}
	blk, err := one(p, "X509 CRL")
	if err != nil {
		t.Fatal(err)
	}
	crl, err := x509.ParseRevocationList(blk.Bytes)
	if err != nil || crl.CheckSignatureFrom(ca.Cert) != nil {
		t.Fatal("crl not signed by the CA", err)
	}
	if len(crl.RevokedCertificateEntries) != 1 || crl.RevokedCertificateEntries[0].SerialNumber.Cmp(cl.Cert.SerialNumber) != 0 {
		t.Fatal("serial not on the CRL")
	}
	if crl.Number.Cmp(big.NewInt(2)) != 0 || crl.NextUpdate.Sub(t0) != CRLLifetime {
		t.Fatal("number or next update")
	}
}

func TestPEMRoundTrip(t *testing.T) {
	ca := mustCA(t)
	kp, _ := KeyPEM(ca.Key)
	back, err := LoadAuthority(CertPEM(ca.Cert), kp)
	if err != nil || !back.Cert.Equal(ca.Cert) {
		t.Fatal(err)
	}
	other := mustCA(t)
	kp2, _ := KeyPEM(other.Key)
	if _, err := LoadAuthority(CertPEM(ca.Cert), kp2); !errors.Is(err, ErrKeyMatch) {
		t.Fatal("foreign key accepted", err)
	}
	if _, err := ParseCert(append(CertPEM(ca.Cert), CertPEM(ca.Cert)...)); err == nil {
		t.Fatal("two blocks accepted")
	}
	srv, _ := ca.IssueServer(rand.Reader, t0)
	k, _ := KeyPEM(srv.Key)
	if _, err := LoadAuthority(CertPEM(srv.Cert), k); !errors.Is(err, ErrNotCA) {
		t.Fatal("leaf accepted as CA")
	}
}

// The static key V1 text as `openvpn --genkey secret` writes it (vector).
func TestStaticKeyFormat(t *testing.T) {
	k := make([]byte, StaticKeyBytes)
	for i := range k {
		k[i] = byte(i)
	}
	txt := FormatStaticKey(k)
	lines := strings.Split(strings.TrimSpace(string(txt)), "\n")
	if len(lines) != 3+1+16+1 || lines[3] != staticBegin || lines[4] != "000102030405060708090a0b0c0d0e0f" || lines[20] != staticEnd {
		t.Fatalf("format:\n%s", txt)
	}
	back, err := ParseStaticKey(txt)
	if err != nil || string(back) != string(k) {
		t.Fatal("round trip", err)
	}
	if _, err := ParseStaticKey(txt[:len(txt)-60]); err == nil {
		t.Fatal("short key accepted")
	}
}

func testConf() ServerConf {
	return ServerConf{Settings: Defaults(), Dir: "/var/lib/nmb-ovpn", Mgmt: "/run/nmb-ovpn/mgmt.sock", User: "nmb-ovpn",
		DNS: Defaults().DNS}
}

func TestConfigWriterLines(t *testing.T) {
	b, err := testConf().Write()
	if err != nil {
		t.Fatal(err)
	}
	txt := string(b)
	for _, want := range []string{"port 1194\n", "proto udp6\n", "dev nmbovpn0\n", "crl-verify /var/lib/nmb-ovpn/crl.pem\n",
		"server 10.9.0.0 255.255.255.0\n", "server-ipv6 fd42:42:43::/64\n", "ccd-exclusive\n", "tls-version-min 1.2\n",
		`push "dhcp-option DNS 1.1.1.1"` + "\n", `push "dhcp-option DNS6 2606:4700:4700::1111"` + "\n",
		"management /run/nmb-ovpn/mgmt.sock unix\n"} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkLines(t, b)
	c := testConf()
	c.Dir = "/var/lib/x y"
	if _, err := c.Write(); err == nil {
		t.Fatal("space in a path written")
	}
	c = testConf()
	c.User = "nmb\nup /bin/sh"
	if _, err := c.Write(); err == nil {
		t.Fatal("newline written")
	}
}

// checkLines: each line is one allowed directive, no forbidden one (REQ-RM-1133, REQ-RM-1210).
func checkLines(t testing.TB, b []byte) {
	t.Helper()
	for _, ln := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		name := strings.Fields(ln)[0]
		found := false
		for _, a := range allowed {
			found = found || a == name
		}
		if !found {
			t.Fatalf("directive %q not allowed", ln)
		}
		if name == "push" && strings.Count(ln, `"`) != 2 {
			t.Fatalf("push line %q", ln)
		}
	}
}

func TestConfigNoScriptDirectives(t *testing.T) {
	deny := strings.Fields("up down script-security plugin client-connect client-disconnect learn-address " +
		"auth-user-pass-verify tls-verify config management-client-group log log-append cd chroot ipchange " +
		"route-up route-pre-down status writepid user group daemon")
	for _, d := range deny {
		for _, a := range allowed {
			if a == d {
				t.Fatalf("%s is in the writer's list", d)
			}
		}
		w := &writer{}
		w.line(d, "x")
		if w.err == nil {
			t.Fatalf("%s written", d)
		}
	}
	b, _ := testConf().Write()
	for _, ln := range strings.Split(string(b), "\n") {
		for _, d := range deny {
			if strings.HasPrefix(ln, d+" ") || ln == d {
				t.Fatalf("forbidden %q", ln)
			}
		}
	}
}

func FuzzConfigWriter(f *testing.F) {
	f.Add("udp", uint16(1194), "a.example", "/var/lib/nmb-ovpn", "nmb-ovpn")
	f.Add("tcp", uint16(443), "x\ny", "/a b", "u\"")
	f.Fuzz(func(t *testing.T, proto string, port uint16, ep, dir, user string) {
		c := testConf()
		c.Settings.Proto, c.Settings.Port, c.Settings.PublicEndpoint, c.Dir, c.User = proto, port, ep, dir, user
		b, err := c.Write()
		if err != nil {
			return
		}
		checkLines(t, b)
		if strings.Count(string(b), "\n") != len(strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")) {
			t.Fatal("line count")
		}
	})
}

const status3 = "TITLE\tOpenVPN 2.6.12 x86_64-pc-linux-gnu\r\n" +
	"TIME\t2026-12-04 12:00:00\t1796385600\r\n" +
	"HEADER\tCLIENT_LIST\tCommon Name\tReal Address\tVirtual Address\tVirtual IPv6 Address\tBytes Received\tBytes Sent\tConnected Since\tConnected Since (time_t)\tUsername\tClient ID\tPeer ID\tData Channel Cipher\r\n" +
	"CLIENT_LIST\tphone\tudp4:198.51.100.7:50123\t10.9.0.2\tfd42:42:43::1000\t1234\t5678\t2026-12-04 11:00:00\t1796382000\tUNDEF\t0\t0\tAES-256-GCM\r\n" +
	">LOG:1796385600,,a notification\r\n" +
	"CLIENT_LIST\tlaptop\t[AF_INET6]2001:db8::5:1194\t10.9.0.3\t\t1\t2\t2026-12-04 11:30:00\t1796383800\tUNDEF\t1\t1\tCHACHA20-POLY1305\r\n" +
	"GLOBAL_STATS\tMax bcast/mcast queue length\t0\r\nEND\r\n"

func TestMgmtStatusParse(t *testing.T) {
	s, err := ParseStatus3([]byte(status3))
	if err != nil || len(s) != 2 {
		t.Fatal(s, err)
	}
	p := s[0]
	if p.Name != "phone" || p.Real.String() != "198.51.100.7:50123" || p.Virtual4.String() != "10.9.0.2" ||
		p.Virtual6.String() != "fd42:42:43::1000" || p.RxBytes != 1234 || p.TxBytes != 5678 || p.Since != 1796382000 {
		t.Fatalf("%+v", p)
	}
	if s[1].Virtual6.IsValid() || s[1].Real.IsValid() {
		t.Fatalf("unknown values not absent: %+v", s[1])
	}
	for _, bad := range []string{"CLIENT_LIST\tphone\n", status3[:len(status3)-5], "CLIENT_LIST\t../ca\tx\t\t\t1\t2\tx\t1\nEND\n"} {
		if _, err := ParseStatus3([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func FuzzMgmtStatus(f *testing.F) {
	f.Add([]byte(status3))
	f.Add([]byte("END\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := ParseStatus3(b)
		if err != nil {
			return
		}
		for _, c := range s {
			if CheckName(c.Name) != nil {
				t.Fatal("bad name passed")
			}
		}
	})
}

func TestParseKill(t *testing.T) {
	if ok, err := ParseKill("SUCCESS: common name 'phone' found, 1 client(s) killed\r\n"); !ok || err != nil {
		t.Fatal("success")
	}
	if ok, err := ParseKill("ERROR: common name 'phone' not found\r\n"); ok || err != nil {
		t.Fatal("not found")
	}
	if _, err := ParseKill("ERROR: other"); err == nil {
		t.Fatal("other error")
	}
}

func TestProfileContents(t *testing.T) {
	ca := mustCA(t)
	cl, _ := ca.IssueClient(rand.Reader, t0, "phone")
	kp, _ := KeyPEM(cl.Key)
	sk, _ := NewStaticKey(rand.Reader)
	in := ProfileIn{Name: "phone", Host: "vpn.example.net", Port: 1194, Proto: "udp", CA: CertPEM(ca.Cert),
		Cert: CertPEM(cl.Cert), Key: kp, TLSCrypt: FormatStaticKey(sk)}
	p, err := Profile(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"remote vpn.example.net 1194\n", "verify-x509-name nmb-vpn-server name\n", "<tls-crypt>\n", "remote-cert-tls server\n"} {
		if !strings.Contains(string(p), w) {
			t.Errorf("missing %q", w)
		}
	}
	caKey, _ := KeyPEM(ca.Key)
	if strings.Contains(string(p), strings.TrimSpace(string(caKey))) {
		t.Fatal("CA key in profile")
	}
	in.Host = ""
	if _, err := Profile(in); err == nil {
		t.Fatal("profile without an endpoint (placeholder) written")
	}
}
