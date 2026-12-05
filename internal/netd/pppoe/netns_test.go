//go:build linux && !router

package pppoe

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// rawSes is a PPPoE session socket (EtherType 0x8864) on one end of the test cable: the fake
// concentrator's side, and the box's side for the control-plane test without the kernel's ppp.
type rawSes struct {
	fd, ifi int
	sid     uint16
	peer    [6]byte
}

func openRaw(n *netns.Node, link string) (r *rawSes, err error) {
	err = n.Do(func() (e error) { r, e = openRawIn(link); return e })
	return r, err
}

// openRawIn opens the session socket on link in the calling thread's namespace.
func openRawIn(link string) (*rawSes, error) {
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_PPP_SES)))
	if err != nil {
		return nil, err
	}
	r := &rawSes{fd: fd, ifi: ifi.Index}
	tv := unix.NsecToTimeval(int64(pollWait))
	err = errors.Join(unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv),
		unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_PPP_SES), Ifindex: ifi.Index}))
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return r, nil
}

func (r *rawSes) Send(proto uint16, b []byte) error {
	p := append([]byte{0x11, 0, 0, 0, 0, 0}, frame(proto, b)...)
	binary.BigEndian.PutUint16(p[2:], r.sid)
	binary.BigEndian.PutUint16(p[4:], uint16(len(p)-6)) // #nosec G115 -- small
	ll := &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_PPP_SES), Ifindex: r.ifi, Halen: 6}
	copy(ll.Addr[:], r.peer[:])
	return unix.Sendto(r.fd, p, 0, ll)
}

func (r *rawSes) Recv() ([]byte, error) {
	buf := make([]byte, 1600)
	n, _, err := unix.Recvfrom(r.fd, buf, 0)
	switch {
	case errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR):
		return nil, ErrAgain
	case err != nil:
		return nil, err
	case n < 8 || binary.BigEndian.Uint16(buf[2:]) != r.sid:
		return nil, ErrAgain
	}
	l := min(int(binary.BigEndian.Uint16(buf[4:])), n-6)
	return buf[6 : 6+l], nil
}

func (r *rawSes) Name() string { return "raw" }
func (r *rawSes) Close()       { _ = unix.Close(r.fd) }

// serveAC runs the fake concentrator on n's link until ctx ends.
func serveAC(t *testing.T, ctx context.Context, n *netns.Node, link string, ac *fakeAC) {
	var d *DiscSocket
	if err := n.Do(func() (e error) { d, e = OpenDisc(link); return e }); err != nil {
		t.Fatal(err)
	}
	s, err := openRaw(n, link)
	if err != nil {
		t.Fatal(err)
	}
	s.sid = ac.sid
	ac.toDisc = func(dst [6]byte, b []byte) { s.peer = dst; _ = d.Send(dst, b) }
	ac.toPPP = func(p uint16, b []byte) { _ = s.Send(p, b) }
	go func() {
		for ctx.Err() == nil {
			if b, src, err := d.Recv(); err == nil {
				ac.onDisc(b, src)
			}
		}
		_ = d.Close()
	}()
	go func() {
		for ctx.Err() == nil {
			if b, err := s.Recv(); err == nil && len(b) >= 2 {
				ac.onPPP(binary.BigEndian.Uint16(b), b[2:])
			}
		}
		s.Close()
	}()
}

func newAC(auth uint16) *fakeAC {
	return &fakeAC{sid: 0x4242, auth: auth, user: "user@isp", pass: "secret", service: "",
		local: netip.MustParseAddr("198.51.100.2"), peer: netip.MustParseAddr("198.51.100.1"),
		dns: [2]netip.Addr{netip.MustParseAddr("198.51.100.53"), netip.MustParseAddr("198.51.100.54")}}
}

// On a real cable, the client finds the fake concentrator, opens a session and negotiates LCP,
// CHAP-MD5 and IPCP over real PPPoE frames (the box's session frames on a packet socket: the
// control plane alone).
func TestControlPlaneInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, isp := b.Node("box"), b.Node("isp")
		b.Cable(box, "wan0", isp, "i0")
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 60*time.Second))
		defer stop()
		ac := newAC(protoCHAP)
		serveAC(t, ctx, isp, "i0", ac)
		h := &fakeHost{}
		c := &Client{Link: "wan0", User: "user@isp", Password: []byte("secret"), Clock: nmbclock.New(nil, nil), Host: h,
			Disc: func(link string) (d DiscConn, err error) {
				err = box.Do(func() (e error) { d, e = OpenDisc(link); return e })
				return d, err
			},
			Open: func(link string, p Peer, _ int) (Session, error) {
				r, err := openRaw(box, link)
				r.sid, r.peer = p.SID, p.MAC
				return r, err
			}}
		done := make(chan struct{})
		go func() { c.Run(ctx); close(done) }()
		for ctx.Err() == nil && c.Status().State != "up" {
			time.Sleep(50 * time.Millisecond)
		}
		stop()
		<-done
		if len(h.ups) != 1 || h.ups[0] != "raw 198.51.100.2 198.51.100.1" || !strings.Contains(strings.Join(ac.seen(), ","), "padr") {
			t.Fatalf("%v %v %+v", h.ups, ac.seen(), c.Status())
		}
	})
}

// pppMissing is why the session test cannot run: no /dev/ppp node, or one this user may not
// open, is a missing host device (a host run accepts it, the full gate does not); a node whose
// driver is absent (ENODEV, ENXIO) is a module not loaded.
func pppMissing(err error) tier.Reason {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return tier.ReasonHostToolMissing
	}
	return tier.ReasonModuleNotLoaded
}

// With the kernel's PPPoE (pppoe and ppp_generic, /dev/ppp): the session's pppN link carries
// IPv4 to the concentrator. Not run where the modules are not loaded or /dev/ppp cannot be
// opened (a test run without root on a host without the modules).
func TestKernelSessionInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if f, err := os.OpenFile(DevPPP, os.O_RDWR, 0); err != nil {
			tier.NotRun(b.T(), tier.TierNetns, "ppp", pppMissing(err), err.Error())
			return
		} else {
			_ = f.Close()
		}
		box, isp := b.Node("box"), b.Node("isp")
		b.Cable(box, "wan0", isp, "i0")
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 60*time.Second))
		defer stop()
		ac := newAC(protoPAP)
		serveAC(t, ctx, isp, "i0", ac)
		clk := nmbclock.New(nil, nil)
		var d *DiscSocket
		var k *Kernel
		err := box.Do(func() (e error) {
			if d, e = OpenDisc("wan0"); e != nil {
				return e
			}
			p, e := discover(ctx, d, clk, "")
			if e != nil {
				return e
			}
			k, e = OpenKernel("wan0", p, maxMRU)
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		up, err := newLink(k, clk, "user@isp", []byte("secret")).negotiate(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b.Addr(box, k.Name(), netip.PrefixFrom(up.Local, 24))
		kernelData(t, box, up, ac)
	})
}

// kernelData sends one UDP datagram from the box to the peer over pppN and finds it at the
// concentrator.
func kernelData(t *testing.T, box *netns.Node, up Up, ac *fakeAC) {
	err := box.Do(func() error {
		c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(up.Peer, 9)))
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		_, err = c.Write([]byte("nmb-ppp-data"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		ac.mu.Lock()
		n := len(ac.data)
		ac.mu.Unlock()
		if n > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("no IPv4 frame reached the concentrator")
}
