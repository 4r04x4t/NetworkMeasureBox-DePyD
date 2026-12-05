package geoip

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParse(t *testing.T) {
	in, err := Parse([]byte(`{"ip":"203.0.113.9","city":"Szeged","country":"hu","org":"AS5483 Example"}`))
	if err != nil || in.CountryCode != "HU" || in.City != "Szeged" || in.Org != "AS5483 Example" {
		t.Fatalf("%+v %v", in, err)
	}
	for _, bad := range []string{`{"country":"H1"}`, `{"country":"HUN"}`, `{}`, `[`, `{"country":"` + strings.Repeat("A", bodyMax) + `"}`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%.40s: accepted", bad)
		}
	}
	in, _ = Parse([]byte(`{"country":"DE","org":"` + strings.Repeat("é", 60) + `"}`))
	if len(in.Org) > fieldMax || !utf8.ValidString(in.Org) || in.Org == "" {
		t.Fatalf("long org: %q", in.Org)
	}
	in, _ = Parse([]byte("{\"country\":\"DE\",\"city\":\"x`|y\",\"org\":\"a\\u0007b\"}"))
	if in.City != "" || in.Org != "" {
		t.Fatalf("unclean kept: %+v", in)
	}
}

func TestLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "nmb/1" {
			w.WriteHeader(http.StatusBadRequest)
		}
		_, _ = w.Write([]byte(`{"country":"AT"}`))
	}))
	defer srv.Close()
	hc := srv.Client()
	hc.Transport = rewrite{srv.URL, http.DefaultTransport}
	in, err := Lookup(context.Background(), hc, "nmb/1")
	if err != nil || in.CountryCode != "AT" {
		t.Fatal(in, err)
	}
	if _, err := Lookup(context.Background(), hc, ""); err == nil {
		t.Fatal("a bad status passed")
	}
}

type rewrite struct {
	base string
	rt   http.RoundTripper
}

func (r rewrite) RoundTrip(q *http.Request) (*http.Response, error) {
	u := *q.URL
	u.Scheme, u.Host = "http", strings.TrimPrefix(r.base, "http://")
	q2 := q.Clone(q.Context())
	q2.URL = &u
	return r.rt.RoundTrip(q2)
}

func TestCache(t *testing.T) {
	now := time.Unix(1000, 0)
	n := 0
	c := &Cache{Now: func() time.Time { return now }, Fetch: func(context.Context) (Info, error) {
		n++
		if n == 1 {
			return Info{}, errors.New("down")
		}
		return Info{CountryCode: "HU"}, nil
	}}
	if _, err := c.Get(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if _, err := c.Get(context.Background()); err == nil || n != 1 {
		t.Fatal("failure not kept", n)
	}
	now = now.Add(TTL)
	if in, _ := c.Get(context.Background()); in.CountryCode != "HU" || n != 2 {
		t.Fatal(in, n)
	}
	if c.Peek() != "HU" {
		t.Fatal("peek")
	}
}

func TestPeekBackground(t *testing.T) {
	done := make(chan struct{})
	c := &Cache{Now: time.Now, Fetch: func(context.Context) (Info, error) {
		defer close(done)
		return Info{CountryCode: "PL"}, nil
	}}
	if c.Peek() != "" {
		t.Fatal("peek waited")
	}
	<-done
	for range 100 {
		if c.Peek() == "PL" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("never filled")
}

func TestReg(t *testing.T) {
	out := []byte("global\ncountry HU: DFS-ETSI\n\t(2400 - 2483 @ 40), (N/A, 20), (N/A)\nphy#0\ncountry 99: DFS-UNSET\n")
	r := ParseReg(out)
	if r.Country != "HU" || r.Rule != "DFS-ETSI" || r.Unset() {
		t.Fatal(r)
	}
	if !ParseReg([]byte("country 00: DFS-UNSET")).Unset() || !ParseReg(nil).Unset() {
		t.Fatal("unset")
	}
	cases := []struct {
		set  string
		k    Reg
		geo  string
		want string
		why  string
	}{
		{"de", Reg{Country: "HU"}, "AT", "DE", OriginConfig},
		{"auto", Reg{Country: "HU"}, "AT", "HU", OriginKernel},
		{"auto", Reg{Country: "00"}, "AT", "AT", OriginGeo},
		{"", Reg{Country: "00"}, "", "00", OriginWorld},
	}
	for _, c := range cases {
		if cc, why := Effective(c.set, c.k, c.geo); cc != c.want || why != c.why {
			t.Errorf("%+v: %s %s", c, cc, why)
		}
	}
}
