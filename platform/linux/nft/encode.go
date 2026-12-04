package nft

import (
	"encoding/binary"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// attrTableUserdata is NFTA_TABLE_USERDATA (nf_tables.h; not in x/sys).
const attrTableUserdata = 6

// nfgen is struct nfgenmsg: family, version, resource id in network order.
func nfgen(fam uint8, res uint16) []byte {
	return binary.BigEndian.AppendUint16([]byte{fam, unix.NFNETLINK_V0}, res)
}

func msgType(m uint16) uint16 { return unix.NFNL_SUBSYS_NFTABLES<<8 | m }

// enc writes expressions in the byte order of the host (register data of meta, ct and fib).
type enc struct{ order binary.ByteOrder }

func (e enc) expr(b *nl.Builder, name string, data func(*nl.Builder)) {
	b.Nest(unix.NFTA_LIST_ELEM, func(b *nl.Builder) {
		b.String(unix.NFTA_EXPR_NAME, name)
		b.Nest(unix.NFTA_EXPR_DATA, data)
	})
}

func be32(b *nl.Builder, typ uint16, v uint32) { b.BigEndian32(typ, v) }

func (e enc) meta(b *nl.Builder, key uint32) {
	e.expr(b, "meta", func(b *nl.Builder) {
		be32(b, unix.NFTA_META_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_META_KEY, key)
	})
}

func (e enc) cmp(b *nl.Builder, op uint32, v []byte) {
	e.expr(b, "cmp", func(b *nl.Builder) {
		be32(b, unix.NFTA_CMP_SREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_CMP_OP, op)
		b.Nest(unix.NFTA_CMP_DATA, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, v) })
	})
}

func (e enc) payload(b *nl.Builder, base, off, n uint32) {
	e.expr(b, "payload", func(b *nl.Builder) {
		be32(b, unix.NFTA_PAYLOAD_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_PAYLOAD_BASE, base)
		be32(b, unix.NFTA_PAYLOAD_OFFSET, off)
		be32(b, unix.NFTA_PAYLOAD_LEN, n)
	})
}

// mask is "reg1 & mask != 0": bitwise then cmp, as nft encodes a flag match.
func (e enc) mask(b *nl.Builder, m []byte) {
	e.expr(b, "bitwise", func(b *nl.Builder) {
		be32(b, unix.NFTA_BITWISE_SREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_BITWISE_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_BITWISE_LEN, uint32(len(m))) // #nosec G115 -- 1 to 4 bytes
		b.Nest(unix.NFTA_BITWISE_MASK, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, m) })
		b.Nest(unix.NFTA_BITWISE_XOR, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, make([]byte, len(m))) })
		be32(b, nftaBitwiseOp, 0) // NFT_BITWISE_BOOL (MASK_XOR on newer headers): the kernel dumps it
	})
	e.cmp(b, unix.NFT_CMP_NEQ, make([]byte, len(m)))
}

func (e enc) host32(v uint32) []byte {
	b := make([]byte, 4)
	e.order.PutUint32(b, v)
	return b
}

func (e enc) host16(v uint16) []byte {
	b := make([]byte, 2)
	e.order.PutUint16(b, v)
	return b
}

// Verdict codes (linux/netfilter.h; not in x/sys).
const (
	nfDrop   = 0
	nfAccept = 1
)

func cmpOp(neg bool) uint32 {
	if neg {
		return unix.NFT_CMP_NEQ
	}
	return unix.NFT_CMP_EQ
}

func ifname(s string) []byte {
	b := make([]byte, ifNameSize)
	copy(b, s)
	return b
}

// match encodes one condition (brief N-02 5.7.2).
func (e enc) match(b *nl.Builder, m Match) {
	switch m.Kind {
	case Iif, Oif:
		key := uint32(unix.NFT_META_IIFNAME)
		if m.Kind == Oif {
			key = unix.NFT_META_OIFNAME
		}
		e.meta(b, key)
		e.cmp(b, cmpOp(m.Neg), ifname(m.Name))
	case NfProto, L4Proto:
		key := uint32(unix.NFT_META_NFPROTO)
		if m.Kind == L4Proto {
			key = unix.NFT_META_L4PROTO
		}
		e.meta(b, key)
		e.cmp(b, unix.NFT_CMP_EQ, []byte{m.U8})
	case SPort, DPort:
		off := uint32(0)
		if m.Kind == DPort {
			off = 2
		}
		e.payload(b, unix.NFT_PAYLOAD_TRANSPORT_HEADER, off, 2)
		e.cmp(b, unix.NFT_CMP_EQ, binary.BigEndian.AppendUint16(nil, m.U16))
	default:
		e.match2(b, m)
	}
}

func (e enc) match2(b *nl.Builder, m Match) {
	switch m.Kind {
	case ICMPType, ICMPv6Type:
		proto := uint8(unix.IPPROTO_ICMP)
		if m.Kind == ICMPv6Type {
			proto = unix.IPPROTO_ICMPV6
		}
		e.meta(b, unix.NFT_META_L4PROTO)
		e.cmp(b, unix.NFT_CMP_EQ, []byte{proto})
		e.payload(b, unix.NFT_PAYLOAD_TRANSPORT_HEADER, 0, 1)
		e.cmp(b, unix.NFT_CMP_EQ, []byte{m.U8})
	case CtState, CtStatus:
		key := uint32(unix.NFT_CT_STATE)
		if m.Kind == CtStatus {
			key = unix.NFT_CT_STATUS
		}
		e.expr(b, "ct", func(b *nl.Builder) {
			be32(b, unix.NFTA_CT_DREG, unix.NFT_REG_1)
			be32(b, unix.NFTA_CT_KEY, key)
		})
		e.mask(b, e.host32(m.U32))
	case TCPSyn:
		e.meta(b, unix.NFT_META_L4PROTO)
		e.cmp(b, unix.NFT_CMP_EQ, []byte{unix.IPPROTO_TCP})
		e.payload(b, unix.NFT_PAYLOAD_TRANSPORT_HEADER, 13, 1)
		e.mask(b, []byte{0x02})
	default:
		e.match3(b, m)
	}
}

// daddr is "meta nfproto F; ip(6) daddr & mask ==/!= net" (nft's form of a prefix match;
// a full-length prefix has no bitwise).
func (e enc) daddr(b *nl.Builder, m Match) {
	p := m.Net.Masked()
	proto, off := uint8(unix.NFPROTO_IPV6), uint32(24)
	if p.Addr().Is4() {
		proto, off = unix.NFPROTO_IPV4, 16
	}
	addr := p.Addr().AsSlice()
	n := uint32(len(addr)) // #nosec G115 -- 4 or 16
	e.meta(b, unix.NFT_META_NFPROTO)
	e.cmp(b, unix.NFT_CMP_EQ, []byte{proto})
	e.payload(b, unix.NFT_PAYLOAD_NETWORK_HEADER, off, n)
	if p.Bits() < len(addr)*8 {
		mask := make([]byte, len(addr))
		for i := range p.Bits() {
			mask[i/8] |= 0x80 >> (i % 8)
		}
		e.expr(b, "bitwise", func(b *nl.Builder) {
			be32(b, unix.NFTA_BITWISE_SREG, unix.NFT_REG_1)
			be32(b, unix.NFTA_BITWISE_DREG, unix.NFT_REG_1)
			be32(b, unix.NFTA_BITWISE_LEN, n)
			b.Nest(unix.NFTA_BITWISE_MASK, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, mask) })
			b.Nest(unix.NFTA_BITWISE_XOR, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, make([]byte, len(addr))) })
			be32(b, nftaBitwiseOp, 0)
		})
	}
	e.cmp(b, cmpOp(m.Neg), addr)
}

func (e enc) match3(b *nl.Builder, m Match) {
	switch m.Kind {
	case Daddr:
		e.daddr(b, m)
	case FibDaddr:
		e.fib(b, unix.NFTA_FIB_F_DADDR|unix.NFTA_FIB_F_IIF, unix.NFT_FIB_RESULT_ADDRTYPE)
		e.cmp(b, cmpOp(m.Neg), e.host32(m.U32))
	case FibSaddr:
		e.fib(b, unix.NFTA_FIB_F_SADDR|unix.NFTA_FIB_F_IIF|unix.NFTA_FIB_F_PRESENT, unix.NFT_FIB_RESULT_OIF)
		e.cmp(b, unix.NFT_CMP_EQ, []byte{0})
	case EtherSaddr:
		e.meta(b, unix.NFT_META_IIFTYPE)
		e.cmp(b, unix.NFT_CMP_EQ, e.host16(unix.ARPHRD_ETHER))
		e.payload(b, unix.NFT_PAYLOAD_LL_HEADER, 6, 6)
		e.cmp(b, cmpOp(m.Neg), m.MAC[:])
	case LimitOver, MeterOver, ConnOver:
		e.flood(b, m)
	case Limit:
		e.expr(b, "limit", func(b *nl.Builder) {
			b.Bytes(unix.NFTA_LIMIT_RATE, binary.BigEndian.AppendUint64(nil, uint64(m.U32)))
			b.Bytes(unix.NFTA_LIMIT_UNIT, binary.BigEndian.AppendUint64(nil, 1))
			be32(b, unix.NFTA_LIMIT_BURST, 5)
			be32(b, unix.NFTA_LIMIT_TYPE, unix.NFT_LIMIT_PKTS)
			be32(b, unix.NFTA_LIMIT_FLAGS, 0)
		})
	}
}

func (e enc) fib(b *nl.Builder, flags, result uint32) {
	e.expr(b, "fib", func(b *nl.Builder) {
		be32(b, unix.NFTA_FIB_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_FIB_RESULT, result)
		be32(b, unix.NFTA_FIB_FLAGS, flags)
	})
}

// stmt encodes the rule's statement.
func (e enc) stmt(b *nl.Builder, s string) {
	switch s {
	case Accept:
		e.verdict(b, nfAccept)
	case Drop:
		e.verdict(b, nfDrop)
	case Masquerade:
		e.expr(b, "masq", func(*nl.Builder) {})
	case ClampMSS:
		e.clampMSS(b)
	}
}

// dnat is "dnat ip to A:P": the address into register 1, the port (network order) into
// register 2, then nat with both ranges' minimum and maximum on those registers. The flags are
// what the kernel sets for them (NF_NAT_RANGE_MAP_IPS | NF_NAT_RANGE_PROTO_SPECIFIED) and dumps.
func (e enc) dnat(b *nl.Builder, r Rule) {
	e.immediate(b, unix.NFT_REG_1, r.To[:])
	e.immediate(b, unix.NFT_REG_2, binary.BigEndian.AppendUint16(nil, r.ToPort))
	e.expr(b, "nat", func(b *nl.Builder) {
		be32(b, unix.NFTA_NAT_TYPE, unix.NFT_NAT_DNAT)
		be32(b, unix.NFTA_NAT_FAMILY, unix.NFPROTO_IPV4)
		be32(b, unix.NFTA_NAT_REG_ADDR_MIN, unix.NFT_REG_1)
		be32(b, unix.NFTA_NAT_REG_ADDR_MAX, unix.NFT_REG_1)
		be32(b, unix.NFTA_NAT_REG_PROTO_MIN, unix.NFT_REG_2)
		be32(b, unix.NFTA_NAT_REG_PROTO_MAX, unix.NFT_REG_2)
		be32(b, unix.NFTA_NAT_FLAGS, natMapIPs|natProtoSpecified)
	})
}

// NAT range flags (linux/netfilter/nf_nat.h; not in x/sys).
const (
	natMapIPs         = 1
	natProtoSpecified = 2
)

func (e enc) immediate(b *nl.Builder, reg uint32, v []byte) {
	e.expr(b, "immediate", func(b *nl.Builder) {
		be32(b, unix.NFTA_IMMEDIATE_DREG, reg)
		b.Nest(unix.NFTA_IMMEDIATE_DATA, func(b *nl.Builder) { b.Bytes(unix.NFTA_DATA_VALUE, v) })
	})
}

func (e enc) verdict(b *nl.Builder, code uint32) {
	e.expr(b, "immediate", func(b *nl.Builder) {
		be32(b, unix.NFTA_IMMEDIATE_DREG, unix.NFT_REG_VERDICT)
		b.Nest(unix.NFTA_IMMEDIATE_DATA, func(b *nl.Builder) {
			b.Nest(unix.NFTA_DATA_VERDICT, func(b *nl.Builder) { be32(b, unix.NFTA_VERDICT_CODE, code) })
		})
	})
}

// clampMSS is "tcp option maxseg size set rt mtu": rt, byteorder, exthdr write.
func (e enc) clampMSS(b *nl.Builder) {
	e.expr(b, "rt", func(b *nl.Builder) {
		be32(b, unix.NFTA_RT_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_RT_KEY, unix.NFT_RT_TCPMSS)
	})
	e.expr(b, "byteorder", func(b *nl.Builder) {
		be32(b, unix.NFTA_BYTEORDER_SREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_BYTEORDER_DREG, unix.NFT_REG_1)
		be32(b, unix.NFTA_BYTEORDER_OP, unix.NFT_BYTEORDER_HTON)
		be32(b, unix.NFTA_BYTEORDER_LEN, 2)
		be32(b, unix.NFTA_BYTEORDER_SIZE, 2)
	})
	e.expr(b, "exthdr", func(b *nl.Builder) {
		be32(b, unix.NFTA_EXTHDR_SREG, unix.NFT_REG_1)
		b.Uint8(unix.NFTA_EXTHDR_TYPE, 2) // TCPOPT_MAXSEG
		be32(b, unix.NFTA_EXTHDR_OFFSET, 2)
		be32(b, unix.NFTA_EXTHDR_LEN, 2)
		be32(b, unix.NFTA_EXTHDR_OP, unix.NFT_EXTHDR_OP_TCPOPT)
	})
}

// ruleExprs is the NFTA_RULE_EXPRESSIONS payload of a rule.
func (e enc) ruleExprs(r Rule) ([]byte, error) {
	b := nl.NewBuilder(e.order)
	for _, m := range r.Match {
		e.match(b, m)
	}
	if r.Counter != "" {
		e.expr(b, "counter", func(b *nl.Builder) {
			b.Bytes(unix.NFTA_COUNTER_BYTES, make([]byte, 8))
			b.Bytes(unix.NFTA_COUNTER_PACKETS, make([]byte, 8))
		})
	}
	if r.Stmt == DNAT {
		e.dnat(b, r)
	} else {
		e.stmt(b, r.Stmt)
	}
	return b.Done()
}

// tableMessages are the batch messages that replace table t: create (so the delete never
// fails), delete, create with its comment, its chains and rules (N02-R05: one batch).
func (e enc) tableMessages(t Table) ([]nl.Message, error) {
	if err := validTable(t); err != nil {
		return nil, err
	}
	name := func() *nl.Builder {
		return nl.NewBuilder(e.order).Raw(nfgen(unix.NFPROTO_INET, 0)).String(unix.NFTA_TABLE_NAME, t.Name)
	}
	plain, _ := name().Done()
	full, err := name().Bytes(attrTableUserdata, userdata(t.Comment)).Done()
	if err != nil {
		return nil, err
	}
	out := []nl.Message{
		{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWTABLE), Flags: nl.FlagCreate}, Data: plain},
		{Header: nl.Header{Type: msgType(unix.NFT_MSG_DELTABLE)}, Data: plain},
		{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWTABLE), Flags: nl.FlagCreate}, Data: full},
	}
	for i, st := range t.Sets {
		m, err := e.setMessage(t.Name, st, uint32(i+1)) // #nosec G115 -- a few sets
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for _, c := range t.Chains {
		ms, err := e.chainMessages(t.Name, c)
		if err != nil {
			return nil, err
		}
		out = append(out, ms...)
	}
	return out, nil
}

// userdata is nft's comment TLV (libnftnl udata: type 0 comment, length with the NUL).
func userdata(comment string) []byte {
	if comment == "" {
		return nil
	}
	return append(append([]byte{0, byte(len(comment) + 1)}, comment...), 0) // #nosec G115 -- comments are short constants
}

func (e enc) chainMessages(table string, c Chain) ([]nl.Message, error) {
	b := nl.NewBuilder(e.order).Raw(nfgen(unix.NFPROTO_INET, 0))
	b.String(unix.NFTA_CHAIN_TABLE, table).String(unix.NFTA_CHAIN_NAME, c.Name)
	b.Nest(unix.NFTA_CHAIN_HOOK, func(b *nl.Builder) {
		be32(b, unix.NFTA_HOOK_HOOKNUM, c.Hook)
		be32(b, unix.NFTA_HOOK_PRIORITY, uint32(c.Priority)) // #nosec G115 -- the kernel reads a signed be32
	})
	be32(b, unix.NFTA_CHAIN_POLICY, nfAccept)
	b.String(unix.NFTA_CHAIN_TYPE, c.Type)
	body, err := b.Done()
	if err != nil {
		return nil, err
	}
	out := []nl.Message{{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWCHAIN), Flags: nl.FlagCreate}, Data: body}}
	for _, r := range c.Rules {
		ex, err := e.ruleExprs(r)
		if err != nil {
			return nil, err
		}
		rb := nl.NewBuilder(e.order).Raw(nfgen(unix.NFPROTO_INET, 0))
		rb.String(unix.NFTA_RULE_TABLE, table).String(unix.NFTA_RULE_CHAIN, c.Name)
		rb.Bytes(unix.NFTA_RULE_EXPRESSIONS|nlNested, ex)
		if r.Counter != "" {
			rb.Bytes(unix.NFTA_RULE_USERDATA, userdata(r.Counter))
		}
		body, err := rb.Done()
		if err != nil {
			return nil, err
		}
		out = append(out, nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWRULE), Flags: nl.FlagCreate | unix.NLM_F_APPEND}, Data: body})
	}
	return out, nil
}

// nftaBitwiseOp is NFTA_BITWISE_OP (nf_tables.h, 5.6).
const nftaBitwiseOp = 6

// nlNested is NLA_F_NESTED.
const nlNested = unix.NLA_F_NESTED
