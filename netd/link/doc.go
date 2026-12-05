// Package link is netd's link policy (brief N-01 3.3-3.6, 3.9, 3.10): the measuring link, the
// default-route metrics, dead default routes, the box's resolver content, the mode candidate's
// debounce and the tuning profiles at start. It reads only platform values (the rtnl snapshot,
// the tune profiles) and the injected clock; every writer is behind a small interface so the
// tests use fakes.
package link
