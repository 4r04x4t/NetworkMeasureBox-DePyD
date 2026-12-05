package mail

import (
	"bytes"
	"strings"
	"testing"
)

// No address, list or subject that passes its check can add a header or a line to a built
// message.
func FuzzHeaders(f *testing.F) {
	for _, s := range []string{"a@example.test", "a@example.test\r\nBcc: b@example.test", "A <a@example.test>", "x\ny", "a@b,c@d"} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, addr, subject string) {
		list, lerr := ParseList(addr)
		if CheckAddr(addr) == nil && strings.ContainsAny(addr, "\r\n,<> ") {
			t.Fatalf("address %q passed", addr)
		}
		if lerr == nil && strings.ContainsAny(addr, "\r\n") {
			t.Fatalf("list %q passed", addr)
		}
		if CheckSubject(subject) == nil && strings.ContainsAny(subject, "\r\n") {
			t.Fatalf("subject %q passed", subject)
		}
		if lerr != nil {
			list = []string{"a@example.test"}
		}
		m := sample()
		m.To, m.Subject = list, subject
		raw, err := Build(m)
		if err != nil {
			return
		}
		head, _, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
		if bytes.Count(raw, []byte("\n")) != bytes.Count(raw, []byte("\r\n")) {
			t.Fatalf("a bare line feed: %q", head)
		}
		names := []string{}
		for _, l := range bytes.Split(head, []byte("\r\n")) {
			n, _, _ := bytes.Cut(l, []byte(":"))
			names = append(names, string(n))
		}
		if strings.Join(names, ",") != "From,To,Subject,Date,MIME-Version,Auto-Submitted,Content-Type" {
			t.Fatalf("headers: %q", head)
		}
	})
}

func FuzzCheckHost(f *testing.F) {
	f.Add("smtp.example.test")
	f.Add("a..b")
	f.Fuzz(func(t *testing.T, h string) {
		if CheckHost(h) == nil && strings.ContainsAny(h, "\r\n :/@[]") {
			t.Fatalf("%q passed", h)
		}
	})
}
