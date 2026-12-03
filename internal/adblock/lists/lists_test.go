//go:build !router

package lists

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// The three formats; hosts lines with several names kept whole; IP literals, localhost and
// single labels skipped (NF-10).
func TestParse(t *testing.T) {
	body := "# comment\n! adblock comment\n0.0.0.0 ads.example.com tracker.example.net # two names\n127.0.0.1 localhost\n" +
		"::1 ip6-localhost\nbare.example.org\n||filter.example.com^\n||opts.example.com^$third-party\n0.0.0.0 192.0.2.1\n" +
		"plainlabel\n" + strings.Repeat("x", 5000) + "\nUPPER.Example.COM.\nbad_label-.example.com\n"
	var got []string
	skipped := Parse([]byte(body), func(n string) bool { got = append(got, n); return true })
	want := "ads.example.com tracker.example.net bare.example.org filter.example.com upper.example.com"
	if strings.Join(got, " ") != want || skipped < 5 {
		t.Fatalf("%v skipped %d", got, skipped)
	}
	n := 0
	Parse([]byte("a.example.com\nb.example.com\nc.example.com\n"), func(string) bool { n++; return n < 2 })
	if n != 2 {
		t.Fatal("the bound did not stop the parser")
	}
}

func TestRefusedTargets(t *testing.T) {
	own := func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("198.51.100.1")} }
	for _, a := range []string{"127.0.0.1", "::1", "169.254.1.1", "fe80::1", "198.51.100.1", "0.0.0.0", "224.0.0.1"} {
		if refusedTarget(netip.MustParseAddr(a), own) == nil {
			t.Errorf("%s allowed", a)
		}
	}
	if refusedTarget(netip.MustParseAddr("203.0.113.9"), own) != nil {
		t.Error("a public address refused")
	}
}

// T-N12-18: own user agent, conditional requests, 304, size limit, refusal with Retry-After,
// http refused, a redirect away from https refused, TLS checked (the test CA only through the
// test server's own client).
func listServer(t *testing.T, agent *string) (*httptest.Server, *Fetcher, time.Time) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*agent = r.UserAgent()
		switch r.URL.Path {
		case "/list":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write([]byte("0.0.0.0 ads.example.com\n"))
		case "/big":
			_, _ = w.Write(make([]byte, MaxBody+1))
		case "/slow-down":
			w.Header().Set("Retry-After", "7200")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/away":
			http.Redirect(w, r, "http://example.com/list", http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)
	now := time.Unix(1700000000, 0)
	client := srv.Client()
	client.CheckRedirect = NewClient(nil).CheckRedirect
	return srv, &Fetcher{Agent: "NetworkMeasureBox/abc (adblock)", Client: client, Now: func() time.Time { return now }}, now
}

func TestFetch(t *testing.T) {
	var agent string
	srv, f, _ := listServer(t, &agent)
	ctx := context.Background()
	r := f.Fetch(ctx, srv.URL+"/list", "", "")
	if r.Code != CodeOK || r.ETag != `"v1"` || agent != "NetworkMeasureBox/abc (adblock)" {
		t.Fatalf("%+v agent %q", r, agent)
	}
	if r := f.Fetch(ctx, srv.URL+"/list", `"v1"`, ""); r.Code != CodeUnchanged {
		t.Fatalf("304: %+v", r)
	}
}

// Size, refusal, redirect away from https, http, an unknown CA.
func TestFetchRefusals(t *testing.T) {
	var agent string
	srv, f, now := listServer(t, &agent)
	ctx := context.Background()
	if r := f.Fetch(ctx, srv.URL+"/big", "", ""); r.Code != CodeTooLarge {
		t.Fatalf("size: %+v", r.Code)
	}
	if r := f.Fetch(ctx, srv.URL+"/slow-down", "", ""); r.Code != CodeRefused || !r.RetryAfter.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("refusal: %+v", r)
	}
	if r := f.Fetch(ctx, srv.URL+"/away", "", ""); r.Code != CodeFailed {
		t.Fatalf("redirect to http: %+v", r.Code)
	}
	if r := f.Fetch(ctx, strings.Replace(srv.URL, "https", "http", 1)+"/list", "", ""); r.Code != CodeFailed {
		t.Fatal("http accepted")
	}
	strict := &Fetcher{Agent: "x", Client: &http.Client{Transport: &http.Transport{}}, Now: f.Now}
	if r := strict.Fetch(ctx, srv.URL+"/list", "", ""); r.Code != CodeFailed {
		t.Fatal("a certificate of an unknown CA was accepted")
	}
}
