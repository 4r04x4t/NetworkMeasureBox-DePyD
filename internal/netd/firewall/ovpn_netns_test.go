//go:build !router

package firewall

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/ovpn"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
)

// EnvOpenVPN names the openvpn program of the tunnel test (an absolute path; unset: not run).
const EnvOpenVPN = "NMB_OPENVPN_BIN"

// homeLAN is a private LAN behind the box (built from bytes: not a documentation block).
func homeLAN(n byte) netip.Addr { return netip.AddrFrom4([4]byte{192, 168, 77, n}) }

// ovpnFiles writes a CA, the server pair, CRL, tls-crypt key, ccd entry and server.conf into
// dir and returns the phone's profile.
func ovpnFiles(dir string, set ovpn.Settings, dns netip.Addr) ([]byte, error) {
	now := time.Now()
	ca, err := ovpn.NewCA(rand.Reader, now)
	if err != nil {
		return nil, err
	}
	srv, err := ca.IssueServer(rand.Reader, now)
	if err != nil {
		return nil, err
	}
	ph, err := ca.IssueClient(rand.Reader, now, "phone")
	if err != nil {
		return nil, err
	}
	crl, err := ca.CRL(rand.Reader, now, 1, nil)
	if err != nil {
		return nil, err
	}
	k, err := ovpn.NewStaticKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	tc := ovpn.FormatStaticKey(k)
	sk, err := ovpn.KeyPEM(srv.Key)
	if err != nil {
		return nil, err
	}
	pk, err := ovpn.KeyPEM(ph.Key)
	if err != nil {
		return nil, err
	}
	conf, err := ovpn.ServerConf{Settings: set, Dir: dir, Mgmt: filepath.Join(dir, "mgmt.sock"), User: "root",
		DNS: []netip.Addr{dns}}.Write()
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(dir, ovpn.DirCCD), 0o700); err != nil {
		return nil, err
	}
	for name, b := range map[string][]byte{ovpn.FileCA: ovpn.CertPEM(ca.Cert), ovpn.FileCert: ovpn.CertPEM(srv.Cert),
		ovpn.FileKey: sk, ovpn.FileCRL: crl, ovpn.FileTLSCrypt: tc, "server.conf": conf, filepath.Join(ovpn.DirCCD, "phone"): nil} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return nil, err
		}
	}
	return ovpn.Profile(ovpn.ProfileIn{Name: "phone", Host: lanIP(1).String(), Port: set.Port, Proto: set.Proto,
		CA: ovpn.CertPEM(ca.Cert), Cert: ovpn.CertPEM(ph.Cert), Key: pk, TLSCrypt: tc})
}

// startIn starts a program in node n; the caller stops it.
func startIn(n *netns.Node, bin string, args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(bin, args...) // #nosec G204 -- the test's own openvpn and files
	err := n.Do(func() error { return cmd.Start() })
	return cmd, err
}

func stop(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

// waitTun waits for OpenVPN's link in the box and gives it NMB's alias (nmb-ovpn's adopt).
func waitTun(ctx context.Context, box *netns.Node) error {
	for ctx.Err() == nil {
		err := box.Do(func() error {
			rt, err := rtnl.Open()
			if err != nil {
				return err
			}
			defer func() { _ = rt.Close() }()
			return rt.LinkSetAlias(ctx, OVPNLink, OVPNKinds, OVPNAlias)
		})
		if err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("openvpn's link never came up")
}

// dnsAnswer serves UDP at ap in node n, answering every datagram with its own bytes (the
// forwarder's stand-in: the test asks whether a client reaches the box's DNS port).
func dnsAnswer(t *testing.T, n *netns.Node, ap netip.AddrPort) {
	t.Helper()
	var pc net.PacketConn
	if err := n.Do(func() (err error) { pc, err = net.ListenPacket("udp", ap.String()); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		b := make([]byte, 512)
		for {
			k, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(b[:k], from)
		}
	}()
}

func askDNS(n *netns.Node, at netip.AddrPort) error {
	return n.Do(func() error {
		c, err := net.DialTimeout("udp", at.String(), time.Second)
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("q")); err != nil {
			return err
		}
		_, err = c.Read(make([]byte, 8))
		return err
	})
}

// T-NS-OVPN (brief N-14 4.6, part N-14b): a real openvpn client on the phone gets the internet
// (masqueraded with the box's uplink address) and the box's DNS through nmb_ovpn; the home LAN
// only with lan_access on; nothing after the inputs are cleared.
func TestOVPNTunnelInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	bin := os.Getenv(EnvOpenVPN)
	if !filepath.IsAbs(bin) {
		tier.NotRun(t, tier.TierNetns, "box", tier.ReasonKnobUnset, EnvOpenVPN+" (absolute path of openvpn)")
	}
	netns.Run(t, func(b *netns.Bed) {
		b.NeedKind("tap") // the tun module
		box, ph, up, home := b.Node("box"), b.Node("phone"), b.Node("up"), b.Node("home")
		b.Cable(box, "ph0", ph, "p0")
		b.Cable(box, "up0", up, "u0")
		b.Cable(box, "lan0", home, "h0")
		b.Addr(box, "ph0", netip.PrefixFrom(lanIP(1), 24))
		b.Addr(ph, "p0", netip.PrefixFrom(lanIP(2), 24))
		b.Route(ph, netip.MustParsePrefix("0.0.0.0/0"), lanIP(1))
		b.Addr(box, "up0", netip.PrefixFrom(wan(1), 24))
		b.Addr(up, "u0", netip.PrefixFrom(wan(2), 24))
		b.Addr(box, "lan0", netip.PrefixFrom(homeLAN(1), 24))
		b.Addr(home, "h0", netip.PrefixFrom(homeLAN(2), 24))
		b.Route(home, netip.MustParsePrefix("0.0.0.0/0"), homeLAN(1))
		far := reserved.IPv4(reserved.BlockInternet, 7)
		b.Addr(up, "u0", netip.PrefixFrom(far, 32))
		b.Route(box, netip.MustParsePrefix("0.0.0.0/0"), wan(2))
		listenAt(t, up, netip.AddrPortFrom(far, echoPort), true)
		listenAt(t, home, netip.AddrPortFrom(homeLAN(2), echoPort), true)
		ctx := tier.RealDeadline(t, 90*time.Second)
		if err := tunnelCheck(ctx, t, bin, box, ph, far); err != nil {
			t.Fatal(err)
		}
	})
}

func tunnelCheck(ctx context.Context, t *testing.T, bin string, box, ph *netns.Node, far netip.Addr) error {
	set := ovpn.Defaults()
	set.Subnet4, set.Subnet6 = otun4, netip.Prefix{}
	boxTun := otun4.Addr().Next()
	dir := t.TempDir()
	profile, err := ovpnFiles(dir, set, boxTun)
	if err != nil {
		return err
	}
	pf := filepath.Join(dir, "phone.ovpn")
	if err := os.WriteFile(pf, profile, 0o600); err != nil {
		return err
	}
	srv, err := startIn(box, bin, "--config", filepath.Join(dir, "server.conf"), "--log", filepath.Join(dir, "server.log"))
	defer stop(srv)
	if err != nil {
		return err
	}
	if err := waitTun(ctx, box); err != nil {
		return err
	}
	cl, err := startIn(ph, bin, "--config", pf, "--log", filepath.Join(dir, "client.log"))
	defer stop(cl)
	if err != nil {
		return err
	}
	dnsAnswer(t, box, netip.AddrPortFrom(boxTun, 53))
	c := &Controller{Enforce: func() (bool, string) { return false, "off" }}
	c.SetOVPN(&OVPN{Port: set.Port, Proto: set.Proto, Subnet4: set.Subnet4})
	if err := waitStep(ctx, box, ph, c, far); err != nil {
		return fmt.Errorf("%w (server log: %s)", err, tail(filepath.Join(dir, "server.log")))
	}
	return lanCheck(ctx, box, ph, c, set, boxTun)
}

// waitStep steps until the client's tunnel carries it to the far host.
func waitStep(ctx context.Context, box, ph *netns.Node, c *Controller, far netip.Addr) error {
	var last error
	for ctx.Err() == nil {
		if err := fwdStep(box, ctx, c); err != nil {
			return err
		}
		seen, err := dialFar(ph, far)
		ap, perr := netip.ParseAddrPort(seen)
		if err == nil && perr == nil && ap.Addr() == wan(1) {
			return nil
		}
		last = fmt.Errorf("internet: seen %q, %v; status %+v", seen, err, c.Status().OVPN)
		time.Sleep(time.Second)
	}
	return last
}

func dialHome(n *netns.Node) (string, error) {
	return dialAt(n, netip.AddrPortFrom(homeLAN(2), echoPort))
}

func dialAt(n *netns.Node, at netip.AddrPort) (string, error) {
	var seen string
	err := n.Do(func() error {
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.Dial("tcp", at.String())
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		b := make([]byte, 64)
		k, _ := c.Read(b)
		seen = string(b[:k])
		return nil
	})
	return seen, err
}

func lanCheck(ctx context.Context, box, ph *netns.Node, c *Controller, set ovpn.Settings, boxTun netip.Addr) error {
	if err := askDNS(ph, netip.AddrPortFrom(boxTun, 53)); err != nil {
		return fmt.Errorf("box DNS through the tunnel: %w", err)
	}
	if _, err := dialHome(ph); err == nil {
		return errors.New("home LAN reached with lan_access off")
	}
	c.SetOVPN(&OVPN{Port: set.Port, Proto: set.Proto, Subnet4: set.Subnet4, LAN: true})
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if _, err := dialHome(ph); err != nil {
		return fmt.Errorf("home LAN with lan_access on: %w", err)
	}
	c.SetOVPN(nil)
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.Forwarding || st.OVPN != nil {
		return fmt.Errorf("after clear: %+v", st)
	}
	if _, err := dialHome(ph); err == nil {
		return errors.New("forwarding after the inputs were cleared")
	}
	return nil
}

func tail(p string) string {
	b, _ := os.ReadFile(p) // #nosec G304 -- the test's own log
	if len(b) > 1500 {
		b = b[len(b)-1500:]
	}
	return string(b)
}
