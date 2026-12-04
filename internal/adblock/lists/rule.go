//go:build !router

package lists

import "strings"

// RuleName reads one of the owner's allow or deny names as untrusted input (package ADB-LISTS):
// spaces around it, upper case and a final dot are dropped; "*.example.com" is taken as
// "example.com", because an entry already covers the name and every name below it (Python's
// parent match, adblock.py@ad3758c:568-619). The rest is the list entry grammar (Name).
func RuleName(s string) (string, bool) {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	n = strings.TrimPrefix(n, "*.")
	if !Name(n) {
		return "", false
	}
	return n, true
}
