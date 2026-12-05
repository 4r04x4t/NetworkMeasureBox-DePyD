//go:build !router

package librespeed

import (
	"bufio"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func entryJSON(id int, name, server string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"server":%q,"dlURL":"garbage.php","ulURL":"empty.php",`+
		`"pingURL":"empty.php","getIpURL":"getIP.php","sponsorName":"Example","sponsorURL":"https://sponsor.example"}`, id, name, server)
}

func listJSON(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func cacheOf(t *testing.T, fetched time.Time, list string) *memStore {
	t.Helper()
	b, err := encodeCache(fetched, "https://list.example/servers.php", []byte(list))
	if err != nil {
		t.Fatal(err)
	}
	return &memStore{b: b}
}

// M17-R08: list vectors.
func TestListVectors(t *testing.T) {
	good := entryJSON(1, "A, B (C)", "https://a.example/backend")
	bad := []string{
		entryJSON(2, "x", "ftp://a.example/"),
		entryJSON(3, "x", "https://user@a.example/"),
		entryJSON(4, "x", "https://"+netip.AddrFrom4([4]byte{192, 168, 1, 1}).String()+"/"),
		entryJSON(5, "x", "https://127.0.0.1/"),
		entryJSON(6, "x", "https://localhost/"),
		entryJSON(7, "x", "https://a.example:70000/"),
		entryJSON(8, "x", "https://a.example/a?b"),
		entryJSON(0, "x", "https://a.example/"),
		strings.Replace(entryJSON(9, "x", "https://a.example/"), "garbage.php", "../etc", 1),
		strings.Replace(entryJSON(10, "x", "https://a.example/"), "garbage.php", "/abs", 1),
		strings.Replace(entryJSON(11, "x", "https://a.example/"), `"garbage.php"`, `{"a":1}`, 1),
		strings.Replace(entryJSON(12, "x__", "https://a.example/"), "x__", `x\u0001`, 1),
		entryJSON(13, strings.Repeat("n", 65), "https://a.example/"),
	}
	list, dropped, err := ParseList([]byte(listJSON(append([]string{good}, bad...)...)))
	if err != nil || len(list) != 1 || dropped != len(bad) || list[0].Host != "a.example" || list[0].Base != "/backend" {
		t.Fatalf("%+v %d %v", list, dropped, err)
	}
	s, err := ParseServerURL("//b.example:8443/x/", false)
	if err != nil || !s.HTTPS || s.Port != 8443 || s.Base != "/x" {
		t.Fatalf("scheme-relative %+v %v", s, err)
	}
	for _, in := range []string{"[]", listJSON(bad[0]), "{}", "[1,", good, listJSON(good) + "x"} {
		if _, _, err := ParseList([]byte(in)); !errors.Is(err, ErrList) {
			t.Errorf("%q accepted", in)
		}
	}
	if len(builtin()) != 23 {
		t.Fatalf("built-in table %d entries", len(builtin()))
	}
}

// M17-R26: a list path cannot carry CR/LF or a space into a request.
func TestPathInjectionRefused(t *testing.T) {
	for _, p := range []string{"garbage.php\r\nX: y", "garbage.php HTTP/1.1", "a%0d%0a", "a?b"} {
		in := strings.Replace(entryJSON(1, "x", "https://a.example/"), `"garbage.php"`, fmt.Sprintf("%q", p), 1)
		if _, _, err := ParseList([]byte(listJSON(in))); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

// M17-R10: too large or too many.
func TestListTooLarge(t *testing.T) {
	big := listJSON(entryJSON(1, "x", "https://a.example/"), `{"pad":"`+strings.Repeat("a", MaxListBytes)+`"}`)
	if _, _, err := ParseList([]byte(big)); !errors.Is(err, ErrList) {
		t.Fatal("over 64 KiB accepted")
	}
	var many []string
	for i := 1; i <= 201; i++ {
		many = append(many, entryJSON(i, "x", "https://a.example/"))
	}
	if _, _, err := ParseList([]byte(listJSON(many...))); !errors.Is(err, ErrList) {
		t.Fatal("201 entries accepted")
	}
	b := newBed(t)
	b.cfg.ListURL = "https://list.example/servers.php"
	s := b.serve("list.example:443", true)
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		_, _ = w.WriteString("HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n")
		_, _ = w.WriteString(strings.Repeat(" ", 1<<20))
		return false
	}
	res := b.run(b.request(), true)
	if rec(t, res)["list_source"] != "builtin" || res.Usage.BytesDown > MaxListBytes+1 {
		t.Fatalf("source %v usage %d", rec(t, res)["list_source"], res.Usage.BytesDown)
	}
}

// M17-R09: cache ages and fallback order.
func TestListCacheAges(t *testing.T) {
	cases := []struct {
		age   time.Duration
		serve bool
		want  string
	}{
		{time.Hour, false, "cache"},
		{25 * time.Hour, true, "fetched"},
		{25 * time.Hour, false, "stale_cache"},
		{31 * 24 * time.Hour, false, "builtin"},
	}
	for _, c := range cases {
		b := newBed(t)
		b.cfg.ListURL = "https://list.example/servers.php"
		b.cfg.Server = "999" // nothing chosen: only the list matters
		st := cacheOf(t, b.clk.Wall().Add(-c.age), listJSON(entryJSON(1, "x", "https://a.example/")))
		b.deps.Store = st
		if c.serve {
			s := b.serve("list.example:443", true)
			body := listJSON(entryJSON(2, "y", "https://b.example/"))
			s.handle = func(w *bufio.Writer, rq fakeReq) bool {
				fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
				return true
			}
		}
		res := b.run(b.request(), true)
		if got := rec(t, res)["list_source"]; got != c.want {
			t.Errorf("age %v serve %v: %v, want %s", c.age, c.serve, got, c.want)
		}
		if c.serve && (st.saves != 1 || !strings.Contains(string(st.b), "b.example")) {
			t.Errorf("fetched list not cached")
		}
		if c.want == "cache" && b.net.count("list.example:443") != 0 {
			t.Errorf("fresh cache fetched again")
		}
	}
}

// M17-R11: owner's servers first.
func TestOwnerServersFirst(t *testing.T) {
	lan := netip.AddrFrom4([4]byte{10, 0, 0, 5}).String() // the owner's LAN server
	own, dropped := ParseOwn([]string{"http://" + lan + ":8080/ls", "https://nas.example/", "javascript:x"})
	if dropped != 1 || len(own) != 2 || own[0].Host != lan || own[0].DL != "garbage.php" || own[0].Name != "own server" {
		t.Fatalf("%+v %d", own, dropped)
	}
	m := merge(own, builtin())
	if m[0].Host != lan || m[1].Host != "nas.example" || len(m) != 25 {
		t.Fatalf("merge order %v %v %d", m[0].Host, m[1].Host, len(m))
	}
}

func FuzzParseList(f *testing.F) {
	f.Add([]byte(builtinList))
	f.Add([]byte(listJSON(entryJSON(1, "x", "//a.example/"))))
	f.Fuzz(func(t *testing.T, b []byte) {
		list, _, err := ParseList(b)
		if err != nil {
			return
		}
		for _, s := range list {
			if !goodPath(s.DL, false) || !goodPath(s.UL, false) || !goodPath(s.Ping, false) || !goodPath(s.GetIP, false) {
				t.Fatalf("path kept: %+v", s)
			}
			if !s.HTTPS && !s.HTTPOK || s.Host == "" || strings.ContainsAny(s.Base, " \r\n?#") {
				t.Fatalf("server %+v kept", s)
			}
		}
	})
}

func FuzzParseServerURL(f *testing.F) {
	f.Add("https://a.example:8080/x", true)
	f.Add("//[2001:db8::1]/", false)
	f.Fuzz(func(t *testing.T, raw string, own bool) {
		s, err := ParseServerURL(raw, own)
		if err != nil {
			return
		}
		if !goodPath(strings.TrimPrefix(s.Base, "/"), true) || s.Host == "" || strings.ContainsAny(s.Host, "/@?# ") {
			t.Fatalf("%q -> %+v", raw, s)
		}
	})
}

func FuzzParseCache(f *testing.F) {
	b, _ := encodeCache(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "https://list.example/", []byte(builtinList))
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := ParseCache(b)
		if err == nil && (len(c.servers) == 0 || c.fetched.Unix() <= 0) {
			t.Fatalf("empty cache accepted")
		}
	})
}

func FuzzParseGetIP(f *testing.F) {
	f.Add([]byte(`{"processedString":"192.0.2.1 - ISP"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, ok := ParseGetIP(b)
		if ok && (!a.IsValid() || a.Zone() != "") {
			t.Fatalf("bad address %v", a)
		}
	})
}

// M17-R25: getIP vectors.
func TestGetIPVectors(t *testing.T) {
	good := map[string]string{
		`{"processedString":"192.0.2.1 - ISP","rawIspInfo":{"a":1}}`: "192.0.2.1",
		`{"processedString":"2001:db8::1"}`:                          "2001:db8::1",
	}
	for in, want := range good {
		if a, ok := ParseGetIP([]byte(in)); !ok || a.String() != want {
			t.Errorf("%s: %v %v", in, a, ok)
		}
	}
	for _, in := range []string{`{"processedString":"<script>"}`, `{"processedString":"` + netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}).WithZone("eth0").String() + `"}`, `[]`, `{`,
		`{"processedString":"` + strings.Repeat("1", 5000) + `"}`} {
		if _, ok := ParseGetIP([]byte(in)); ok {
			t.Errorf("%s accepted", in)
		}
	}
}

// M17-R04: ping statistics.
func TestPingMedianJitter(t *testing.T) {
	ms := time.Millisecond
	m, j := pingStats([]time.Duration{10 * ms, 30 * ms, 20 * ms, 40 * ms})
	if *m != 25000 || *j != (20000+10000+20000)/3 {
		t.Fatalf("median %d jitter %d", *m, *j)
	}
	if v, ok := smoothedJitter([]time.Duration{10 * ms, 30 * ms, 20 * ms}); !ok || v != 18000 {
		t.Fatalf("smoothed %d", v) // 20000, then 10 < 20: 20000*0.8+10000*0.2
	}
	if m, j := pingStats(nil); m != nil || j != nil {
		t.Fatal("no samples measured")
	}
}

func TestOneSampleNoJitter(t *testing.T) {
	m, j := pingStats([]time.Duration{7 * time.Millisecond})
	if m == nil || *m != 7000 || j != nil {
		t.Fatalf("%v %v", m, j)
	}
}
