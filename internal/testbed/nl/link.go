package nl

import (
	"encoding/binary"
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// vethInfoPeer is VETH_INFO_PEER (linux/veth.h: enum { VETH_INFO_UNSPEC, VETH_INFO_PEER }); the
// value is a struct ifinfomsg followed by the peer's attributes.
const vethInfoPeer = 1

// ifinfoLen is the size of struct ifinfomsg.
const ifinfoLen = 16

// ifinfo is struct ifinfomsg in the given byte order.
func ifinfo(order binary.ByteOrder, index int32, flags, change uint32) []byte {
	b := make([]byte, ifinfoLen)
	b[0] = unix.AF_UNSPEC
	order.PutUint32(b[4:], uint32(index)) // #nosec G115 -- the kernel's int ifi_index, written as its bits
	order.PutUint32(b[8:], flags)
	order.PutUint32(b[12:], change)
	return b
}

// End names one end of a new link: its name and MAC address (nil for the kernel's choice).
type End struct {
	Name string
	MAC  net.HardwareAddr
}

func (e End) attrs(b *Builder) {
	b.String(unix.IFLA_IFNAME, e.Name)
	if e.MAC != nil {
		b.Bytes(unix.IFLA_ADDRESS, e.MAC)
	}
}

// VethBody is the body of RTM_NEWLINK for a veth pair whose peer is made directly in the network
// namespace of peerNS (a descriptor of the calling process; -1 for the caller's namespace).
func VethBody(order binary.ByteOrder, end, peer End, peerNS int) ([]byte, error) {
	b := NewBuilder(order).Raw(ifinfo(order, 0, 0, 0))
	end.attrs(b)
	b.Nest(unix.IFLA_LINKINFO, true, func(b *Builder) {
		b.String(unix.IFLA_INFO_KIND, "veth")
		b.Nest(unix.IFLA_INFO_DATA, true, func(b *Builder) {
			b.Nest(vethInfoPeer, false, func(b *Builder) { vethPeer(b, order, peer, peerNS) })
		})
	})
	return b.Done()
}

// vethPeer is the value of VETH_INFO_PEER: a struct ifinfomsg, then the peer's attributes.
func vethPeer(b *Builder, order binary.ByteOrder, peer End, peerNS int) {
	b.Raw(ifinfo(order, 0, 0, 0))
	peer.attrs(b)
	if peerNS >= 0 {
		b.U32(unix.IFLA_NET_NS_FD, uint32(peerNS)) // #nosec G115 -- a descriptor is not negative here
	}
}

// KindBody is the body of RTM_NEWLINK for a link of a kind without peer (bridge, dummy).
func KindBody(order binary.ByteOrder, end End, kind string) ([]byte, error) {
	b := NewBuilder(order).Raw(ifinfo(order, 0, 0, 0))
	end.attrs(b)
	b.Nest(unix.IFLA_LINKINFO, true, func(b *Builder) { b.String(unix.IFLA_INFO_KIND, kind) })
	return b.Done()
}

// SetUpBody sets a link up or down.
func SetUpBody(order binary.ByteOrder, index int32, up bool) []byte {
	var flags uint32
	if up {
		flags = unix.IFF_UP
	}
	return ifinfo(order, index, flags, unix.IFF_UP)
}

// SetMasterBody enslaves a link to a master (a bridge); master 0 releases it.
func SetMasterBody(order binary.ByteOrder, index int32, master uint32) ([]byte, error) {
	return NewBuilder(order).Raw(ifinfo(order, index, 0, 0)).U32(unix.IFLA_MASTER, master).Done()
}

// MoveBody moves a link to another network namespace, by descriptor (fd >= 0) or by process.
func MoveBody(order binary.ByteOrder, index int32, fd int, pid int) ([]byte, error) {
	if fd < 0 && pid <= 0 {
		return nil, fmt.Errorf("nl: moving link %d: no descriptor and process id %d", index, pid)
	}
	b := NewBuilder(order).Raw(ifinfo(order, index, 0, 0))
	if fd >= 0 {
		b.U32(unix.IFLA_NET_NS_FD, uint32(fd)) // #nosec G115 -- checked not negative
	} else {
		b.U32(unix.IFLA_NET_NS_PID, uint32(pid)) // #nosec G115 -- checked positive above
	}
	return b.Done()
}

// GetLinkBody asks for one link by name.
func GetLinkBody(order binary.ByteOrder, name string) ([]byte, error) {
	return NewBuilder(order).Raw(ifinfo(order, 0, 0, 0)).String(unix.IFLA_IFNAME, name).Done()
}

// Stats are the first counters of struct rtnl_link_stats64 (linux/if_link.h).
type Stats struct {
	RxPackets, TxPackets, RxBytes, TxBytes uint64
}

// Link is what the test bed reads of a link.
type Link struct {
	Index      int32
	Name       string
	Flags      uint32
	Carrier    bool // IFLA_CARRIER; false also when the kernel did not say
	HasCarrier bool
	MAC        net.HardwareAddr
	Master     uint32
	Parent     int32 // IFLA_LINK: the link a VLAN or macvlan sits on (0: none)
	Kind       string
	Info       KindInfo
	Stats      Stats
	HasStats   bool
}

// Up reports IFF_UP.
func (l Link) Up() bool { return l.Flags&unix.IFF_UP != 0 }

// ParseLink reads an RTM_NEWLINK message body.
func ParseLink(order binary.ByteOrder, data []byte) (Link, error) {
	if len(data) < ifinfoLen {
		return Link{}, fmt.Errorf("%w: link message of %d bytes", errMalformed, len(data))
	}
	l := Link{Index: int32(order.Uint32(data[4:])), Flags: order.Uint32(data[8:])} // #nosec G115 -- the kernel's int
	attrs, err := ParseAttrs(order, data[ifinfoLen:])
	if err != nil {
		return Link{}, err
	}
	for _, a := range attrs {
		if err := l.set(order, a); err != nil {
			return Link{}, err
		}
	}
	return l, nil
}

func (l *Link) set(order binary.ByteOrder, a Attr) error {
	switch a.Type {
	case unix.IFLA_IFNAME:
		l.Name = a.String()
	case unix.IFLA_ADDRESS:
		l.MAC = net.HardwareAddr(append([]byte(nil), a.Value...))
	case unix.IFLA_CARRIER:
		l.HasCarrier = len(a.Value) == 1
		l.Carrier = l.HasCarrier && a.Value[0] == 1
	case unix.IFLA_MASTER:
		v, err := a.Uint32(order)
		l.Master = v
		return err
	case unix.IFLA_LINK:
		v, err := a.Uint32(order)
		l.Parent = int32(v) // #nosec G115 -- the kernel's int ifindex, read back as its bits
		return err
	case unix.IFLA_STATS64:
		return l.setStats(order, a.Value)
	case unix.IFLA_LINKINFO:
		return l.setInfo(order, a.Value)
	}
	return nil
}

func (l *Link) setStats(order binary.ByteOrder, v []byte) error {
	if len(v) < 32 {
		return fmt.Errorf("%w: IFLA_STATS64 of %d bytes", errMalformed, len(v))
	}
	l.Stats = Stats{
		RxPackets: order.Uint64(v[0:]), TxPackets: order.Uint64(v[8:]),
		RxBytes: order.Uint64(v[16:]), TxBytes: order.Uint64(v[24:]),
	}
	l.HasStats = true
	return nil
}

// AddVeth makes a veth pair; the peer goes into the namespace of peerNS (-1: this one).
func (c *Conn) AddVeth(end, peer End, peerNS int) error {
	body, err := VethBody(c.order, end, peer, peerNS)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, FlagCreate|FlagExcl, body)
	return wrap("adding veth "+end.Name, err)
}

// AddKind makes a link of a kind without peer (bridge, dummy).
func (c *Conn) AddKind(end End, kind string) error {
	body, err := KindBody(c.order, end, kind)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, FlagCreate|FlagExcl, body)
	return wrap("adding "+kind+" "+end.Name, err)
}

// LinkByName reads one link.
func (c *Conn) LinkByName(name string) (Link, error) {
	body, err := GetLinkBody(c.order, name)
	if err != nil {
		return Link{}, err
	}
	msgs, err := c.Do(unix.RTM_GETLINK, 0, body)
	if err != nil {
		return Link{}, wrap("reading link "+name, err)
	}
	for _, m := range msgs {
		if m.Type == unix.RTM_NEWLINK {
			return ParseLink(c.order, m.Data)
		}
	}
	return Link{}, fmt.Errorf("nl: no answer for link %s", name)
}

// Links reads every link of the namespace.
func (c *Conn) Links() ([]Link, error) {
	msgs, err := c.Dump(unix.RTM_GETLINK, ifinfo(c.order, 0, 0, 0))
	if err != nil {
		return nil, wrap("listing links", err)
	}
	var out []Link
	for _, m := range msgs {
		if m.Type != unix.RTM_NEWLINK {
			continue
		}
		l, err := ParseLink(c.order, m.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// SetUp sets a link up or down.
func (c *Conn) SetUp(index int32, up bool) error {
	_, err := c.Do(unix.RTM_NEWLINK, 0, SetUpBody(c.order, index, up))
	return wrap(fmt.Sprintf("setting link %d up=%v", index, up), err)
}

// SetMaster enslaves a link.
func (c *Conn) SetMaster(index int32, master uint32) error {
	body, err := SetMasterBody(c.order, index, master)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, 0, body)
	return wrap(fmt.Sprintf("setting the master of link %d", index), err)
}

// Move moves a link to another namespace, by descriptor (fd >= 0) or by process id.
func (c *Conn) Move(index int32, fd, pid int) error {
	body, err := MoveBody(c.order, index, fd, pid)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_SETLINK, 0, body)
	return wrap(fmt.Sprintf("moving link %d", index), err)
}

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("nl: %s: %w", what, err)
}
