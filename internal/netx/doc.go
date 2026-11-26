// Package netx is NET-min of package SPD-1 (brief SPD-1 R8-R12; a subset of F-04d 4.1.7 and a
// stand-in for N-01): the outbound sockets of the speed engines, optionally pinned to one link
// with SO_BINDTODEVICE, the link of the default route from the kernel's route files, a link's
// byte counters, and a resolver over the name servers of resolv.conf through the same dialer.
//
// It never opens a netlink socket (net.Interfaces would), never resolves a name implicitly (an
// address is an IP literal; names go through Resolver), and never guesses: a missing route, a
// missing counter or a resolv.conf without a name server is an error, not a default. Every
// machine path comes from Sources, so the tests run on files of their own.
package netx
