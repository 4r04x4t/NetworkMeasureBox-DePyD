//go:build linux

package pppoe

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// pollWait is how long a Recv waits.
const pollWait = 200 * time.Millisecond

// DevPPP is the kernel's PPP device; opened only for a PPPoE WAN.
const DevPPP = "/dev/ppp"

// LinkName is the session's link: the kernel's pppN renamed before it is up, so the firewall's
// router rules name it before it exists (pppd's ifname option does the same).
const LinkName = "nmbppp0"

// Kernel is one PPPoE session in the kernel: the AF_PPPOX socket bound to the concentrator's
// session, its channel in /dev/ppp and the unit (the pppN link) it is connected to. LCP and the
// authentication arrive on the channel, IPCP on the unit; IP never reaches this process. The
// kernel loads pppoe and ppp_generic itself on first use when they are missing (the socket
// family and the device's own module aliases): nmb-netd loads no module.
type Kernel struct {
	pppox, ch, unit int
	Link            string
}

// OpenKernel attaches the session p on link.
func OpenKernel(link string, p Peer, mru int) (*Kernel, error) {
	k := &Kernel{pppox: -1, ch: -1, unit: -1}
	if err := k.open(link, p, mru); err != nil {
		k.Close()
		return nil, err
	}
	return k, nil
}

func (k *Kernel) open(link string, p Peer, mru int) error {
	var err error
	if k.pppox, err = unix.Socket(unix.AF_PPPOX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0); err != nil { // PX_PROTO_OE
		return fmt.Errorf("pppoe_socket: %w", err)
	}
	if err = unix.Connect(k.pppox, &unix.SockaddrPPPoE{SID: p.SID, Remote: p.MAC[:], Dev: link}); err != nil {
		return fmt.Errorf("pppoe_connect: %w", err)
	}
	idx, err := unix.IoctlGetInt(k.pppox, unix.PPPIOCGCHAN)
	if err != nil {
		return fmt.Errorf("pppoe_channel: %w", err)
	}
	if k.ch, err = unix.Open(DevPPP, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0); err != nil {
		return fmt.Errorf("ppp_device: %w", err)
	}
	if err = unix.IoctlSetPointerInt(k.ch, unix.PPPIOCATTCHAN, idx); err != nil {
		return fmt.Errorf("ppp_attach: %w", err)
	}
	if k.unit, err = unix.Open(DevPPP, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0); err != nil {
		return fmt.Errorf("ppp_device: %w", err)
	}
	n := int32(-1)
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(k.unit), uintptr(unix.PPPIOCNEWUNIT), uintptr(unsafe.Pointer(&n))); e != 0 { // #nosec G103 -- the ioctl's in/out int
		return fmt.Errorf("ppp_unit: %w", e)
	}
	if err = unix.IoctlSetPointerInt(k.ch, unix.PPPIOCCONNECT, int(n)); err != nil {
		return fmt.Errorf("ppp_connect: %w", err)
	}
	if err = unix.IoctlSetPointerInt(k.unit, unix.PPPIOCSMRU, mru); err != nil {
		return fmt.Errorf("ppp_mru: %w", err)
	}
	if err = rename("ppp"+strconv.Itoa(int(n)), LinkName); err != nil {
		return fmt.Errorf("ppp_rename: %w", err)
	}
	k.Link = LinkName
	return nil
}

// rename renames a link that is down (SIOCSIFNAME; CAP_NET_ADMIN).
func rename(old, name string) error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var req [40]byte // struct ifreq: the name, then ifr_newname
	copy(req[:unix.IFNAMSIZ-1], old)
	copy(req[unix.IFNAMSIZ:2*unix.IFNAMSIZ-1], name)
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.SIOCSIFNAME), uintptr(unsafe.Pointer(&req))); e != 0 { // #nosec G103 -- the ioctl's struct ifreq
		return e
	}
	return nil
}

// Index is the pppN link's index.
func (k *Kernel) Index() (int32, error) {
	ifi, err := net.InterfaceByName(k.Link)
	if err != nil {
		return 0, err
	}
	return int32(ifi.Index), nil // #nosec G115 -- an interface index
}

// Send writes a control frame: LCP and the authentication on the channel, the rest on the unit.
func (k *Kernel) Send(proto uint16, b []byte) error {
	fd := k.unit
	if proto >= 0xc000 {
		fd = k.ch
	}
	_, err := unix.Write(fd, frame(proto, b))
	return err
}

// Recv reads the next control frame of the channel or the unit.
func (k *Kernel) Recv() ([]byte, error) {
	fds := []unix.PollFd{{Fd: int32(k.ch), Events: unix.POLLIN}, {Fd: int32(k.unit), Events: unix.POLLIN}} // #nosec G115 -- descriptors
	n, err := unix.Poll(fds, int(pollWait/time.Millisecond))
	switch {
	case errors.Is(err, unix.EINTR) || err == nil && n == 0:
		return nil, ErrAgain
	case err != nil:
		return nil, err
	}
	buf := make([]byte, 1600)
	for _, f := range fds {
		if f.Revents&(unix.POLLERR|unix.POLLHUP) != 0 {
			return nil, errors.New("ppp_hangup")
		}
		if f.Revents&unix.POLLIN != 0 {
			m, err := unix.Read(int(f.Fd), buf)
			if errors.Is(err, unix.EAGAIN) {
				return nil, ErrAgain
			}
			return buf[:max(m, 0)], err
		}
	}
	return nil, ErrAgain
}

// Close ends the session in the kernel: the unit (and its pppN link), the channel, the socket.
func (k *Kernel) Close() {
	for _, fd := range []int{k.unit, k.ch, k.pppox} {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}
	k.unit, k.ch, k.pppox = -1, -1, -1
}

// DiscSocket is the discovery socket on link: EtherType 0x8863 only (CAP_NET_RAW).
type DiscSocket struct {
	fd, ifi int
}

// OpenDisc opens it.
func OpenDisc(link string) (*DiscSocket, error) {
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return nil, err
	}
	proto := int(htons(unix.ETH_P_PPP_DISC))
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return nil, err
	}
	tv := unix.NsecToTimeval(int64(pollWait))
	err = errors.Join(unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv),
		unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_PPP_DISC), Ifindex: ifi.Index}))
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &DiscSocket{fd: fd, ifi: ifi.Index}, nil
}

// Send sends a discovery packet to dst.
func (d *DiscSocket) Send(dst [6]byte, b []byte) error {
	ll := &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_PPP_DISC), Ifindex: d.ifi, Halen: 6}
	copy(ll.Addr[:], dst[:])
	return unix.Sendto(d.fd, b, 0, ll)
}

// Recv reads one discovery packet and its sender.
func (d *DiscSocket) Recv() ([]byte, [6]byte, error) {
	buf := make([]byte, 1600)
	n, from, err := unix.Recvfrom(d.fd, buf, 0)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
		return nil, [6]byte{}, ErrAgain
	}
	if err != nil {
		return nil, [6]byte{}, err
	}
	var src [6]byte
	if ll, ok := from.(*unix.SockaddrLinklayer); ok {
		copy(src[:], ll.Addr[:6])
	}
	return buf[:n], src, nil
}

// Close closes it.
func (d *DiscSocket) Close() error { return unix.Close(d.fd) }

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// Name is the pppN link's name.
func (k *Kernel) Name() string { return k.Link }
