// Package reserved is analysis test data: a package on the initialisation list. Its functions do
// no I/O by that list, so package initialisation elsewhere may call them without the checker
// following their bodies (the method calls here would otherwise be refused).
package reserved

import "net/netip"

// Host returns an address of the documentation block for a name.
func Host(name string) netip.Addr {
	_ = name
	return netip.MustParsePrefix("192.0.2.0/24").Addr().Next()
}
