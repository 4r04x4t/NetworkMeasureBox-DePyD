package nl

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/reserved"
)

// FuzzNetlinkReply (brief F-06 section 6, REQ-RM-1078): whatever a reply holds, the readers
// return an error or a value, never a panic, and never read past the data.
func FuzzNetlinkReply(f *testing.F) {
	order := binary.LittleEndian
	link, _ := GetLinkBody(order, "v0")
	route, _ := RouteBody(order, Route{Dst: netip.PrefixFrom(reserved.IPv4(reserved.BlockInternet, 0+1), 32), Via: reserved.IPv4(reserved.BlockBoxWAN, 2)})
	veth, _ := VethBody(order, End{Name: "v0"}, End{Name: "v1"}, 5)
	for _, body := range [][]byte{link, route, veth} {
		f.Add(Encode(order, Message{Type: unix.RTM_NEWLINK, Data: body}))
	}
	f.Add(Encode(order, Message{Type: msgError, Flags: flagAckTLVs, Data: make([]byte, 24)}))
	// An echoed length near 2 GiB (the 32-bit overflow of TestExtAckEchoedLengthNear2GiB).
	f.Add(errorMessage(order, 1, -1, flagAckTLVs, 0x7ffffffe))
	vlan, _ := VlanBody(order, End{Name: "v0.7"}, 2, 7)
	f.Add(Encode(order, Message{Type: unix.RTM_NEWLINK, Data: vlan}))
	f.Add([]byte{0xff, 0xff, 0xff, 0x7f})
	f.Fuzz(func(t *testing.T, data []byte) {
		msgs, err := ParseMessages(order, data)
		if err != nil {
			return
		}
		for _, m := range msgs {
			readAll(order, m)
		}
	})
}

func readAll(order binary.ByteOrder, m Message) {
	_, _ = ParseLink(order, m.Data)
	_, _ = ParseRoute(order, m.Data)
	_ = parseError(order, m.Flags, m.Data)
	attrs, err := ParseAttrs(order, m.Data)
	if err != nil {
		return
	}
	for _, a := range attrs {
		_ = a.String()
		_, _ = a.Uint32(order)
	}
}
