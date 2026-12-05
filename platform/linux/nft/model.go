// Package nft is the nf_tables backend of the firewall (brief N-02 5.7, part N-02a): a small
// rule model, its encoding into nf_tables expressions, the atomic apply of whole tables in one
// batch, the dump-based Verify and the canonical text for logs and vectors. It runs no
// program (REQ-RM-0023): netlink only, over platform/linux/nl. Only tables whose name starts
// with "nmb_" are ever written or removed (KF-0019).
//
// The model has no named sets: a rule that would match a set of links, ports or types is one
// rule per element (the iptables-equivalent form of 5.7.5). The controller recomputes the
// whole model on every change and applies it in one batch, so sets buy nothing here.
package nft

import (
	"fmt"
	"net/netip"
	"strings"

	"golang.org/x/sys/unix"
)

// Prefix is the name prefix of every table NMB owns.
const Prefix = "nmb_"

// Hooks (linux/netfilter.h NF_INET_*).
const (
	HookPrerouting  = 0
	HookInput       = 1
	HookForward     = 2
	HookOutput      = 3
	HookPostrouting = 4
)

// Chain types.
const (
	TypeFilter = "filter"
	TypeNAT    = "nat"
)

// Priorities of nft's names.
const (
	PrioDstNAT = -100
	PrioFilter = 0
	PrioSrcNAT = 100
)

// Table is one inet table that NMB owns.
type Table struct {
	Name    string
	Comment string // "nmb:n-02"
	Chains  []Chain
	// Sets are the table's per-source sets (SEC-FLOOD meters), made before its chains.
	Sets []Set
}

// Chain is a base chain; Policy is always accept (the rules end with their own drop).
type Chain struct {
	Name     string
	Type     string
	Hook     uint32
	Priority int32
	Rules    []Rule
}

// Kind is a match kind.
type Kind uint8

// Match kinds. Each is one nft selector of the canonical text.
const (
	Iif        Kind = iota + 1 // iifname
	Oif                        // oifname
	NfProto                    // meta nfproto (U8: 2 ipv4, 10 ipv6)
	L4Proto                    // meta l4proto (U8)
	SPort                      // th sport (U16; needs L4Proto tcp or udp before it)
	DPort                      // th dport (U16; same)
	ICMPType                   // icmp type (U8; adds l4proto icmp)
	ICMPv6Type                 // icmpv6 type (U8; adds l4proto ipv6-icmp)
	CtState                    // ct state (U32 bit mask, any of them)
	CtStatus                   // ct status (U32 bit mask, any of them)
	FibDaddr                   // fib daddr . iif type (U32 address type; with Neg: !=)
	FibSaddr                   // fib saddr . iif oif missing (no value)
	EtherSaddr                 // ether saddr (MAC; with Neg: !=)
	Limit                      // limit rate U32/second
	TCPSyn                     // tcp flags syn (adds l4proto tcp)
	// SEC-FLOOD (flood.go):
	LimitOver // limit rate over U32/second burst U16 (packets)
	MeterOver // update @Name { ip(6) saddr timeout limit rate over U32/second burst U16 } (U8: 4 or 6)
	ConnOver  // add @Name { ip(6) saddr ct count over U32 } (U8: 4 or 6)
	// N-14b:
	Daddr // ip(6) daddr Net (adds meta nfproto of Net's family; with Neg: !=)
)

// Match is one condition; all matches of a rule must hold.
type Match struct {
	Kind Kind
	Neg  bool
	Name string // Iif, Oif
	U8   uint8
	U16  uint16
	U32  uint32
	MAC  [6]byte
	Net  netip.Prefix // Daddr
}

// Verdicts and statements.
const (
	Accept     = "accept"
	Drop       = "drop"
	Masquerade = "masquerade"
	ClampMSS   = "clamp_mss" // tcp option maxseg size set rt mtu
	DNAT       = "dnat"      // dnat ip to To:ToPort (needs nfproto ipv4 and tcp or udp before it)
)

// Rule is matches plus one statement.
type Rule struct {
	Match []Match
	Stmt  string
	// To and ToPort are the IPv4 address and port of a DNAT statement (unused otherwise).
	To     [4]byte
	ToPort uint16
	// Counter names the rule's counter (SEC-FLOOD): a counter before the statement and the
	// name as the rule's comment, read back by Conn.Counters; "" = none.
	Counter string
}

// ct state bits (nf_conntrack_common.h: NF_CT_STATE_BIT(ct state) and the invalid bit).
const (
	StateInvalid     = 1
	StateEstablished = 1 << 1
	StateRelated     = 1 << 2
	StateNew         = 1 << 3
	StatusDNAT       = 1 << 5 // IPS_DST_NAT
)

// Address types (rtnetlink.h RTN_*).
const (
	RTNLocal     = 2
	RTNBroadcast = 3
	RTNMulticast = 5
)

const ifNameSize = 16

// ValidName is the ifname grammar of F-04d 4.0.2: 1-15 bytes of letters, digits and "._-@:"
// (no quote, space, slash or non-ASCII; T-IFNAME-1). Anything else is never encoded.
func ValidName(s string) bool {
	if s == "" || len(s) >= ifNameSize || s == "." || s == ".." {
		return false
	}
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-@:", c) >= 0
		if !ok {
			return false
		}
	}
	return true
}

func validTable(t Table) error {
	if !strings.HasPrefix(t.Name, Prefix) || len(t.Name) > 32 || !ValidName(t.Name[:min(len(t.Name), 15)]) {
		return fmt.Errorf("table name %q", t.Name)
	}
	for _, c := range t.Chains {
		if c.Name == "" || len(c.Name) > 32 || (c.Type != TypeFilter && c.Type != TypeNAT) {
			return fmt.Errorf("chain %q", c.Name)
		}
		for i, r := range c.Rules {
			if err := validSets(t.Sets, r); err != nil {
				return fmt.Errorf("chain %s rule %d: %w", c.Name, i, err)
			}
			if err := validRule(r); err != nil {
				return fmt.Errorf("chain %s rule %d: %w", c.Name, i, err)
			}
		}
	}
	return nil
}

func validRule(r Rule) error {
	switch r.Stmt {
	case Accept, Drop, Masquerade, ClampMSS:
	case DNAT:
		if err := validDNAT(r); err != nil {
			return err
		}
	default:
		return fmt.Errorf("statement %q", r.Stmt)
	}
	if r.Counter != "" && !ValidName(r.Counter) {
		return fmt.Errorf("counter name %q", r.Counter)
	}
	var l4 uint8
	for _, m := range r.Match {
		if m.Kind == L4Proto {
			l4 = m.U8
		}
		if err := validMatch(m, l4); err != nil {
			return err
		}
	}
	return nil
}

// validMatch checks one match; l4 is the protocol of the last L4Proto match before it (0: none).
func validMatch(m Match, l4 uint8) error {
	switch m.Kind {
	case Iif, Oif:
		if !ValidName(m.Name) {
			return fmt.Errorf("link name %q", m.Name)
		}
	case SPort, DPort:
		if l4 != 6 && l4 != 17 || m.U16 == 0 {
			return fmt.Errorf("port %d needs tcp or udp before it", m.U16)
		}
	case Limit:
		if m.U32 == 0 {
			return fmt.Errorf("limit 0")
		}
	case L4Proto, NfProto, ICMPType, ICMPv6Type, CtState, CtStatus, FibDaddr, FibSaddr, EtherSaddr, TCPSyn:
	case Daddr:
		if !m.Net.IsValid() || m.Net.Addr().Is4In6() || m.Net.Addr().Zone() != "" {
			return fmt.Errorf("daddr %v", m.Net)
		}
	case LimitOver, MeterOver, ConnOver:
		return validFlood(m)
	default:
		return fmt.Errorf("match kind %d", m.Kind)
	}
	return nil
}

// validDNAT: a DNAT needs meta nfproto ipv4 and a tcp or udp protocol among its matches, a
// unicast target address (not 0.0.0.0, loopback, multicast or broadcast) and a port.
func validDNAT(r Rule) error {
	var v4, l4 bool
	for _, m := range r.Match {
		v4 = v4 || m.Kind == NfProto && m.U8 == unix.NFPROTO_IPV4
		l4 = l4 || m.Kind == L4Proto && (m.U8 == unix.IPPROTO_TCP || m.U8 == unix.IPPROTO_UDP)
	}
	a := r.To
	switch {
	case !v4 || !l4:
		return fmt.Errorf("dnat needs meta nfproto ipv4 and tcp or udp")
	case r.ToPort == 0:
		return fmt.Errorf("dnat port 0")
	case a[0] == 0 || a[0] == 127 || a[0] >= 224:
		return fmt.Errorf("dnat address %d.%d.%d.%d", a[0], a[1], a[2], a[3])
	}
	return nil
}
