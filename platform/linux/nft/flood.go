package nft

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// SEC-FLOOD: per-source meters (dynamic sets with a limit or a connection count), rate limits
// over a bound, and named counters read back for the status.

// Set is a per-source set of a table: keys are IPv4 (V6 false) or IPv6 source addresses.
// Timeout > 0 makes a meter set (entries expire, used by MeterOver); 0 a connection-count set
// (entries leave with their last connection, used by ConnOver).
type Set struct {
	Name    string
	V6      bool
	Timeout uint32 // seconds
	Size    uint32 // most entries (0: 65535)
}

// connlimit attributes and flag (nf_tables.h; not in x/sys).
const (
	nftaConnlimitCount = 1
	nftaConnlimitFlags = 2
	connlimitInv       = 1
)

// Key types of nft's set key (nft datatype ids).
const (
	typeIPv4Addr = 7
	typeIPv6Addr = 8
)

const defaultSetSize = 65535

func (e enc) setMessage(table string, s Set, id uint32) (nl.Message, error) {
	if !ValidName(s.Name) {
		return nl.Message{}, fmt.Errorf("set name %q", s.Name)
	}
	typ, n := uint32(typeIPv4Addr), uint32(4)
	if s.V6 {
		typ, n = typeIPv6Addr, 16
	}
	flags := uint32(unix.NFT_SET_EVAL)
	if s.Timeout > 0 {
		flags |= unix.NFT_SET_TIMEOUT
	}
	size := s.Size
	if size == 0 {
		size = defaultSetSize
	}
	b := nl.NewBuilder(e.order).Raw(nfgen(unix.NFPROTO_INET, 0))
	b.String(unix.NFTA_SET_TABLE, table).String(unix.NFTA_SET_NAME, s.Name)
	be32(b, unix.NFTA_SET_FLAGS, flags)
	be32(b, unix.NFTA_SET_KEY_TYPE, typ)
	be32(b, unix.NFTA_SET_KEY_LEN, n)
	be32(b, unix.NFTA_SET_ID, id)
	if s.Timeout > 0 {
		b.Bytes(unix.NFTA_SET_TIMEOUT, binary.BigEndian.AppendUint64(nil, uint64(s.Timeout)*1000))
	}
	b.Nest(unix.NFTA_SET_DESC, func(b *nl.Builder) { be32(b, unix.NFTA_SET_DESC_SIZE, size) })
	body, err := b.Done()
	if err != nil {
		return nl.Message{}, err
	}
	return nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWSET), Flags: nl.FlagCreate}, Data: body}, nil
}

// limit is a packet limit expression; over inverts it (matches above the rate).
func (e enc) limit(b *nl.Builder, rate uint32, burst uint16, over bool) {
	flags := uint32(0)
	if over {
		flags = unix.NFT_LIMIT_F_INV
	}
	e.expr(b, "limit", func(b *nl.Builder) {
		b.Bytes(unix.NFTA_LIMIT_RATE, binary.BigEndian.AppendUint64(nil, uint64(rate)))
		b.Bytes(unix.NFTA_LIMIT_UNIT, binary.BigEndian.AppendUint64(nil, 1))
		be32(b, unix.NFTA_LIMIT_BURST, uint32(burst))
		be32(b, unix.NFTA_LIMIT_TYPE, unix.NFT_LIMIT_PKTS)
		be32(b, unix.NFTA_LIMIT_FLAGS, flags)
	})
}

// flood encodes LimitOver, MeterOver and ConnOver.
func (e enc) flood(b *nl.Builder, m Match) {
	if m.Kind == LimitOver {
		e.limit(b, m.U32, m.U16, true)
		return
	}
	proto, off, n := uint8(unix.NFPROTO_IPV4), uint32(12), uint32(4)
	if m.U8 == 6 {
		proto, off, n = unix.NFPROTO_IPV6, 8, 16
	}
	e.meta(b, unix.NFT_META_NFPROTO)
	e.cmp(b, unix.NFT_CMP_EQ, []byte{proto})
	e.payload(b, unix.NFT_PAYLOAD_NETWORK_HEADER, off, n)
	e.expr(b, "dynset", func(b *nl.Builder) {
		b.String(unix.NFTA_DYNSET_SET_NAME, m.Name)
		be32(b, unix.NFTA_DYNSET_SREG_KEY, unix.NFT_REG_1)
		if m.Kind == MeterOver {
			be32(b, unix.NFTA_DYNSET_OP, unix.NFT_DYNSET_OP_UPDATE)
			b.Nest(unix.NFTA_DYNSET_EXPR, func(b *nl.Builder) { meterLimit(b, m) })
			return
		}
		be32(b, unix.NFTA_DYNSET_OP, unix.NFT_DYNSET_OP_ADD)
		b.Nest(unix.NFTA_DYNSET_EXPR, func(b *nl.Builder) {
			b.String(unix.NFTA_EXPR_NAME, "connlimit")
			b.Nest(unix.NFTA_EXPR_DATA, func(b *nl.Builder) {
				be32(b, nftaConnlimitCount, m.U32)
				be32(b, nftaConnlimitFlags, connlimitInv)
			})
		})
	})
}

// meterLimit is a meter's inner limit expression: over m.U32 packets a second, burst m.U16.
func meterLimit(b *nl.Builder, m Match) {
	b.String(unix.NFTA_EXPR_NAME, "limit")
	b.Nest(unix.NFTA_EXPR_DATA, func(b *nl.Builder) {
		b.Bytes(unix.NFTA_LIMIT_RATE, binary.BigEndian.AppendUint64(nil, uint64(m.U32)))
		b.Bytes(unix.NFTA_LIMIT_UNIT, binary.BigEndian.AppendUint64(nil, 1))
		be32(b, unix.NFTA_LIMIT_BURST, uint32(m.U16))
		be32(b, unix.NFTA_LIMIT_TYPE, unix.NFT_LIMIT_PKTS)
		be32(b, unix.NFTA_LIMIT_FLAGS, unix.NFT_LIMIT_F_INV)
	})
}

func validFlood(m Match) error {
	switch {
	case m.U32 == 0:
		return fmt.Errorf("flood rule with 0")
	case m.Kind != LimitOver && (m.U8 != 4 && m.U8 != 6 || !ValidName(m.Name)):
		return fmt.Errorf("meter %q family %d", m.Name, m.U8)
	case m.Kind != ConnOver && m.U16 == 0:
		return fmt.Errorf("burst 0")
	}
	return nil
}

// validSets: a meter names a set of the table with the matching family and kind.
func validSets(sets []Set, r Rule) error {
	for _, m := range r.Match {
		if m.Kind != MeterOver && m.Kind != ConnOver {
			continue
		}
		ok := false
		for _, s := range sets {
			ok = ok || s.Name == m.Name && s.V6 == (m.U8 == 6) && (s.Timeout > 0) == (m.Kind == MeterOver)
		}
		if !ok {
			return fmt.Errorf("meter %q has no fitting set", m.Name)
		}
	}
	return nil
}

func setText(s Set) string {
	typ, flags := "ipv4_addr", "dynamic"
	if s.V6 {
		typ = "ipv6_addr"
	}
	if s.Timeout > 0 {
		flags += ",timeout; timeout " + fmt.Sprint(s.Timeout) + "s"
	}
	size := s.Size
	if size == 0 {
		size = defaultSetSize
	}
	return fmt.Sprintf("set %s { type %s; size %d; flags %s; }", s.Name, typ, size, flags)
}

func floodText(m Match) string {
	ip := "ip"
	if m.U8 == 6 {
		ip = "ip6"
	}
	switch m.Kind {
	case LimitOver:
		return fmt.Sprintf("limit rate over %d/second burst %d packets", m.U32, m.U16)
	case MeterOver:
		return fmt.Sprintf("update @%s { %s saddr limit rate over %d/second burst %d packets }", m.Name, ip, m.U32, m.U16)
	}
	return fmt.Sprintf("add @%s { %s saddr ct count over %d }", m.Name, ip, m.U32)
}

// normalize makes a dumped or encoded expression comparable: a counter's values change, and a
// dynset's inner expression is a nest the generic flattening writes as bytes.
func normalize(name string, data nl.Attr) (string, bool, error) {
	switch name {
	case "counter":
		return "counter", true, nil
	case "dynset":
	default:
		return "", false, nil
	}
	attrs, err := data.Attrs()
	if err != nil {
		return "", true, err
	}
	var parts []string
	for _, a := range attrs {
		switch a.Type {
		case unix.NFTA_DYNSET_SET_ID, unix.NFTA_DYNSET_FLAGS:
			continue // the batch's id; a zero flags attribute the kernel may add
		case unix.NFTA_DYNSET_TIMEOUT:
			if binary.BigEndian.Uint64(append(make([]byte, 8-min(len(a.Data), 8)), a.Data...)) == 0 {
				continue // the kernel dumps 0: the set's own timeout holds
			}
		case unix.NFTA_DYNSET_EXPR:
			in, err := dynsetExpr(a.Data)
			if err != nil {
				return "", true, err
			}
			parts = append(parts, fmt.Sprintf("%d=%s", a.Type, in))
		default:
			parts = append(parts, fmt.Sprintf("%d=%x", a.Type, a.Data))
		}
	}
	return "dynset{" + strings.Join(sortedCopy(parts), ",") + "}", true, nil
}

// dynsetExpr is a dynset's inner expression as text: its name, then its flattened data.
func dynsetExpr(data []byte) (string, error) {
	inner, err := nl.ParseAttrs(binary.NativeEndian, data)
	if err != nil {
		return "", err
	}
	var in []string
	for _, x := range inner {
		if x.Type == unix.NFTA_EXPR_NAME {
			in = append(in, x.String())
		}
		if x.Type != unix.NFTA_EXPR_DATA {
			continue
		}
		f, err := flatten(x, nil, 2)
		if err != nil {
			return "", err
		}
		in = append(in, f)
	}
	return strings.Join(in, ""), nil
}

// Counts are one counter's values.
type Counts struct{ Packets, Bytes uint64 }

// Counters reads the named counters of table t (SEC-FLOOD status): the rule comment is the name.
func (c *Conn) Counters(ctx context.Context, table string) (map[string]Counts, error) {
	if !strings.HasPrefix(table, Prefix) {
		return nil, refuse("firewall counters", "not an NMB table: "+table)
	}
	b, _ := nl.NewBuilder(c.enc.order).Raw(nfgen(unix.NFPROTO_INET, 0)).String(unix.NFTA_RULE_TABLE, table).Done()
	msgs, err := c.c.Execute(ctx, "firewall counters", nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_GETRULE), Flags: nl.FlagDump}, Data: b})
	if err != nil {
		return nil, err
	}
	out := map[string]Counts{}
	for _, m := range msgs {
		name, n, ok, err := counterOf(c.enc.order, m)
		if err != nil {
			return nil, err
		}
		if ok {
			v := out[name]
			v.Packets += n.Packets
			v.Bytes += n.Bytes
			out[name] = v
		}
	}
	return out, nil
}

func counterOf(order binary.ByteOrder, m nl.Message) (string, Counts, bool, error) {
	if len(m.Data) < 4 {
		return "", Counts{}, false, errors.New("nft: short rule message")
	}
	attrs, err := nl.ParseAttrs(order, m.Data[4:])
	if err != nil {
		return "", Counts{}, false, err
	}
	ud, ok := nl.Find(attrs, unix.NFTA_RULE_USERDATA)
	if !ok || len(ud.Data) < 3 || ud.Data[0] != 0 {
		return "", Counts{}, false, nil
	}
	name := strings.TrimRight(string(ud.Data[2:min(len(ud.Data), 2+int(ud.Data[1]))]), "\x00")
	ex, ok := nl.Find(attrs, unix.NFTA_RULE_EXPRESSIONS)
	if !ok {
		return "", Counts{}, false, nil
	}
	elems, err := nl.ParseAttrs(order, ex.Data)
	if err != nil {
		return "", Counts{}, false, err
	}
	for _, el := range elems {
		c, found, err := exprCounter(el)
		if err != nil {
			return "", Counts{}, false, err
		}
		if found {
			return name, c, true, nil
		}
	}
	return "", Counts{}, false, nil
}

// exprCounter reads one rule expression: found is true when it is a counter with its data.
func exprCounter(el nl.Attr) (Counts, bool, error) {
	ea, err := el.Attrs()
	if err != nil {
		return Counts{}, false, err
	}
	if n, ok := nl.Find(ea, unix.NFTA_EXPR_NAME); !ok || n.String() != "counter" {
		return Counts{}, false, nil
	}
	d, ok := nl.Find(ea, unix.NFTA_EXPR_DATA)
	if !ok {
		return Counts{}, false, nil
	}
	da, err := d.Attrs()
	if err != nil {
		return Counts{}, false, err
	}
	var c Counts
	if p, ok := nl.Find(da, unix.NFTA_COUNTER_PACKETS); ok && len(p.Data) == 8 {
		c.Packets = binary.BigEndian.Uint64(p.Data)
	}
	if p, ok := nl.Find(da, unix.NFTA_COUNTER_BYTES); ok && len(p.Data) == 8 {
		c.Bytes = binary.BigEndian.Uint64(p.Data)
	}
	return c, true, nil
}
