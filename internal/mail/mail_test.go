package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func sample() Message {
	return Message{From: "box@example.test", To: []string{"owner@example.test", "isp@example.test"}, Subject: "Report – box-1",
		Text: "summary\n", HTML: []byte("<p>dossier</p>"), Date: time.Unix(1_796_000_000, 0),
		Attach: []Attachment{{Name: "dossier.html", Type: "text/html", Data: []byte("<p>x</p>")}, {Name: "ping.csv", Type: "text/csv", Data: []byte("a,b\n")}}}
}

func TestCheckAddr(t *testing.T) {
	for _, ok := range []string{"a@example.test", "first.last+tag@sub.example.test"} {
		if CheckAddr(ok) != nil {
			t.Error(ok)
		}
	}
	for _, bad := range []string{"", "a", "a@b", "a@example.test\r\nBcc: x@example.test", "a@example.test\n", "A <a@example.test>",
		"a@example.test, b@example.test", "a b@example.test", "\"a\"@example.test", "a@@example.test", "a@exa_mple.test",
		"a@example.test\x00", "ä@example.test", "a@-x.test", strings.Repeat("a", 65) + "@example.test"} {
		if CheckAddr(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if l, err := ParseList(" a@example.test, b@example.test "); err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	for _, bad := range []string{"", "a@example.test\r\n", "a@example.test,\tb@example.test", "a@example.test,", "a@example.test,A@example.test", strings.Repeat("a@example.test,", 11)} {
		if _, err := ParseList(bad); err == nil {
			t.Errorf("list %q passed", bad)
		}
	}
}

func TestCheckSubject(t *testing.T) {
	for _, bad := range []string{"", "a\r\nBcc: x", "a\n", "a\x00", "a\u0085", "a ", strings.Repeat("x", MaxSubject+1), "\xff"} {
		if CheckSubject(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if CheckSubject("Bericht – Box 1 ✓") != nil {
		t.Error("UTF-8 refused")
	}
}

func TestBuild(t *testing.T) {
	raw, err := Build(sample())
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	head, _, _ := strings.Cut(s, "\r\n\r\n")
	if strings.Count(head, "\r\n") != 6 || !strings.Contains(head, "Subject: =?utf-8?q?") || !strings.Contains(s, `filename="ping.csv"`) ||
		!strings.Contains(s, "multipart/alternative") || strings.Contains(s, "\n\n") {
		t.Fatalf("%s", s)
	}
	for _, f := range []func(*Message){
		func(m *Message) { m.From = "x@example.test\r\nBcc: e@example.test" },
		func(m *Message) { m.To = []string{"x@example.test\nBcc: e@example.test"} },
		func(m *Message) { m.To = nil },
		func(m *Message) { m.Subject = "s\r\nBcc: e@example.test" },
		func(m *Message) { m.Attach[0].Name = "a\"; x=\"b" },
		func(m *Message) { m.Attach[0].Type = "application/x-sh" },
		func(m *Message) { m.Attach[0].Data = make([]byte, MaxMessage) },
	} {
		m := sample()
		f(&m)
		if _, err := Build(m); err == nil {
			t.Errorf("built %+v", m.To)
		}
	}
}

func send(t *testing.T, s *testServer, port int, user string, roots bool) error {
	_, pool := testCert(t, "other")
	if roots {
		pool = s.roots
	}
	raw, err := Build(sample())
	if err != nil {
		t.Fatal(err)
	}
	return Send(context.Background(), Server{Host: "localhost", Port: port, User: user, Password: []byte("secret"), Roots: pool, Dial: s.dial},
		"box@example.test", []string{"owner@example.test"}, raw)
}

// A message goes over STARTTLS and over implicit TLS with the login inside TLS; a server
// without STARTTLS, an untrusted certificate and a wrong login are refused, and nothing is sent
// in the clear.
func TestSend(t *testing.T) {
	cert, pool := testCert(t, "localhost")
	for _, implicit := range []bool{false, true} {
		s := newServer(t, cert, implicit, false)
		s.roots = pool
		port := 587
		if implicit {
			port = ImplicitPort
		}
		if err := send(t, s, port, "user", true); err != nil {
			t.Fatal(implicit, err)
		}
		if !s.authPlain || s.authInClear || !strings.Contains(s.data, "Subject:") || len(s.rcpt) != 1 {
			t.Fatalf("implicit=%v auth=%v clear=%v rcpt=%v", implicit, s.authPlain, s.authInClear, s.rcpt)
		}
		if err := send(t, s, port, "", false); !errors.Is(err, ErrTLS) {
			t.Fatalf("untrusted certificate: %v", err)
		}
	}
	plain := newServer(t, cert, false, true)
	plain.roots = pool
	if err := send(t, plain, 25, "user", true); !errors.Is(err, ErrNoTLS) || plain.authPlain || plain.data != "" {
		t.Fatalf("no STARTTLS: %v auth=%v", err, plain.authPlain)
	}
	s := newServer(t, cert, false, false)
	s.roots = pool
	raw, _ := Build(sample())
	err := Send(context.Background(), Server{Host: "localhost", Port: 587, User: "user", Password: []byte("wrong"), Roots: pool, Dial: s.dial},
		"box@example.test", []string{"owner@example.test"}, raw)
	if !errors.Is(err, ErrAuth) || s.data != "" {
		t.Fatalf("wrong login: %v", err)
	}
	if err := Send(context.Background(), Server{Host: "bad host", Port: 587}, "", nil, raw); !errors.Is(err, ErrHost) {
		t.Fatal(err)
	}
}
