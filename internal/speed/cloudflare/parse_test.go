//go:build !router

package cloudflare

import (
	"bufio"
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func headOf(t testing.TB, s string) (head, error) {
	t.Helper()
	return readHead(bufio.NewReaderSize(strings.NewReader(s), readerSize))
}

// T-M06-03 (REQ-RM-0029): unprefixed and cf-meta- names in any case; invalid values unknown;
// the cf-ray cross-check.
func TestMetaHeaders(t *testing.T) {
	h, err := headOf(t, "HTTP/1.1 200 OK\r\nCF-META-COLO: ABC\r\nCf-Meta-Ip: 8.8.4.4\r\nASN: 12a\r\n"+
		"City: Somewhere\r\nCF-RAY: 01ab-XYZ\r\nContent-Length: 0\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	m := parseMeta(h)
	if m.Colo != "ABC" || m.ClientIP.String() != "8.8.4.4" || m.ASN != "" || m.City != "Somewhere" || m.RayColo != "XYZ" {
		t.Fatalf("%+v", m)
	}
	h, _ = headOf(t, "HTTP/1.1 200 OK\r\ncolo: lhr\r\ncf-meta-colo: AMS\r\ncf-meta-ip: not-an-ip\r\n\r\n")
	if m := parseMeta(h); m.Colo != "" || m.ClientIP.IsValid() {
		t.Fatalf("unprefixed lower-case colo must be refused, not fall over: %+v", m)
	}
	var rec record
	rec.setMeta(meta{Colo: "ABC", RayColo: "XYZ", City: "Somewhere"})
	if *rec.ServerLocation != "Cloudflare ABC" || !rec.ColoDisagrees {
		t.Fatalf("%+v", rec)
	}
}

// Response heads that are refused (framing smuggling forms, oversized heads).
func TestHeadRefused(t *testing.T) {
	for _, s := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nContent-Length: 6\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip\r\n\r\n",
		"HTTP/2 200\r\n\r\n",
		"HTTP/1.1 200 OK\r\n" + strings.Repeat("x-a: b\r\n", 70) + "\r\n",
		"HTTP/1.1 200 OK\r\nx: " + strings.Repeat("a", 3000) + "\r\n\r\n",
	} {
		if _, err := headOf(t, s); err == nil {
			t.Errorf("accepted %.60q", s)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{"120": 120 * time.Second, "": 0, "-5": 0, "abc": 0,
		"Thu, 03 Dec 2026 12:01:00 GMT": time.Minute, "999999999": maxRetryAfter,
		"Thu, 03 Dec 2026 11:00:00 GMT": 0} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v want %v", v, got, want)
		}
	}
}

func TestServerTiming(t *testing.T) {
	tm := parseTiming([]string{"cfSpeedEdge;dur=3, cfSpeedWorker;dur=2.5", `cfL4;desc="?proto=TCP&rtt=1234&lost=0"`})
	if tm.ServerMs == nil || *tm.ServerMs != 5.5 || tm.L4["rtt"] != "1234" {
		t.Fatalf("%+v", tm)
	}
	tm = parseTiming([]string{"cfRequestDuration;dur=7, cfSpeedEdge;dur=3", "x;dur=NaN"})
	if *tm.ServerMs != 7 {
		t.Fatalf("%+v", tm)
	}
	if parseTiming([]string{"cfSpeedEdge;dur=-1, cfSpeedEdge;dur=Inf"}).ServerMs != nil {
		t.Fatal("bad numbers taken")
	}
}

func TestTraceParse(t *testing.T) {
	c, ip := parseTrace([]byte("fl=1\nip=203.0.113.5\ncolo=FRA\nloc=DE\n"))
	if c != "FRA" || ip.String() != "203.0.113.5" {
		t.Fatal(c, ip)
	}
	c, ip = parseTrace([]byte(strings.Repeat("x", maxTrace) + "\ncolo=FRA\n"))
	if c != "" || ip.IsValid() {
		t.Fatal("read past 4 KiB")
	}
}

// T-M06-08 (M06-R5, KF-0072, NF-7): the upload count maps acknowledged wire bytes to body
// bytes: TLS record overhead and the request head are taken out.
func TestUploadAckedMapping(t *testing.T) {
	var u upCount
	u.check(500, 0)         // after the handshake
	u.check(700, 0)         // request head (200 wire bytes, no body)
	u.check(700+1022, 1000) // a 1000-byte body write in one record (22 bytes overhead)
	u.check(700+2044, 2000)
	for a, want := range map[uint64]uint64{0: 0, 600: 0, 700: 0, 700 + 511: 500, 700 + 1022: 1000, 9999: 2000} {
		if got := u.body(a); got != want {
			t.Errorf("acked %d: body %d want %d", a, got, want)
		}
	}
	u.trim(700 + 1500)
	if len(u.cps) != 2 || u.body(700+2044) != 2000 {
		t.Fatalf("trim: %+v", u.cps)
	}
}

// T-M06-27 (REQ-PP-0084): no allocation per upload write's body generation and count.
func TestNoAllocsHotPath(t *testing.T) {
	if raceBuild {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "race detector: it allocates; checked in the normal build")
	}
	r := &run{}
	r.e = &Engine{d: Deps{Random: seeded(1)}}
	if err := r.seed(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, bufSize)
	var u upCount
	u.cps = make([]checkpoint, 0, 1024)
	var w uint64
	// AllocsPerRun counts the whole process: goroutines that earlier tests left closing (fake
	// edges, TLS) can allocate during a run. An allocation in the hot path shows in every
	// attempt; one clean attempt of five proves there is none.
	var n float64
	for range 5 {
		n = testing.AllocsPerRun(200, func() {
			r.fill(buf)
			u.add(bufSize)
			w += bufSize + 88
			u.check(w, u.total)
			if len(u.cps) == cap(u.cps) {
				u.trim(w)
			}
		})
		if n == 0 {
			return
		}
	}
	t.Fatalf("%v allocations per write", n)
}

// T-M06-28 (REQ-RM-1415, REQ-RE-0193, REQ-PP-0033, REQ-RM-1112): in-process only, no
// unchecked TLS, and the only host literal is speed.cloudflare.com: no address, colo or
// country in the code.
func TestSourceRules(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	ipLit := regexp.MustCompile(`"\d+\.\d+\.\d+\.\d+"|"[0-9a-f]*:[0-9a-f:]+"`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f) // #nosec G304 -- the package's own sources
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{`"os/exec"`, "InsecureSkipVerify", `"plugin"`, "ForkExec", "syscall.Exec",
			"__results", "measId", "Origin:", "Referer", "Sec-Fetch"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s holds %q", f, bad)
			}
		}
		if ipLit.MatchString(s) {
			t.Errorf("%s holds an address literal", f)
		}
		if strings.Contains(s, "cloudflare.com") && f != "engine.go" {
			t.Errorf("%s names a host", f)
		}
	}
}

func FuzzMetaHeaders(f *testing.F) {
	f.Add("HTTP/1.1 200 OK\r\n" + defaultMeta + "Content-Length: 0\r\n\r\n")
	f.Add("HTTP/1.1 429 X\r\nRetry-After: 5\r\ncf-mitigated: challenge\r\n\r\n")
	f.Fuzz(func(t *testing.T, s string) {
		h, err := headOf(t, s)
		if err != nil {
			return
		}
		m := parseMeta(h)
		if len(m.City) > maxPlace || len(m.Country) > maxPlace || len(m.ASN) > maxASN || len(m.Colo) > 4 {
			t.Fatalf("limits: %+v", m)
		}
		if h.ph.Chunked && h.ph.ContentLength >= 0 {
			t.Fatal("length and chunked together")
		}
		_ = retryAfter(h.fields["retry-after"], time.Unix(0, 0))
	})
}

func FuzzServerTiming(f *testing.F) {
	f.Add("cfSpeedEdge;dur=3, cfSpeedWorker;dur=2")
	f.Add(`cfL4;desc="?proto=TCP&rtt=1&min_rtt=1&retrans=0&lost=0"`)
	f.Fuzz(func(t *testing.T, s string) {
		tm := parseTiming([]string{s})
		if tm.ServerMs != nil && (*tm.ServerMs < 0 || *tm.ServerMs > 60000*maxTimings) {
			t.Fatalf("server time %v", *tm.ServerMs)
		}
		if len(tm.L4) > maxTimings {
			t.Fatal("too many L4 fields")
		}
	})
}

func FuzzTrace(f *testing.F) {
	f.Add([]byte("fl=1\nip=192.0.2.1\ncolo=ABC\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		c, _ := parseTrace(b)
		if c != "" && colo(c) != c {
			t.Fatalf("colo %q", c)
		}
	})
}

func FuzzRetryAfter(f *testing.F) {
	f.Add("120")
	f.Add("Thu, 03 Dec 2026 12:01:00 GMT")
	f.Fuzz(func(t *testing.T, s string) {
		if d := retryAfter(s, time.Unix(1_800_000_000, 0)); d < 0 || d > maxRetryAfter {
			t.Fatalf("%v", d)
		}
	})
}
