//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"time"
)

// Section 6 (Python's _get_dns_telemetry_matrix): the configured DNS, the cold and warm answer
// times of the gateway and three public resolvers with the DNSSEC flag, and resolv.conf.

const pathResolv = "/etc/resolv.conf"

func msText(d time.Duration) string {
	if d <= 0 {
		return dash
	}
	return fmt.Sprintf("%.2f ms", float64(d)/float64(time.Millisecond))
}

// dnsStatus is one resolver's status in words.
func dnsStatus(r dnsRow) string {
	switch {
	case r.err != nil:
		return "Error: " + reasonOf(r.err)
	case r.ans.Rcode != 0:
		return fmt.Sprintf("DNS Error (RCODE %d)", r.ans.Rcode)
	}
	return fmt.Sprintf("Valid (%d answers)", r.ans.Answers)
}

func writeDNS(_ context.Context, in *input) ([]string, error) {
	v := func(k string) string { return code(orDefault(in.set.value("network", k), "not set")) }
	out := []string{"- **Configured DNS Mode**: " + v("dns_mode"),
		"- **Primary DNS**: " + v("dns_primary") + " | **Secondary DNS**: " + v("dns_secondary"),
		"- **DNS Fallback Enabled**: " + v("dns_fallback_enabled"), "",
		"### 6.1 Multi-Resolver DNS Benchmark & Hijacking Audit"}
	if !in.fresh {
		out = append(out, "- "+notFresh)
	} else {
		out = append(out, header("Resolver", "Role / Purpose", "Cold RTT", "Warm (Cached) RTT", "DNSSEC (AD Flag)", "Status")...)
		for _, r := range in.act.dns {
			ad := "❌ Not set"
			if r.ans.AD {
				ad = "✅ Validated"
			}
			out = append(out, row(code(r.addr), "**"+r.label+"** ("+r.role+")", msText(r.ans.Cold), msText(r.ans.Warm), ad, cell(dnsStatus(r))))
		}
	}
	out = append(out, "", "**`/etc/resolv.conf` contents:**")
	text, ok := readText(in.d.Files, pathResolv)
	if !ok {
		return append(out, na("the file cannot be read")), nil
	}
	return append(out, fenced("text", text)...), nil
}
