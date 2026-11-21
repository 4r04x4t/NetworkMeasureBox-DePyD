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
	f.Add(schemeURL("A+", ":0000@0"))             // 916cefadba512673: a scheme may end in '+', '-' or '.'
	f.Add(schemeURL("A", ":AAAA@0#:AAAA@"))       // 3beb3b4babe432f7: the fragment repeats the userinfo's text
	f.Add(schemeURL("A", "0?key=0000&0key=0000")) // third check: the value again under a name that only ends in a short name
	f.Add(schemeURL("A", "0?sig=0000#sig=0000"))  // and in the fragment, which is no query
	f.Add(schemeURL("A", "0/sig=0000?sig=0000"))  // and in the path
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
		if pw, ok := u.User.Password(); ok && len(pw) >= 4 && strings.Contains(authority(out), ":"+pw+"@") {
			t.Errorf("the userinfo password is in the output")
		}
		for name, vals := range u.Query() {
			if redact.RefusedName(name) || isShort(name) {
				checkQueryValues(t, out, name, vals)
			}
		}
	})
}

// authority is the part of a URL in which net/url reads the userinfo: from "://" to the first
// '/', '?' or '#'. Rule 2 of 4.4 masks the userinfo, a place and not a value: the same bytes in
// the path, the query or the fragment are no password ("A://:AAAA@0#:AAAA@" keeps its fragment).
func authority(u string) string {
	_, rest, _ := strings.Cut(u, "://")
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// checkQueryValues looks for a parameter name=value in the query of the output, where net/url
// reads one: between the first '?' and the '#', one parameter between two '&'. Rule 3 of 4.4
// masks the value of a parameter, a place and not a value: the same text in the path, in the
// fragment or behind a longer name ("?key=0000&0key=0000") is no value of that parameter.
func checkQueryValues(t *testing.T, out, name string, vals []string) {
	for _, v := range vals {
		if len(v) >= 4 && hasParam(out, name+"="+url.QueryEscape(v)) {
			t.Errorf("the value of %q is in the output", name)
		}
	}
}

func hasParam(out, param string) bool {
	out, _, _ = strings.Cut(out, "#")
	_, query, _ := strings.Cut(out, "?")
	for _, p := range strings.Split(query, "&") {
		if p == param {
			return true
		}
	}
	return false
}

func isShort(name string) bool {
	switch strings.ToLower(name) {
	case "key", "sig", "signature", "auth", "session", "pass", "pwd":
		return true
	}
	return false
}
