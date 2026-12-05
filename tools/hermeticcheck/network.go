package main

import (
	"go/ast"
	"go/token"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/testbed/reserved"
)

// dialCalls are the network calls of the standard library, each with the position of its
// address, host or URL argument (5.8): dialling, listening, name lookups and HTTP requests.
func dialCalls() map[string]map[string]int {
	return map[string]map[string]int{
		"net": {"Dial": 1, "DialTimeout": 1, "Listen": 1, "ListenPacket": 1, "ResolveTCPAddr": 1,
			"ResolveUDPAddr": 1, "ResolveIPAddr": 1, "LookupHost": 0, "LookupIP": 0, "LookupAddr": 0,
			"LookupCNAME": 0, "LookupMX": 0, "LookupNS": 0, "LookupTXT": 0, "LookupSRV": 2},
		"net/http":   {"Get": 0, "Head": 0, "Post": 0, "PostForm": 0, "NewRequest": 1, "NewRequestWithContext": 2},
		"net/smtp":   {"Dial": 0, "SendMail": 0},
		"crypto/tls": {"Dial": 1, "DialWithDialer": 2},
	}
}

// dialMethods are method names whose address argument is checked on any receiver (net.Dialer,
// net.ListenConfig, net.Resolver, tls.Dialer): the checker has no types, so it is strict.
func dialMethods() map[string]int {
	return map[string]int{"Dial": 1, "DialContext": 2, "DialTLSContext": 2, "Listen": 2, "ListenPacket": 2,
		"LookupHost": 1, "LookupIP": 2, "LookupIPAddr": 1, "LookupNetIP": 2, "LookupAddr": 1,
		"LookupCNAME": 1, "LookupMX": 1, "LookupNS": 1, "LookupTXT": 1, "LookupSRV": 3}
}

// urlMethods are the request methods of http.Client (http.DefaultClient included): on any
// receiver, a literal argument that is a URL is checked. Other arguments (a header name for
// Header.Get) are left to the literal rule.
func urlMethods() []string { return []string{"Get", "Head", "Post", "PostForm"} }

// checkDial checks the address argument of a network call in a test file.
func checkDial(r reporter, c *ast.CallExpr) {
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	p := r.f.pkgOf(s.X)
	idx, ok := dialCalls()[p][s.Sel.Name]
	if !ok && p == "" {
		idx, ok = dialMethods()[s.Sel.Name]
	}
	if ok && idx < len(c.Args) && isNetworkName(c.Args[idx]) && idx+1 < len(c.Args) {
		idx++ // a method Dial(ctx, network, address) of a seam: the address follows the network
	}
	switch {
	case ok && idx < len(c.Args):
		checkAddressArg(r, c.Args[idx], false)
	case p == "" && slices.Contains(urlMethods(), s.Sel.Name) && len(c.Args) > 0:
		checkAddressArg(r, c.Args[0], true)
	}
}

// isNetworkName reports a literal network name of the net package ("tcp", "udp6", "unix"): it is
// never an address, so a call whose checked argument is one carries the address in the next.
func isNetworkName(a ast.Expr) bool {
	lit, ok := a.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	v, err := strconv.Unquote(lit.Value)
	return err == nil && slices.Contains([]string{"tcp", "tcp4", "tcp6", "udp", "udp4", "udp6",
		"ip", "ip4", "ip6", "unix", "unixgram", "unixpacket"}, v)
}

func checkAddressArg(r reporter, a ast.Expr, urlOnly bool) {
	lit, ok := a.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	v, err := strconv.Unquote(lit.Value)
	if err != nil || (urlOnly && !strings.Contains(v, "://")) {
		return
	}
	if !addressAllowed(v) {
		r.add(lit.Pos(), RuleDial, "dials, listens on or looks up "+strconv.Quote(v)+
			": only loopback, reserved addresses and names that never resolve publicly (.test, .example, .invalid, localhost)")
	}
}

// addressAllowed accepts host:port, a host or a URL whose host is loopback, a reserved address,
// or a name that can never resolve to a public address. The documentation domains example.com,
// .net and .org are refused here: IANA serves them.
func addressAllowed(v string) bool {
	if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") {
		return true // a request path with no host (a handler's test request) dials nothing
	}
	host := v
	if u, err := url.Parse(v); err == nil && u.Host != "" {
		host = u.Hostname()
	} else if h, _, err := net.SplitHostPort(v); err == nil {
		host = h
	}
	return hostAllowed(host)
}

func hostAllowed(host string) bool {
	if host == "" {
		return false // all interfaces
	}
	if reserved.NoPublicAddress(host) {
		return true
	}
	a, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	return err == nil && reserved.IsReserved(a)
}

// Host-name patterns of the literal rule (case-insensitive): the host of a URL, a word that may
// hold a name, a whole host:port and a whole dotted name.
const (
	urlHostPattern  = `(?i)\b[a-z][a-z0-9+.-]*://(?:[^/\s?#@"']*@)?(\[[0-9a-f:.]+\]|[^/\s?#:"'\[\]]+)`
	wordPattern     = `[A-Za-z0-9._:@/-]+`
	labelsPattern   = `(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+`
	hostPortPattern = `(?i)^(` + labelsPattern + `([a-z][a-z0-9-]*)):\d{1,5}$`
	bareNamePattern = `(?i)^(` + labelsPattern + `([a-z]{2,63}))$`
)

// publicTLDs are the top-level names a bare dotted word is taken as a host name for: the common
// public ones. A dotted identifier such as python.db.live or nmb.conf is not a host name; a host
// below another top-level name is found in a URL, in host:port and as a network call's argument.
func publicTLDs() []string {
	return []string{"com", "net", "org", "io", "info", "biz", "me", "dev", "app", "cloud", "google", "ai",
		"co", "xyz", "eu", "de", "hu", "at", "ch", "nl", "uk", "fr", "ru", "cn", "jp", "us", "tv"}
}

// sourceSuffixes are file name extensions that, before ":<n>", make a file and a line number
// ("x.go:3" in test output), not a host and a port.
func sourceSuffixes() []string {
	return []string{"go", "c", "h", "s", "py", "sh", "rs", "js", "ts", "md", "txt", "json", "yaml", "yml", "toml",
		"conf", "cfg", "ini", "log", "sql", "html", "css", "tsv", "csv", "xml", "mod", "sum", "service", "tmpl"}
}

// hostTokens finds host names in a literal that are not reserved (5.8: literal host names not
// from internal/testbed/reserved). In a URL or host:port the name must never resolve publicly;
// a bare name may also be a documentation name (example.com), which is data, not a place. Words
// with "/" (paths, module paths) or "@" (mail addresses: privscan's rule) are not bare names.
func hostTokens(v string) []string {
	var out []string
	for _, m := range regexp.MustCompile(urlHostPattern).FindAllStringSubmatch(v, -1) {
		if !hostAllowed(m[1]) && !isAddressLiteral(m[1]) {
			out = append(out, m[1])
		}
	}
	hostPort, bare := regexp.MustCompile(hostPortPattern), regexp.MustCompile(bareNamePattern)
	for _, w := range regexp.MustCompile(wordPattern).FindAllString(v, -1) {
		if strings.ContainsAny(w, "/@") {
			continue
		}
		w = strings.TrimRight(w, ".:")
		if m := hostPort.FindStringSubmatch(w); m != nil {
			if !hostAllowed(m[1]) && !slices.Contains(sourceSuffixes(), strings.ToLower(m[2])) {
				out = append(out, m[1])
			}
		} else if m := bare.FindStringSubmatch(w); m != nil && slices.Contains(publicTLDs(), strings.ToLower(m[2])) &&
			!reserved.IsReservedName(m[1]) {
			out = append(out, m[1])
		}
	}
	return dedupeStrings(out)
}

// isAddressLiteral reports an IP address in a URL or host:port: the address rules judge it.
func isAddressLiteral(h string) bool {
	_, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(h, "["), "]"))
	return err == nil
}

func dedupeStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
