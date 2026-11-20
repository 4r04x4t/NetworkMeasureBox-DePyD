package redact_test

import (
	"net/url"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// FZ-05: the URL detector agrees with net/url.Parse on userinfo and secret query names: a
// password or a secret parameter's value that net/url reads is absent from the output.
func FuzzURL(f *testing.F) {
	f.Add("https://user:pw-q7x-long@h.example.test/a?token=tq7x9&x=1#f")
	f.Add(schemeURL("A", "token=q7x9"))
	f.Add(schemeURL("redis", "password=hunter22x/0"))
	f.Add(schemeURL("x", "apikey:Zq7x9Lk2Pm"))
	f.Add("http://a@b.example.test/?api_key=k7&sig=s9")
	f.Add(schemeURL("A+", ":0000@0")) // 916cefadba512673: a scheme may end in '+', '-' or '.'
	s, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" || strings.ContainsAny(raw, " \t\n\"'<>[]{}(),;\\") {
			return
		}
		out := scrub(s, raw)
		if pw, ok := u.User.Password(); ok && len(pw) >= 4 && strings.Contains(out, ":"+pw+"@") {
			t.Errorf("the userinfo password is in the output")
		}
		for name, vals := range u.Query() {
			if redact.RefusedName(name) || isShort(name) {
				checkQueryValues(t, out, name, vals)
			}
		}
	})
}

func checkQueryValues(t *testing.T, out, name string, vals []string) {
	for _, v := range vals {
		if len(v) >= 4 && strings.Contains(out, name+"="+url.QueryEscape(v)) {
			t.Errorf("the value of %q is in the output", name)
		}
	}
}

func isShort(name string) bool {
	switch strings.ToLower(name) {
	case "key", "sig", "signature", "auth", "session", "pass", "pwd":
		return true
	}
	return false
}
