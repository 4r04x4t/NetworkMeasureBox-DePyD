package netx

import (
	"errors"
	"fmt"
)

// maxLinkLen is the longest link name: IFNAMSIZ 16 less the terminating NUL.
const maxLinkLen = 15

// ErrBadLink is the error of a link name outside the ifname grammar.
var ErrBadLink = errors.New("netx: link name is not an interface name")

// ValidLink reports whether name follows the ifname grammar of F-04a 3.3 (F-04d 4.0.2):
// [A-Za-z0-9][A-Za-z0-9._-]{0,14}. It never starts with "-" or ".", has no "/" and no space,
// so it is one path component and one kernel device name.
func ValidLink(name string) bool {
	if name == "" || len(name) > maxLinkLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '.' && c != '_' && c != '-') {
			return false
		}
	}
	return true
}

// checkLink is ValidLink as an error that names the refused name quoted.
func checkLink(name string) error {
	if !ValidLink(name) {
		return fmt.Errorf("%w: %q", ErrBadLink, name)
	}
	return nil
}
