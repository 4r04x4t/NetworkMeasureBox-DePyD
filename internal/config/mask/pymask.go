package mask

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// The matchers of nmb/common/redact.py@ad3758c:11-19 (SECRET_KEY_RE, PERSONAL_KEY_RE).
var (
	pySecretWords = []string{"password", "passwd", "passphrase", "psk", "token", "auth_?key", "api_?key",
		"secret", "private_?key", "preshared_?key", "credential"}
	pyPersonalWords = []string{"user", "username", "login", "account_id", "circuit_id", "case_id", "customer",
		"from_addr", "to_addrs", "email", "allowed_chat_ids", "chat_id", "chat_ids", "domain", "fqdn",
		"public_endpoint", "endpoint", "host_name", "hostname"}
	pySecretKey   = regexp.MustCompile(`(?i)(` + strings.Join(pySecretWords, "|") + `)`)
	pyPersonalKey = regexp.MustCompile(`(?i)(^|_)(` + strings.Join(pyPersonalWords, "|") + `)$`)
)

// PythonMask is Python's mask_secrets (config.py@ad3758c:87-105): lines split as str.splitlines
// does, "^(\s*)([A-Za-z0-9_.-]+)(\s*=\s*)(.*)$" with Python's Unicode \s, the value replaced by
// the mark when the key matches the secret or personal matcher and the value is not blank, the
// indented non-blank lines after a masked line dropped, joined with LF and one final LF. Its
// faults are kept on purpose (":" lines are copied in clear): it exists to recognise a copy
// Python wrote, never to write one (O-F04-171).
func PythonMask(text string) string {
	var out []string
	masking := false
	for _, line := range pySplitLines(text) {
		if masking && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && pyStrip(line) != "" {
			continue
		}
		masking = false
		if lead, key, sep, val, ok := pyConfigLine(line); ok && pyStrip(val) != "" &&
			(pySecretKey.MatchString(key) || pyPersonalKey.MatchString(key)) {
			line = lead + key + sep + Mark
			masking = true
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}

// pyConfigLine matches _CONFIG_LINE. Backtracking cannot change the split: key characters are
// neither whitespace nor "=".
func pyConfigLine(line string) (lead, key, sep, val string, ok bool) {
	i := pySpaceEnd(line, 0)
	j := i
	for j < len(line) && isKeyByte(line[j]) {
		j++
	}
	if j == i {
		return "", "", "", "", false
	}
	k := pySpaceEnd(line, j)
	if k >= len(line) || line[k] != '=' {
		return "", "", "", "", false
	}
	m := pySpaceEnd(line, k+1)
	return line[:i], line[i:j], line[j:m], line[m:], true
}

func isKeyByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}

// pySpaceEnd returns the index after the Python whitespace that starts at i.
func pySpaceEnd(s string, i int) int {
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && n == 1) || !pyIsSpace(r) {
			break
		}
		i += n
	}
	return i
}

// pyIsSpace is str.isspace for one character (Py_UNICODE_ISSPACE).
func pyIsSpace(r rune) bool {
	switch {
	case r >= 0x09 && r <= 0x0D, r >= 0x1C && r <= 0x20, r == 0x85, r == 0xA0, r == 0x1680,
		r >= 0x2000 && r <= 0x200A, r == 0x2028, r == 0x2029, r == 0x202F, r == 0x205F, r == 0x3000:
		return true
	}
	return false
}

// pyStrip is str.strip().
func pyStrip(s string) string { return strings.TrimFunc(s, pyIsSpace) }

// pyIsLineBreak is a separator of str.splitlines.
func pyIsLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', 0x0B, 0x0C, 0x1C, 0x1D, 0x1E, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// pySplitLines is str.splitlines(): "\r\n" is one break, a final break gives no empty line.
func pySplitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && n == 1) || !pyIsLineBreak(r) {
			i += n
			continue
		}
		out = append(out, s[start:i])
		if r == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			n = 2
		}
		i += n
		start = i
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}
