package wire

// The strict box id rule (brief S-13 5.2, S13-R4): "nmb-", then only ASCII letters, digits and
// "-", 10 to 40 bytes in all. It is this package's own copy of internal/identity.CheckNative,
// because the collector links no box package; TestBoxUIDAgreesWithIdentity and FuzzBoxUID feed
// both with the same inputs so they cannot drift. Python's own rule (prefix and a count of
// characters) is never used: it passes "nmb-/../../x".
const (
	uidPrefix   = "nmb-"
	minUIDBytes = 10
	maxUIDBytes = 40
)

// BoxUIDValid reports whether id passes the strict rule.
func BoxUIDValid(id []byte) bool {
	if len(id) < minUIDBytes || len(id) > maxUIDBytes || string(id[:len(uidPrefix)]) != uidPrefix {
		return false
	}
	for _, c := range id {
		if !isUIDByte(c) {
			return false
		}
	}
	return true
}

func isUIDByte(c byte) bool {
	return c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
