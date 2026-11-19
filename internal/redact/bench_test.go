package redact_test

import (
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/testbed/reserved"
)

// bundleText is dossier-like text: log lines with addresses, pairs, URLs, MACs and needles.
func bundleText(size int, secret string) string {
	line := "2026-11-18T10:00:00Z netd info: ping 203.0.113.9 rtt=12.3ms loss=0 iface=wan mac " + docMAC(4) +
		" url=https://h.example.test/x?a=1 user_agent=NMB/1 token=" + secret + " hop 192.0.2.77 München\n"
	return strings.Repeat(line, size/len(line)+1)[:size]
}

func benchNeedles(secret string) redact.Needles {
	return redact.Needles{{Key: "s", Value: secret, Kind: redact.KindSecret},
		{Key: "city", Value: "München", Kind: redact.KindPersonal},
		{Key: "ip", Value: "192.0.2.10", Kind: redact.KindPublicIP}}
}

// BenchmarkScrubLLM is the throughput figure of 5.12 (profile llm, one core).
func BenchmarkScrubLLM(b *testing.B) {
	secret := reserved.Token(7)
	s, err := redact.BuildScrubber(redact.ProfileLLM, benchNeedles(secret))
	if err != nil {
		b.Fatal(err)
	}
	in := []byte(bundleText(1<<20, secret))
	dst := make([]byte, 0, 2*len(in))
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	for b.Loop() {
		dst = s.Scrub(dst[:0], in)
	}
}
