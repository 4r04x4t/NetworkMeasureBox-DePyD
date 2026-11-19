package nl

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/unix"
)

// Verdicts (linux/netfilter.h: NF_DROP 0, NF_ACCEPT 1; x/sys has no names for them).
const (
	VerdictDrop   uint32 = 0
	VerdictAccept uint32 = 1
)

// ifNameSize is IFNAMSIZ: meta iifname loads that many bytes, NUL padded.
const ifNameSize = 16

// NftRule is one rule of the small vocabulary the test bed needs (brief F-06 6.2 REQ-RM-1464:
// a sample rule set, not N-02's): optional input link name, layer-4 protocol and destination
// port, then a verdict.
type NftRule struct {
	IifName string // "" matches any link
	L4Proto uint8  // 0 matches any protocol (unix.IPPROTO_TCP, IPPROTO_UDP, IPPROTO_ICMP, ...)
	DPort   uint16 // 0 matches any port; needs L4Proto TCP or UDP
	Verdict uint32
	Reject  bool // instead of Verdict: answer with a TCP reset (TCP) or ICMP port unreachable
}

// NftChain is a base chain with its rules.
type NftChain struct {
	Name     string
	Hook     uint32 // unix.NF_INET_LOCAL_IN, ...
	Priority int32
	Policy   uint32
	Rules    []NftRule
}

// NftTable is a table of the inet family (or another family) with its base chains.
type NftTable struct {
	Family uint8 // unix.NFPROTO_INET, ...
	Name   string
	Chains []NftChain
}

// nfgen is struct nfgenmsg: family, version, resource id in network order.
func nfgen(fam uint8, resID uint16) []byte {
	return binary.BigEndian.AppendUint16([]byte{fam, unix.NFNETLINK_V0}, resID)
}

func nftType(msg uint16) uint16 { return unix.NFNL_SUBSYS_NFTABLES<<8 | msg }

// NftMessages are the messages of one transaction that makes the table, its chains and rules;
// the caller wraps them in a batch.
func NftMessages(order binary.ByteOrder, t NftTable) ([]Message, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	body, err := NewBuilder(order).Raw(nfgen(t.Family, 0)).String(unix.NFTA_TABLE_NAME, t.Name).Done()
	if err != nil {
		return nil, err
	}
	msgs := []Message{{Type: nftType(unix.NFT_MSG_NEWTABLE), Flags: FlagCreate | FlagAck, Data: body}}
	for _, c := range t.Chains {
		cm, err := chainMessages(order, t, c)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, cm...)
	}
	return msgs, nil
}

func (t NftTable) validate() error {
	if t.Name == "" || len(t.Name) > 255 {
		return fmt.Errorf("nl: table name %q", t.Name)
	}
	for _, c := range t.Chains {
		if c.Name == "" || len(c.Name) > 255 {
			return fmt.Errorf("nl: chain name %q", c.Name)
		}
		for _, r := range c.Rules {
			if len(r.IifName) >= ifNameSize {
				return fmt.Errorf("nl: link name %q too long", r.IifName)
			}
			if r.DPort != 0 && r.L4Proto != unix.IPPROTO_TCP && r.L4Proto != unix.IPPROTO_UDP {
				return fmt.Errorf("nl: a port needs TCP or UDP")
			}
		}
	}
	return nil
}

func chainMessages(order binary.ByteOrder, t NftTable, c NftChain) ([]Message, error) {
	b := NewBuilder(order).Raw(nfgen(t.Family, 0))
	b.String(unix.NFTA_CHAIN_TABLE, t.Name).String(unix.NFTA_CHAIN_NAME, c.Name)
	b.Nest(unix.NFTA_CHAIN_HOOK, true, func(b *Builder) {
		b.BE32(unix.NFTA_HOOK_HOOKNUM, c.Hook)
		b.BE32(unix.NFTA_HOOK_PRIORITY, uint32(c.Priority)) // #nosec G115 -- the kernel reads the bits as a signed be32
	})
	b.BE32(unix.NFTA_CHAIN_POLICY, c.Policy).String(unix.NFTA_CHAIN_TYPE, "filter")
	body, err := b.Done()
	if err != nil {
		return nil, err
	}
	out := []Message{{Type: nftType(unix.NFT_MSG_NEWCHAIN), Flags: FlagCreate | FlagAck, Data: body}}
	for _, r := range c.Rules {
		rb, err := ruleBody(order, t, c.Name, r)
		if err != nil {
			return nil, err
		}
		out = append(out, Message{Type: nftType(unix.NFT_MSG_NEWRULE), Flags: FlagCreate | unix.NLM_F_APPEND | FlagAck, Data: rb})
	}
	return out, nil
}

func ruleBody(order binary.ByteOrder, t NftTable, chain string, r NftRule) ([]byte, error) {
	b := NewBuilder(order).Raw(nfgen(t.Family, 0))
	b.String(unix.NFTA_RULE_TABLE, t.Name).String(unix.NFTA_RULE_CHAIN, chain)
	b.Nest(unix.NFTA_RULE_EXPRESSIONS, true, func(b *Builder) {
		if r.IifName != "" {
			name := make([]byte, ifNameSize)
			copy(name, r.IifName)
			exprMeta(b, unix.NFT_META_IIFNAME)
			exprCmpEq(b, name)
		}
		if r.L4Proto != 0 {
			exprMeta(b, unix.NFT_META_L4PROTO)
			exprCmpEq(b, []byte{r.L4Proto})
		}
		if r.DPort != 0 {
			exprPayloadDPort(b)
			exprCmpEq(b, binary.BigEndian.AppendUint16(nil, r.DPort))
		}
		if r.Reject {
			exprReject(b, r.L4Proto == unix.IPPROTO_TCP)
			return
		}
		exprVerdict(b, r.Verdict)
	})
	return b.Done()
}

// exprReject answers the packet: a TCP reset, or the family-neutral ICMP port unreachable
// (nf_tables.h: NFT_REJECT_TCP_RST, NFT_REJECT_ICMPX_UNREACH with NFT_REJECT_ICMPX_PORT_UNREACH).
func exprReject(b *Builder, tcp bool) {
	expr(b, "reject", func(b *Builder) {
		if tcp {
			b.BE32(unix.NFTA_REJECT_TYPE, unix.NFT_REJECT_TCP_RST)
			return
		}
		b.BE32(unix.NFTA_REJECT_TYPE, unix.NFT_REJECT_ICMPX_UNREACH)
		b.U8(unix.NFTA_REJECT_ICMP_CODE, unix.NFT_REJECT_ICMPX_PORT_UNREACH)
	})
}

func expr(b *Builder, name string, data func(*Builder)) {
	b.Nest(unix.NFTA_LIST_ELEM, true, func(b *Builder) {
		b.String(unix.NFTA_EXPR_NAME, name)
		b.Nest(unix.NFTA_EXPR_DATA, true, data)
	})
}

func exprMeta(b *Builder, key uint32) {
	expr(b, "meta", func(b *Builder) {
		b.BE32(unix.NFTA_META_DREG, unix.NFT_REG_1).BE32(unix.NFTA_META_KEY, key)
	})
}

func exprCmpEq(b *Builder, v []byte) {
	expr(b, "cmp", func(b *Builder) {
		b.BE32(unix.NFTA_CMP_SREG, unix.NFT_REG_1).BE32(unix.NFTA_CMP_OP, unix.NFT_CMP_EQ)
		b.Nest(unix.NFTA_CMP_DATA, true, func(b *Builder) { b.Bytes(unix.NFTA_DATA_VALUE, v) })
	})
}

// exprPayloadDPort loads the destination port: 2 bytes at offset 2 of the transport header.
func exprPayloadDPort(b *Builder) {
	expr(b, "payload", func(b *Builder) {
		b.BE32(unix.NFTA_PAYLOAD_DREG, unix.NFT_REG_1).BE32(unix.NFTA_PAYLOAD_BASE, unix.NFT_PAYLOAD_TRANSPORT_HEADER)
		b.BE32(unix.NFTA_PAYLOAD_OFFSET, 2).BE32(unix.NFTA_PAYLOAD_LEN, 2)
	})
}

func exprVerdict(b *Builder, code uint32) {
	expr(b, "immediate", func(b *Builder) {
		b.BE32(unix.NFTA_IMMEDIATE_DREG, unix.NFT_REG_VERDICT)
		b.Nest(unix.NFTA_IMMEDIATE_DATA, true, func(b *Builder) {
			b.Nest(unix.NFTA_DATA_VERDICT, true, func(b *Builder) { b.BE32(unix.NFTA_VERDICT_CODE, code) })
		})
	})
}

// Batch wraps transaction messages in NFNL_MSG_BATCH_BEGIN and _END (linux/netfilter/nfnetlink.h).
func Batch(msgs []Message) []Message {
	res := nfgen(unix.AF_UNSPEC, unix.NFNL_SUBSYS_NFTABLES)
	out := []Message{{Type: unix.NFNL_MSG_BATCH_BEGIN, Data: res}}
	out = append(out, msgs...)
	return append(out, Message{Type: unix.NFNL_MSG_BATCH_END, Data: res})
}

// ApplyNft makes the table in one transaction on a NETLINK_NETFILTER socket.
func (c *Conn) ApplyNft(t NftTable) error {
	msgs, err := NftMessages(c.order, t)
	if err != nil {
		return err
	}
	sentinel := Message{Type: nftType(unix.NFT_MSG_GETGEN), Data: nfgen(unix.AF_UNSPEC, 0)}
	return wrap("nf_tables transaction for table "+t.Name, c.SendBatch(Batch(msgs), sentinel))
}

// NftTableNames lists the tables of a family.
func (c *Conn) NftTableNames(fam uint8) ([]string, error) {
	msgs, err := c.Dump(nftType(unix.NFT_MSG_GETTABLE), nfgen(fam, 0))
	if err != nil {
		return nil, wrap("listing nf_tables tables", err)
	}
	var out []string
	for _, m := range msgs {
		if m.Type != nftType(unix.NFT_MSG_NEWTABLE) || len(m.Data) < 4 {
			continue
		}
		attrs, err := ParseAttrs(c.order, m.Data[4:])
		if err != nil {
			return nil, err
		}
		if a, ok := Find(attrs, unix.NFTA_TABLE_NAME); ok {
			out = append(out, a.String())
		}
	}
	return out, nil
}
