package value

import (
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
)

// The named types of spec/types.json as the INI file writes them. The grammars here are the
// checks C-01 needs to refuse a value; the shared implementation of the named types is request
// B6 of the brief, and these checks move there when it exists.

// Limits of the named types.
const (
	ifnameMax   = 15 // IFNAMSIZ - 1
	ssidMax     = 32
	pskMin      = 8
	pskMax      = 63
	pskHex      = 64
	labelMax    = 63
	hostMax     = 253
	user64Max   = 64
	chatIDLimit = 1<<53 - 1
	ipv4Bits    = 32
	ipv6Bits    = 128
)

func named() map[string]checker {
	return map[string]checker{
		"ip":                addrOf(func(a netip.Addr) bool { return true }),
		"ipv4":              addrOf(netip.Addr.Is4),
		"ipv6":              addrOf(func(a netip.Addr) bool { return a.Is6() && !a.Is4In6() }),
		"ipv4mask":          checkMask,
		"cidr4":             prefixOf(ipv4Bits),
		"cidr6":             prefixOf(ipv6Bits),
		"mac":               checkMAC,
		"ifname":            checkIfname,
		"host":              checkHost,
		"hostport":          checkHostPort,
		"dns_label":         textOf(func(s string) bool { return label(s) }),
		"ssid":              textOf(func(s string) bool { return len(s) <= ssidMax }),
		"psk":               textOf(validPSK),
		"user64":            textOf(func(s string) bool { return len(s) <= user64Max && printableASCII(s, false) }),
		"file_name":         textOf(validFileName),
		"path":              textOf(func(s string) bool { return strings.HasPrefix(s, "/") && !strings.Contains(s, "/../") }),
		"email":             textOf(validEmail),
		"url":               checkURL,
		"chat_id":           checkChatID,
		"time":              checkTime,
		"lang":              textOf(validLang),
		"lease":             checkLease,
		"cron":              textOf(validCron),
		"user_agent":        checkUserAgent,
		"telegram_token":    textOf(validTelegramToken),
		"dyndns_token":      textOf(func(s string) bool { return printableASCII(s, false) }),
		"tailscale_key":     textOf(func(s string) bool { return strings.HasPrefix(s, "tskey-") && printableASCII(s, false) }),
		"pppoe_service":     textOf(func(s string) bool { return printableASCII(s, true) && !strings.Contains(s, `"`) }),
		"json:uplink_trust": checkUplinkTrust,
		"json:pf_rules":     checkPFRules,
		"phc":               textOf(func(s string) bool { return strings.HasPrefix(s, "$") && printableASCII(s, false) }),
	}
}

// textOf turns a grammar test into a checker whose canonical text is the value itself.
func textOf(ok func(string) bool) checker {
	return func(_ schema.Key, s string) Result {
		if !ok(s) {
			return fail(CodeType)
		}
		return good(s)
	}
}

// printableASCII: every byte 0x21-0x7e, or 0x20 too when spaces are allowed.
func printableASCII(s string, spaces bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c > 0x7e || c < 0x20 || c == ' ' && !spaces {
			return false
		}
	}
	return s != ""
}

func addrOf(kind func(netip.Addr) bool) checker {
	return func(_ schema.Key, s string) Result {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" || !kind(a) {
			return fail(CodeType)
		}
		return good(a.String())
	}
}

func checkMask(k schema.Key, s string) Result {
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is4() {
		return fail(CodeType)
	}
	b := a.As4()
	ones, bits := net.IPMask(b[:]).Size()
	if bits == 0 {
		return fail(CodeType) // not a contiguous mask
	}
	if !prefixInBounds(k, ones) {
		return fail(CodeRange)
	}
	return good(a.String())
}

func prefixInBounds(k schema.Key, n int) bool {
	return (k.PrefixMin == 0 || n >= k.PrefixMin) && (k.PrefixMax == 0 || n <= k.PrefixMax)
}

// prefixOf checks a CIDR of the family with bits; cidr_form "network" refuses host bits.
func prefixOf(bits int) checker {
	return func(k schema.Key, s string) Result {
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Addr().BitLen() != bits || p.Addr().Zone() != "" {
			return fail(CodeType)
		}
		if !prefixInBounds(k, p.Bits()) {
			return fail(CodeRange)
		}
		if k.CIDRForm == "network" && p.Masked() != p {
			return fail(CodeType)
		}
		return good(p.String())
	}
}

func checkMAC(_ schema.Key, s string) Result {
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return fail(CodeType)
	}
	return good(hw.String())
}

// checkIfname: 1-15 bytes, no "/", no ":", no white space, not "." or "..".
func checkIfname(_ schema.Key, s string) Result {
	if len(s) > ifnameMax || s == "." || s == ".." || !printableASCII(s, false) || strings.ContainsAny(s, "/:") {
		return fail(CodeType)
	}
	return good(s)
}

// label is one DNS label: letters, digits, "-", not at either end, 1-63 bytes.
func label(s string) bool {
	if s == "" || len(s) > labelMax || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func validHostName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > hostMax {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if !label(l) {
			return false
		}
	}
	return true
}

// checkHost: an IP address or a host name.
func checkHost(_ schema.Key, s string) Result {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return good(a.String())
	}
	if !validHostName(s) {
		return fail(CodeType)
	}
	return good(strings.ToLower(s))
}

// checkHostPort: a host with an optional ":port" ("[v6]:port" for IPv6).
func checkHostPort(k schema.Key, s string) Result {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return checkHost(k, strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	}
	h := checkHost(k, host)
	n, perr := strconv.Atoi(port)
	if !h.OK || perr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return fail(CodeType)
	}
	return good(net.JoinHostPort(h.Text, port))
}

func validPSK(s string) bool {
	if len(s) == pskHex {
		_, err := hexBytes(s)
		return err == nil
	}
	return len(s) >= pskMin && len(s) <= pskMax && printableASCII(s, true)
}

func hexBytes(s string) (int, error) {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune("0123456789abcdefABCDEF", rune(s[i])) {
			return i, strconv.ErrSyntax
		}
	}
	return len(s), nil
}

func validFileName(s string) bool {
	return s != "." && s != ".." && !strings.Contains(s, "/") && printableASCII(s, false)
}

// validEmail is the dot-atom form of B23: local@domain, ASCII, no quoting.
func validEmail(s string) bool {
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || strings.Contains(domain, "@") || !validHostName(domain) {
		return false
	}
	for _, atom := range strings.Split(local, ".") {
		if atom == "" || !printableASCII(atom, false) || strings.ContainsAny(atom, `"(),:;<>[\]`) {
			return false
		}
	}
	return true
}

func checkURL(k schema.Key, s string) Result {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || !printableASCII(s, false) {
		return fail(CodeType)
	}
	if len(k.Schemes) > 0 && !containsFold(k.Schemes, u.Scheme) {
		return fail(CodeType)
	}
	return good(s)
}

func containsFold(list []string, s string) bool {
	for _, w := range list {
		if strings.EqualFold(w, s) {
			return true
		}
	}
	return false
}

// checkChatID: a Telegram chat id, not 0, |id| below 2^53 (REQ-RE-0246).
func checkChatID(_ schema.Key, s string) Result {
	n, ok := parseInt(s)
	if !ok || n == 0 || n > chatIDLimit || n < -chatIDLimit {
		return fail(CodeType)
	}
	return good(strconv.FormatInt(n, 10))
}

func validLang(s string) bool {
	main, region, has := strings.Cut(s, "-")
	if len(main) < 2 || len(main) > 3 || !lettersOnly(main) {
		return false
	}
	return !has || len(region) >= 2 && len(region) <= 8 && printableASCII(region, false)
}

func lettersOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// validCron: five fields of digits, "*", ",", "-" and "/".
func validCron(s string) bool {
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return false
	}
	bounds := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, f := range fields {
		for _, item := range strings.Split(f, ",") {
			if !cronItem(item, bounds[i][0], bounds[i][1]) {
				return false
			}
		}
	}
	return true
}

// cronItem is "*", "a" or "a-b" within [lo, hi], optionally "/n" with n >= 1.
func cronItem(item string, lo, hi int) bool {
	base, step, hasStep := strings.Cut(item, "/")
	if hasStep {
		n, err := strconv.Atoi(step)
		if err != nil || n < 1 || n > hi || strings.Trim(step, "0123456789") != "" {
			return false
		}
	}
	if base == "*" {
		return true
	}
	a, b, isRange := strings.Cut(base, "-")
	x, okA := cronNum(a, lo, hi)
	if !isRange {
		return okA
	}
	y, okB := cronNum(b, lo, hi)
	return okA && okB && x <= y
}

func cronNum(s string, lo, hi int) (int, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= lo && n <= hi
}

// checkUserAgent: the RFC 9110 grammar (ValidUserAgent).
func checkUserAgent(_ schema.Key, s string) Result {
	if !ValidUserAgent(s) {
		return fail(CodeUserAgent)
	}
	return good(s)
}

// validTelegramToken: "<digits>:<30 or more of [A-Za-z0-9_-]>".
func validTelegramToken(s string) bool {
	id, secret, ok := strings.Cut(s, ":")
	if !ok || len(secret) < 30 || strings.Trim(id, "0123456789") != "" || id == "" {
		return false
	}
	for i := 0; i < len(secret); i++ {
		c := secret[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// checkJSON: one JSON value; the schemas of the json:* types are their owners' (FuzzJSONValues).
func checkJSON(s string) Result {
	if !json.Valid([]byte(s)) {
		return fail(CodeType)
	}
	return good(s)
}

// Limits of [uplink_trust] networks (F-04a 3.5.27).
const (
	trustLabelMax = 64
	trustTSMax    = 1<<53 - 1
)

// checkUplinkTrust reads the networks the owner marked as own: a JSON array of at most 32
// objects with exactly id (network_id), label (at most 64 bytes) and marked_ts; written in the
// canonical member order.
func checkUplinkTrust(_ schema.Key, s string) Result {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var entries []migrate.TrustEntry
	if err := dec.Decode(&entries); err != nil || dec.More() || len(entries) > migrate.MaxTrustEntries {
		return fail(CodeType)
	}
	for _, e := range entries {
		if !migrate.IsNetworkID(e.ID) || len(e.Label) > trustLabelMax || hasControl(e.Label) ||
			e.MarkedTS < 0 || e.MarkedTS > trustTSMax {
			return fail(CodeType)
		}
	}
	text, err := migrate.EncodeTrust(entries)
	if err != nil {
		return fail(CodeType)
	}
	return good(text)
}
