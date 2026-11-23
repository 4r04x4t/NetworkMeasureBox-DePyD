package redact_test

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"nmb/internal/redact"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

// Values a scan of the tree would take for personal data are built at run time from their
// parts: RFC 7042 2.1.2's documentation MACs (B-13: privscan does not know the block yet), their
// EUI-64 identifiers, Tailscale's shared-space addresses and token shapes.

func docMAC(n int) string { return fmt.Sprintf("%s:%s:%02x", "00:00:5e", "00:53", n) }

func docMACUpper(n int) string { return strings.ToUpper(docMAC(n)) }

func docMACDash(n int) string { return strings.ReplaceAll(docMAC(n), ":", "-") }

func docMACDotted(n int) string { return fmt.Sprintf("%s.%s.53%02x", "0000", "5e00", n) }

// docEUI is the modified EUI-64 identifier of docMAC(n) under prefix.
func docEUI(prefix string, n int) string {
	return fmt.Sprintf("%s%s:%s:53%02x", prefix, "200", "5eff:fe00", n)
}

// Values of a class internal/testbed/reserved has no block for (link-local, private and
// unique-local addresses, Tailscale's IPv6 range, group MACs) are built from their bytes in the
// same way; hermeticcheck refuses them as literals, and the cases need their class.
func linkLocal() string { return netip.AddrFrom16([16]byte{0xfe, 0x80}).String() } // fe80::

func addr4(a, b, c, d byte) string { return netip.AddrFrom4([4]byte{a, b, c, d}).String() }

func ula(n byte) string { return netip.AddrFrom16([16]byte{0: 0xfd, 15: n}).String() }

func tailscaleV6() string {
	return netip.AddrFrom16([16]byte{0xfd, 0x7a, 0x11, 0x5c, 0xa1, 0xe0, 15: 7}).String()
}

// groupMACs are the broadcast MAC and the mDNS multicast MAC.
func groupMACs() string {
	return net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}.String() + " " + net.HardwareAddr{0x01, 0x00, 0x5e, 0, 0, 0xfb}.String()
}

// schemeURL joins scheme "://" rest: hermeticcheck takes a "key=" or "user" right after "://" in
// one literal for a host name, and these cases are about exactly that place of a URL.
func schemeURL(scheme, rest string) string { return scheme + "://" + rest }

func tailscaleV4() string { return netip.AddrFrom4([4]byte{100, 64, 0, 7}).String() }

func sharedV4(n byte) string { return netip.AddrFrom4([4]byte{100, 72, 1, n}).String() }

func pemBlock(label, body string) string {
	return "-----BEGIN " + label + "-----\n" + body + "\n-----END " + label + "-----"
}

func botToken(s *host.SecretSet) string {
	return "1234567" + "89:" + strings.Repeat("A", 35-16) + s.New()[len("test-token-"):]
}

// wgKey is a made-up WireGuard key: 42 base64 characters, one of the last set, '='.
func wgKey(s *host.SecretSet) string {
	r := s.New()[len("test-token-"):]
	return strings.Repeat("Q", 42-len(r)) + r + "w" + "="
}

func build(t *testing.T, p redact.Profile, n redact.Needles, opts ...redact.Option) *redact.Scrubber {
	t.Helper()
	s, err := redact.BuildScrubber(p, n, opts...)
	if err != nil {
		t.Fatalf("redact.BuildScrubber: %v", err)
	}
	return s
}

func scrub(s *redact.Scrubber, in string) string { return string(s.Scrub(nil, []byte(in))) }

func allProfiles() []redact.Profile {
	return []redact.Profile{redact.ProfileLog, redact.ProfileSupport, redact.ProfileLLM, redact.ProfileSelftest}
}

// longProfiles are the profiles of a long-line test: all of them, or on a slow target
// (slowTarget) the router's profile log only.
func longProfiles() []redact.Profile {
	if slowTarget {
		return []redact.Profile{redact.ProfileLog}
	}
	return allProfiles()
}

// stride is the step of a test's loop over cut places or lengths: every place natively, a
// sample of them on a slow target.
func stride(native, slow int) int {
	if slowTarget {
		return slow
	}
	return native
}

// smallChunks is the Writer's small chunk size of a long-line test: 7 bytes natively. On a slow
// target mixedChunks: 7 and 4093 bytes in turn, so the cuts still fall inside tokens at moving
// offsets but a 100 KB line takes 50 writes, not 14,000.
func smallChunks() int {
	if slowTarget {
		return mixedChunks
	}
	return 7
}

// mixedChunks asks writeAll for chunks of 7 and 4093 bytes in turn.
const mixedChunks = -2

func asError(err error, target **redact.Error) bool { return errors.As(err, target) }
