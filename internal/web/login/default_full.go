//go:build !router

package login

// The general build's factory login (package S-01h, brief docs/briefs/S-01h.md D4; owner
// decision 2026-12-03): user admin, password admin, which must be changed at the first login.
// It exists only as this built-in hash, never as a file and never through NewHash (which keeps
// the 10-byte minimum), and only in the general build: the router build compiles none of this
// file, so it keeps S-01r's rule "no login file, no login".

// DefaultPassword is the factory password; it is refused as a new password (CheckNew).
const DefaultPassword = "admin"

// defaultSalt is the fixed salt of the built-in hash (16 bytes). A fixed salt is no weakness
// here: the password is public by design.
const defaultSalt = "nmb-default-salt"

// defaultKey is PBKDF2-HMAC-SHA256(DefaultPassword, defaultSalt, Iterations, 32), base64 without
// padding; TestDefaultHashConstant recomputes it.
const defaultKey = "s7i/CcMin6NMQ/7oOIsejTcrst2HStcZE/HM9JlNOpg"

// defaultLine is the built-in hash as a file line would hold it (parsed at use, never written).
const defaultLine = scheme + "$40000$" + "bm1iLWRlZmF1bHQtc2FsdA" + "$" + defaultKey

// defaultHash is the parsed built-in hash.
func defaultHash() Hash {
	h, err := ParseHash([]byte(defaultLine))
	if err != nil {
		panic("login: the built-in default hash does not parse") // a build fault; TestDefaultHashConstant
	}
	return h
}
