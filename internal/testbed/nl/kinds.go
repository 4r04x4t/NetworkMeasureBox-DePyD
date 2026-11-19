package nl

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/unix"
)

// Link kinds that sit on a parent link or carry data of their own (brief F-06 5.4.3: bridge with
// optional VLAN filtering, dummy, 802.1Q VLAN, macvlan). Attribute numbers are those of
// linux/if_link.h (linux-libc-dev 6.8.0: the bridge, VLAN and MACVLAN sections), as x/sys/unix
// names them; the macvlan modes are enum macvlan_mode of the same header, which x/sys does not name.

// Macvlan modes (enum macvlan_mode).
const (
	MacvlanPrivate  uint32 = 1
	MacvlanVEPA     uint32 = 2
	MacvlanBridge   uint32 = 4
	MacvlanPassthru uint32 = 8
)

// maxVLANID is the largest usable 802.1Q VLAN id (0 is "no VLAN", 4095 is reserved).
const maxVLANID = 4094

// KindInfo is the kind-specific data the test bed reads back (IFLA_INFO_DATA).
type KindInfo struct {
	VlanID        uint16 // kind vlan
	MacvlanMode   uint32 // kind macvlan
	VlanFiltering bool   // kind bridge
}

// childBody is RTM_NEWLINK for a link of a kind on a parent link (IFLA_LINK) with its data.
func childBody(order binary.ByteOrder, end End, parent int32, kind string, data func(*Builder)) ([]byte, error) {
	if parent <= 0 {
		return nil, fmt.Errorf("nl: %s %s needs a parent link, got index %d", kind, end.Name, parent)
	}
	b := NewBuilder(order).Raw(ifinfo(order, 0, 0, 0))
	end.attrs(b)
	b.U32(unix.IFLA_LINK, uint32(parent)) // #nosec G115 -- checked positive above
	b.Nest(unix.IFLA_LINKINFO, true, func(b *Builder) {
		b.String(unix.IFLA_INFO_KIND, kind)
		b.Nest(unix.IFLA_INFO_DATA, true, data)
	})
	return b.Done()
}

// VlanBody is RTM_NEWLINK for an 802.1Q VLAN link with the id on the parent link.
func VlanBody(order binary.ByteOrder, end End, parent int32, id uint16) ([]byte, error) {
	if id == 0 || id > maxVLANID {
		return nil, fmt.Errorf("nl: VLAN id %d is outside 1-%d", id, maxVLANID)
	}
	return childBody(order, end, parent, "vlan", func(b *Builder) { b.U16(unix.IFLA_VLAN_ID, id) })
}

// MacvlanBody is RTM_NEWLINK for a macvlan link in the mode on the parent link.
func MacvlanBody(order binary.ByteOrder, end End, parent int32, mode uint32) ([]byte, error) {
	switch mode {
	case MacvlanPrivate, MacvlanVEPA, MacvlanBridge, MacvlanPassthru:
	default:
		return nil, fmt.Errorf("nl: macvlan mode %d is not private, vepa, bridge or passthru", mode)
	}
	return childBody(order, end, parent, "macvlan", func(b *Builder) { b.U32(unix.IFLA_MACVLAN_MODE, mode) })
}

// BridgeBody is RTM_NEWLINK for a bridge, with VLAN filtering on or off (IFLA_BR_VLAN_FILTERING).
func BridgeBody(order binary.ByteOrder, end End, vlanFiltering bool) ([]byte, error) {
	var on uint8
	if vlanFiltering {
		on = 1
	}
	b := NewBuilder(order).Raw(ifinfo(order, 0, 0, 0))
	end.attrs(b)
	b.Nest(unix.IFLA_LINKINFO, true, func(b *Builder) {
		b.String(unix.IFLA_INFO_KIND, "bridge")
		b.Nest(unix.IFLA_INFO_DATA, true, func(b *Builder) { b.U8(unix.IFLA_BR_VLAN_FILTERING, on) })
	})
	return b.Done()
}

// setInfo reads IFLA_LINKINFO: the kind, and the data of the kinds above.
func (l *Link) setInfo(order binary.ByteOrder, v []byte) error {
	inner, err := ParseAttrs(order, v)
	if err != nil {
		return err
	}
	if k, ok := Find(inner, unix.IFLA_INFO_KIND); ok {
		l.Kind = k.String()
	}
	d, ok := Find(inner, unix.IFLA_INFO_DATA)
	if !ok {
		return nil
	}
	data, err := ParseAttrs(order, d.Value)
	if err != nil {
		return err
	}
	return l.Info.set(order, l.Kind, data)
}

func (k *KindInfo) set(order binary.ByteOrder, kind string, data []Attr) error {
	switch kind {
	case "vlan":
		if a, ok := Find(data, unix.IFLA_VLAN_ID); ok {
			if len(a.Value) != 2 {
				return fmt.Errorf("%w: IFLA_VLAN_ID of %d bytes", errMalformed, len(a.Value))
			}
			k.VlanID = order.Uint16(a.Value)
		}
	case "macvlan":
		if a, ok := Find(data, unix.IFLA_MACVLAN_MODE); ok {
			v, err := a.Uint32(order)
			k.MacvlanMode = v
			return err
		}
	case "bridge":
		if a, ok := Find(data, unix.IFLA_BR_VLAN_FILTERING); ok {
			k.VlanFiltering = len(a.Value) == 1 && a.Value[0] != 0
		}
	}
	return nil
}

// AddVlan makes an 802.1Q VLAN link with the id on the parent link.
func (c *Conn) AddVlan(end End, parent int32, id uint16) error {
	body, err := VlanBody(c.order, end, parent, id)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, FlagCreate|FlagExcl, body)
	return wrap(fmt.Sprintf("adding vlan %s (id %d)", end.Name, id), err)
}

// AddMacvlan makes a macvlan link in the mode on the parent link.
func (c *Conn) AddMacvlan(end End, parent int32, mode uint32) error {
	body, err := MacvlanBody(c.order, end, parent, mode)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, FlagCreate|FlagExcl, body)
	return wrap("adding macvlan "+end.Name, err)
}

// AddBridge makes a bridge, with VLAN filtering on or off.
func (c *Conn) AddBridge(end End, vlanFiltering bool) error {
	body, err := BridgeBody(c.order, end, vlanFiltering)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWLINK, FlagCreate|FlagExcl, body)
	return wrap("adding bridge "+end.Name, err)
}
