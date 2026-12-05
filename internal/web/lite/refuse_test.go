package lite

import (
	"bufio"
	"io"
	"net/netip"
	"strings"
	"testing"
)

// Security: what is refused, with which status, and that nothing of the request comes back.
func TestRefusedRequests(t *testing.T) {
	b := newBed(t, nil)
	for _, c := range refusedCases() {
		checkRefused(t, b, c.name, c.raw, c.want)
	}
	if b.noticed(NoticeBadRequest) == 0 {
		t.Error("refused requests were not counted")
	}
}

// refusedCase is one request TestRefusedRequests sends and the status it wants.
type refusedCase struct {
	name, raw string
	want      int
}

// refusedCases are the requests TestRefusedRequests sends.
func refusedCases() []refusedCase {
	long := strings.Repeat("a", readBuffer)
	many := strings.Repeat("X-A: b\r\n", maxHeaderLines+1)
	big := strings.Repeat("X-A: "+strings.Repeat("b", 1000)+"\r\n", 9)
	return []refusedCase{
		{"post", "POST / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 405},
		{"put api", "PUT /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 405},
		{"version", "GET / HTTP/2.0\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"no version", "GET /\r\n\r\n", 400},
		{"percent", "GET /%2e%2e/etc/passwd HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"dots", "GET /assets/../../etc/passwd HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"double slash", "GET //evil.example/ HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"absolute form", "GET http://evil.example/ HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"script", "GET /<script>alert(1)</script> HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"query script", "GET /?lang=<script> HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"long line", "GET /" + long + " HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 431},
		{"many headers", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n" + many + "\r\n", 431},
		{"big header", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n" + big + "\r\n", 431},
		{"body", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 5\r\n\r\nhello", 400},
		{"chunked", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\n\r\n", 400},
		{"bad header", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nnocolon\r\n\r\n", 400},
		{"other host", "GET /api/status HTTP/1.1\r\nHost: evil.example\r\n\r\n", 421},
		{"rebinding host", "GET / HTTP/1.1\r\nHost: nmb.attacker.example:8080\r\n\r\n", 421},
		{"two hosts", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nHost: evil.example\r\n\r\n", 400},
		{"two hosts, the same", "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nhost: 127.0.0.1\r\n\r\n", 400},
		{"dot segment", "GET /./speed HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"dot segment last", "GET /speed/. HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"dot segment in assets", "GET /assets/./app.css HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"dot alone", "GET /. HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", 400},
		{"no host", "GET / HTTP/1.1\r\n\r\n", 421},
		{"unknown api", "GET /api/config HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", 404},
		{"api traversal", "GET /api/status/x HTTP/1.1\r\nHost: [::1]:8080\r\nConnection: close\r\n\r\n", 404},
	}
}

// checkRefused sends one refused request: its status, as JSON with the security headers, and
// nothing of the request in the answer.
func checkRefused(t *testing.T, b *bed, name, raw string, want int) {
	t.Helper()
	conn := b.dial("127.0.0.1:40002")
	defer func() { _ = conn.Close() }()
	r := send(t, conn, bufio.NewReader(conn), raw, false)
	if r.status != want || r.header["content-type"] != "application/json" || r.header["content-security-policy"] == "" {
		t.Errorf("%s: %d %v, want %d as JSON with the security headers", name, r.status, r.header, want)
	}
	for _, leak := range []string{"script", "evil", "passwd", "attacker", "hello"} {
		if strings.Contains(string(r.body), leak) || strings.Contains(r.header["location"], leak) {
			t.Errorf("%s: the answer repeats the request: %s", name, r.body)
		}
	}
	if want == 405 && r.header["allow"] != "GET, HEAD" {
		t.Errorf("%s: Allow %q", name, r.header["allow"])
	}
}

// Security: the hosts a browser on the LAN really sends are taken.
func TestHostCheck(t *testing.T) {
	lan, ula := private4(1).String(), unique6().String()
	for host, want := range map[string]bool{lan: true, lan + ":8080": true, "[" + linkLocal6().String() + "]": true, "[" + ula + "]:8080": true,
		"127.0.0.1": true, "[::1]:8080": true, "localhost": true, "localhost:8080": true, "": false, "nmb.example": false,
		"evil.example:8080": false, lan + ".evil.example": false, "localhost.evil.example": false, lan + ":x": false, "[::1": false} {
		if got := hostOK(host); got != want {
			t.Errorf("hostOK(%q) = %v, want %v", host, got, want)
		}
	}
}

// Security (exposure): a peer that is not on a private, link-local or loopback address gets no
// byte, and is counted.
func TestOnlyPrivatePeers(t *testing.T) {
	port := func(a netip.Addr) string { return netip.AddrPortFrom(a, 1).String() }
	mapped := func(a netip.Addr) netip.Addr { return netip.AddrFrom16(a.As16()) }
	for from, want := range map[string]bool{port(private4(20)): true, port(netip.AddrFrom4([4]byte{10, 0, 0, 5})): true,
		port(netip.AddrFrom4([4]byte{172, 16, 3, 4})): true, port(netip.AddrFrom4([4]byte{169, 254, 1, 1})): true, "127.0.0.1:1": true,
		port(linkLocal6().WithZone("br-lan")): true, port(unique6()): true, port(mapped(private4(9))): true, "[::1]:1": true,
		"203.0.113.9:1": false, "[2001:db8::1]:1": false, port(mapped(netip.MustParseAddr("203.0.113.9"))): false,
		port(netip.AddrFrom4([4]byte{172, 32, 0, 1})): false, "pipe": false, "": false,
		// round 2, finding c: none of these is a private source
		"0.0.0.0:1": false, "[::]:1": false, // unspecified
		port(netip.AddrFrom4([4]byte{100, 64, 1, 1})):                                                        false, // shared address space (CGNAT)
		port(netip.AddrFrom4([4]byte{100, 127, 255, 254})):                                                   false, // its last address
		port(netip.AddrFrom16([16]byte{0: 0x00, 1: 0x64, 2: 0xff, 3: 0x9b, 12: 192, 13: 168, 14: 1, 15: 1})): false, // NAT64 of a private v4
		port(netip.AddrFrom16([16]byte{12: 192, 13: 168, 14: 1, 15: 1})):                                     false, // IPv4-compatible (not mapped)
		port(netip.AddrFrom16([16]byte{0: 0xfe, 1: 0xc0, 15: 1})):                                            false, // site-local (deprecated)
		port(netip.AddrFrom16([16]byte{0: 0xff, 1: 0x02, 15: 1})):                                            false, // link-local multicast
		port(netip.AddrFrom16([16]byte{0: 0xff, 1: 0x05, 15: 1})):                                            false, // site multicast
		port(netip.AddrFrom4([4]byte{224, 0, 0, 1})):                                                         false, // IPv4 multicast
		port(netip.AddrFrom4([4]byte{255, 255, 255, 255})):                                                   false, // broadcast
		port(mapped(netip.AddrFrom4([4]byte{100, 64, 0, 1}))):                                                false, // mapped CGNAT
		port(netip.AddrFrom4([4]byte{11, 0, 0, 1})):                                                          false, port(netip.AddrFrom4([4]byte{192, 169, 0, 1})): false,
		port(netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x00, 15: 1})): false, // just below fc00::/7
		port(netip.AddrFrom16([16]byte{0: 0xfc, 15: 1})):          true,  // fc00::/7, its first half
	} {
		if got := PrivatePeer(addr(from)); got != want {
			t.Errorf("PrivatePeer(%q) = %v, want %v", from, got, want)
		}
	}
	b := newBed(t, nil)
	c := b.dial("203.0.113.9:40000")
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if buf, _ := io.ReadAll(c); len(buf) != 0 {
		t.Errorf("an outside peer got %q", buf)
	}
	if b.noticed(NoticeRefusedPeer) != 1 {
		t.Errorf("refused peers counted: %d", b.noticed(NoticeRefusedPeer))
	}
}
