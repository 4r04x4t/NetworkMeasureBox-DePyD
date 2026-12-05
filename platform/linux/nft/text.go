package nft

import (
	"fmt"
	"strings"
)

// Text is the canonical text of a table (logs, vectors, F-05): nft's own syntax for the forms
// the model has.
func Text(t Table) string {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {\n\tcomment %q\n", t.Name, t.Comment)
	for _, s := range t.Sets {
		b.WriteString("\t" + setText(s) + "\n")
	}
	for _, c := range t.Chains {
		fmt.Fprintf(&b, "\tchain %s {\n\t\ttype %s hook %s priority %d; policy accept;\n", c.Name, c.Type, hookName(c.Hook), c.Priority)
		for _, r := range c.Rules {
			b.WriteString("\t\t" + RuleText(r) + "\n")
		}
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func hookName(h uint32) string {
	names := []string{"prerouting", "input", "forward", "output", "postrouting"}
	if int(h) < len(names) {
		return names[h]
	}
	return fmt.Sprint(h)
}

// RuleText is one rule in canonical text.
func RuleText(r Rule) string {
	parts := make([]string, 0, len(r.Match)+1)
	for _, m := range r.Match {
		parts = append(parts, matchText(m))
	}
	if r.Counter != "" {
		parts = append(parts, "counter comment "+fmt.Sprintf("%q", r.Counter))
	}
	stmt := r.Stmt
	switch stmt {
	case ClampMSS:
		stmt = "tcp option maxseg size set rt mtu"
	case DNAT:
		stmt = fmt.Sprintf("dnat ip to %d.%d.%d.%d:%d", r.To[0], r.To[1], r.To[2], r.To[3], r.ToPort)
	}
	return strings.Join(append(parts, stmt), " ")
}

func op(neg bool) string {
	if neg {
		return "!= "
	}
	return ""
}

func matchText(m Match) string {
	switch m.Kind {
	case Iif:
		return fmt.Sprintf("iifname %s%q", op(m.Neg), m.Name)
	case Oif:
		return fmt.Sprintf("oifname %s%q", op(m.Neg), m.Name)
	case NfProto:
		return "meta nfproto " + map[uint8]string{2: "ipv4", 10: "ipv6"}[m.U8]
	case CtState:
		return fmt.Sprintf("ct state %s0x%x", op(m.Neg), m.U32)
	case FibDaddr:
		return fmt.Sprintf("fib daddr . iif type %s%d", op(m.Neg), m.U32)
	case Daddr:
		fam := "ip6"
		if m.Net.Addr().Is4() {
			fam = "ip"
		}
		return fmt.Sprintf("%s daddr %s%s", fam, op(m.Neg), m.Net.Masked())
	case EtherSaddr:
		return fmt.Sprintf("ether saddr %s%x", op(m.Neg), m.MAC)
	case LimitOver, MeterOver, ConnOver:
		return floodText(m)
	}
	return plainText(m)
}

func plainText(m Match) string {
	f, ok := map[Kind]string{L4Proto: "meta l4proto %d", ICMPType: "icmp type %d", ICMPv6Type: "icmpv6 type %d",
		SPort: "th sport %d", DPort: "th dport %d", CtStatus: "ct status 0x%x", Limit: "limit rate %d/second"}[m.Kind]
	switch {
	case !ok && m.Kind == FibSaddr:
		return "fib saddr . iif oif missing"
	case !ok && m.Kind == TCPSyn:
		return "tcp flags syn"
	case !ok:
		return "?"
	case m.Kind == SPort || m.Kind == DPort:
		return fmt.Sprintf(f, m.U16)
	case m.Kind == CtStatus || m.Kind == Limit:
		return fmt.Sprintf(f, m.U32)
	}
	return fmt.Sprintf(f, m.U8)
}
