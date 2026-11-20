package redact

import "bytes"

// The name matcher of brief 4.1 point 2 (the content of spec/redact/names.json until B-7 is
// merged). Names compare case-insensitively with '-' and '.' read as '_'.

// Constant tables of the matcher, built once from the lists (never written after).
var (
	substringTable = byteTable(secretNames())
	anchoredTable  = byteTable(personalNames())
)

func byteTable(list []string) [][]byte {
	out := make([][]byte, len(list))
	for i, s := range list {
		out[i] = []byte(s)
	}
	return out
}

// secretNames match as a substring anywhere in the name (Python's SECRET_KEY_RE.search).
func secretNames() []string {
	return []string{"password", "passwd", "passphrase", "psk", "token", "auth_key", "authkey",
		"api_key", "apikey", "secret", "private_key", "privatekey", "preshared_key", "presharedkey",
		"credential", "authorization", "cookie", "bearer"}
}

// personalNames match only as the whole name or as its last '_'-separated words (Python's
// anchored PERSONAL_KEY_RE).
func personalNames() []string {
	return []string{"user", "username", "login", "account_id", "circuit_id", "case_id", "customer",
		"email", "chat_id", "chat_ids", "allowed_chat_ids", "domain", "fqdn", "endpoint", "hostname", "host_name",
		"from_addr", "to_addrs", "ssid"}
}

// shortNames are secret only in query strings and header-like contexts, never in the pairs rule
// or the refusal of names (4.1 point 2).
func shortNames() []string {
	return []string{"key", "sig", "signature", "auth", "session", "pass", "pwd"}
}

// exemptNames are whole names of bool switches of class P (4.1 point 2, fix round 2).
func exemptNames() []string { return []string{"share_wifi_password"} }

// maxName is the longest name compared; a longer name counts as secret (fails closed).
const maxName = 128

// nameClass is the verdict of the matcher for one name.
type nameClass uint8

const (
	namePlain nameClass = iota
	nameSecret
	namePersonal
)

// normName writes the normalized form of name into buf and returns it, or false when the name
// is longer than buf.
func normName(buf *[maxName]byte, name []byte) ([]byte, bool) {
	if len(name) > len(buf) {
		return nil, false
	}
	out := buf[:len(name)]
	for i, c := range name {
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c == '-' || c == '.':
			c = '_'
		}
		out[i] = c
	}
	return out, true
}

// classifyName is the pairs form of the matcher: secret names as substrings, personal names
// anchored, exempt whole names plain, short names plain.
func classifyName(name []byte) nameClass { return classify(name, false) }

// classify judges a name; marked says that it stood with a marker in it (its own text is given),
// which no exempt whole name does.
func classify(name []byte, marked bool) nameClass {
	var buf [maxName]byte
	n, ok := normName(&buf, name)
	if !ok {
		return nameSecret
	}
	if !hasLetter(n) || (!marked && inList(n, exemptNames())) {
		return namePlain
	}
	for _, s := range substringTable {
		if bytes.Contains(n, s) {
			return nameSecret
		}
	}
	for _, p := range anchoredTable {
		if anchoredSuffix(n, p) {
			return namePersonal
		}
	}
	return namePlain
}

// ownText returns the bytes of a name read in the view that are not bytes of a marker, and
// whether there was a marker. A name is judged on its own text: a marker in it neither makes it
// secret (the marker's letters are not the name's) nor hides the secret word around it. A name
// whose own text is longer than maxName is returned as it is (it is secret by its length); so is
// a quoted name that is longer than maxName with its markers, as it always was.
func ownText(buf *[maxName]byte, name []byte, quoted bool) ([]byte, bool) {
	if bytes.IndexByte(name, opaqueByte) < 0 {
		return name, false
	}
	if quoted && len(name) > maxName {
		return name, true
	}
	out := buf[:0]
	for _, c := range name {
		if c == opaqueByte {
			continue
		}
		if len(out) == maxName {
			return name, true
		}
		out = append(out, c)
	}
	return out, true
}

// isShortName reports whether the whole name is one of the short exact names.
func isShortName(name []byte) bool {
	var buf [maxName]byte
	n, ok := normName(&buf, name)
	return ok && inList(n, shortNames())
}

func hasLetter(n []byte) bool {
	for _, c := range n {
		if c >= 'a' && c <= 'z' {
			return true
		}
	}
	return false
}

func anchoredSuffix(n, p []byte) bool {
	if !bytes.HasSuffix(n, p) {
		return false
	}
	rest := len(n) - len(p)
	return rest == 0 || n[rest-1] == '_'
}

func inList(n []byte, list []string) bool {
	for _, s := range list {
		if string(n) == s {
			return true
		}
	}
	return false
}

// RefusedName reports whether a field or parameter name names a secret or personal value
// (F-04c 3.1 point 4; C-03's hook): the pairs form of the matcher, the same in every state of
// a Live.
func RefusedName(name string) bool { return classifyName([]byte(name)) != namePlain }
