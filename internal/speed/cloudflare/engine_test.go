//go:build !router

package cloudflare

import (
	"context"
	"net"
	"strings"
	"testing"

	"nmb/internal/speed"
)

// T-M06-02 (REQ-RE-0077, REQ-PP-0081 keep-alive part, REQ-RM-0026 deviation): a full run
// measures both directions with 4 streams, repeated requests on keep-alive connections.
func TestFullRun(t *testing.T) {
	b := newBed(t)
	res := b.run(b.request())
	if res.Reason != "" || res.DownBps == nil || res.UpBps == nil {
		t.Fatalf("not measured: %q %v %v %s", res.Reason, res.DownBps, res.UpBps, res.RawJSON)
	}
	m := raw(t, res)
	if m["engine"] != "cloudflare" || m["engine_version"] != EngineVersion {
		t.Fatalf("engine %v", m["engine"])
	}
	checkDownSizes(t, b)
	if ups := paths(b.edge.requests(), "/__up"); len(ups) < streams || ups[0].Method != "POST" {
		t.Fatalf("upload requests %d", len(ups))
	}
	if *res.Streams != 4 || m["tls"].(map[string]any)["version"] == "" {
		t.Fatalf("streams %v tls %v", *res.Streams, m["tls"])
	}
	checkMethod(t, m)
	if res.Usage.BytesDown == 0 || res.Usage.BytesUp == 0 {
		t.Fatalf("usage %+v", res.Usage)
	}
	if res.ServerIP != "192.0.2.1" || res.ServerPort != 443 || *res.IPVersion != 4 {
		t.Fatalf("server %s:%d v%d", res.ServerIP, res.ServerPort, *res.IPVersion)
	}
}

// checkDownSizes: the size sequence of Cloudflare's own test, none above 25 MB, the last one
// repeated on keep-alive connections.
func checkDownSizes(t *testing.T, b *bed) {
	t.Helper()
	seq := downSizes(b.edge.requests())
	counts := map[string]int{}
	for _, s := range seq {
		counts[s]++
	}
	if counts["100000"] != streams || counts["1000000"] != streams || counts["10000000"] != streams || counts["25000000"] < streams || len(counts) != 4 {
		t.Fatalf("download sizes %v", counts)
	}
	if len(seq) <= streams {
		t.Fatalf("download requests %d: no keep-alive repeat", len(seq))
	}
}

// checkMethod (T-M06-08): on Linux the upload is counted from TCP's acknowledged bytes, the caps
// from TCP_INFO (loopback sockets are real TCP sockets).
func checkMethod(t *testing.T, m map[string]any) {
	t.Helper()
	meth := m["method"].(map[string]any)
	if sz, _ := meth["request_sizes"].([]any); len(sz) != 4 || sz[3] != float64(maxRequest) {
		t.Fatalf("size sequence not recorded: %v", meth["request_sizes"])
	}
	if !kernelTCPInfo(t) {
		t.Logf("TCP_INFO not readable here (QEMU user mode, linux/386): fallback %v", meth)
	} else if meth["upload_count"] != "tcp_acked" || meth["byte_count"] != "tcp_info" || meth["unit"] != "http_body" {
		t.Fatalf("method %v", meth)
	}
}

// T-M06-21 (M06-R8 as changed by the owner 2026-12-05, REQ-CT-0007): own agent, the two page headers only; T-M06-23 (M06-R12): no
// __results, no measId.
func TestIdentityAndNothingSent(t *testing.T) {
	b := newBed(t)
	b.deps.Custom = true
	res := b.run(b.request())
	for _, rq := range b.edge.requests() {
		if rq.Header.Get("User-Agent") != testUA {
			t.Fatalf("agent %q", rq.Header.Get("User-Agent"))
		}
		// owner, 2026-12-05 (supersedes M06-R8 for this engine only): exactly Referer and Origin
		// of the service's own page, as Python sent them; no other browser header
		if rq.Header.Get("Referer") != "https://speed.cloudflare.com/" || rq.Header.Get("Origin") != "https://speed.cloudflare.com" {
			t.Fatalf("page headers %q %q", rq.Header.Get("Referer"), rq.Header.Get("Origin"))
		}
		for name := range rq.Header {
			if strings.HasPrefix(strings.ToLower(name), "sec-fetch-") {
				t.Fatalf("browser header %s", name)
			}
		}
		if strings.Contains(rq.Target, "__results") || strings.Contains(rq.Target, "measId") {
			t.Fatalf("result sent: %s", rq.Target)
		}
	}
	if raw(t, res)["user_agent_custom"] != float64(1) {
		t.Fatal("user_agent_custom not set")
	}
}

// T-M06-03, 05, 22 (REQ-RM-0029, REQ-CL-0197, KF-0126, M06-R11).
func TestMetadataRecord(t *testing.T) {
	b := newBed(t)
	m := raw(t, b.run(b.request()))
	if m["colo"] != "XXA" || m["server_location"] != "Cloudflare XXA" || m["server_name"] != "Cloudflare Edge (XXA)" {
		t.Fatalf("server %v %v %v", m["colo"], m["server_location"], m["server_name"])
	}
	if m["client_city"] != "Testville" || m["client_asn"] != "64500" || m["trace_used"] != nil {
		t.Fatalf("client %v %v trace %v", m["client_city"], m["client_asn"], m["trace_used"])
	}
	// 2001:db8:: is documentation space: not global, so not stored.
	if m["client_ipv6"] != nil || m["client_ip"] != nil {
		t.Fatalf("client address stored: %v %v", m["client_ip"], m["client_ipv6"])
	}
	s := string(b.run(b.request()).RawJSON)
	for _, bad := range []string{"latitude", "longitude", "postal", "timezone", "1.5", "99999", "Etc/UTC"} {
		if strings.Contains(strings.ToLower(s), strings.ToLower(bad)) {
			t.Fatalf("raw record holds %q", bad)
		}
	}
	if m["latency_http_ms"] == nil || m["edge_l4"] == nil {
		t.Fatalf("http latency %v l4 %v", m["latency_http_ms"], m["edge_l4"])
	}
}

// T-M06-04: trace only when colo is missing, on the same connection.
func TestTraceWhenColoMissing(t *testing.T) {
	b := newBed(t)
	b.edge.meta = "cf-meta-ip: 198.51.100.4\r\n"
	m := raw(t, b.run(b.request()))
	if m["trace_used"] != true || m["colo"] != "XXB" {
		t.Fatalf("trace %v colo %v", m["trace_used"], m["colo"])
	}
	tr := paths(b.edge.requests(), "/cdn-cgi/trace")
	if len(tr) != 1 {
		t.Fatalf("trace requests %d", len(tr))
	}
}

// T-M06-14 (REQ-CL-0349, REQ-RM-1157, REQ-RM-1149, REQ-CL-0194, KF-0030, KF-0038, KF-0125):
// result_url and loss NULL; grade NULL without a grade function.
func TestNeverColumns(t *testing.T) {
	b := newBed(t)
	m := raw(t, b.run(b.request()))
	for _, k := range []string{"result_url", "loss_pct", "bufferbloat_grade"} {
		if v, ok := m[k]; !ok || v != nil {
			t.Fatalf("%s = %v", k, v)
		}
	}
}

// T-M06-06 (M06-R1, REQ-CL-0007, NF-10): one address and family per run.
func TestOneAddressPerRun(t *testing.T) {
	cases := []struct {
		name   string
		family int
		addrs  []string
		want   string
		reason speed.Reason
	}{
		{"dual stack default IPv4", 0, []string{"2001:db8::1", "192.0.2.1"}, "192.0.2.1:443", ""},
		{"IPv6 only", 0, []string{"2001:db8::1"}, "[2001:db8::1]:443", ""},
		{"asked 6", 6, []string{"192.0.2.1", "2001:db8::1"}, "[2001:db8::1]:443", ""},
		{"asked 4 not in answer", 4, []string{"2001:db8::1"}, "", speed.ReasonDNSFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBed(t)
			b.deps.IPVersion = c.family
			b.addrs = nil
			for _, a := range c.addrs {
				b.addrs = append(b.addrs, mustAddr(a))
			}
			req := b.request()
			req.Plan.Direction = speed.DirectionDown
			res := b.run(req)
			if res.Reason != c.reason {
				t.Fatalf("reason %q want %q", res.Reason, c.reason)
			}
			assertDialedOnly(t, b.net.dialed(), c.want)
			if c.reason == "" && res.ServerIP+":443" != strings.Trim(strings.Replace(c.want, "]:", ":", 1), "[") {
				t.Fatalf("server_ip %s", res.ServerIP)
			}
		})
	}
}

// downSizes lists the byte counts of the download requests, the zero-byte probe left out.
func downSizes(reqs []fakeReq) []string {
	var seq []string
	for _, rq := range reqs {
		if rq.Target == "/__down?bytes=0" || !strings.HasPrefix(rq.Target, "/__down") {
			continue
		}
		seq = append(seq, strings.TrimPrefix(rq.Target, "/__down?bytes="))
	}
	return seq
}

// assertDialedOnly fails if any dialed address is not want.
func assertDialedOnly(t *testing.T, dialed []string, want string) {
	t.Helper()
	for _, d := range dialed {
		if d != want {
			t.Fatalf("dialed %s, want only %s", d, want)
		}
	}
}

// kernelTCPInfo says TCP_INFO can be read on a loopback socket here (not under QEMU user mode).
func kernelTCPInfo(t *testing.T) bool {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var d net.Dialer
	c, err := d.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ti, ok := readTCPInfo(c)
	return ok && ti.HasAcked
}
