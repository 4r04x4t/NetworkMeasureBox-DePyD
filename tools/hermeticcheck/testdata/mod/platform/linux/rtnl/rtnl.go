// Package rtnl is analysis test data: an N-01 backend may not import the test bed's netlink code.
package rtnl

import "nmb/internal/testbed/nl" // want:testbedimport,nlimport

var _ = nl.Version // want:init
