//go:build !router

package fulld

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"nmb/internal/routerd"
	"nmb/internal/status"
	"nmb/internal/web/api/links"
	"nmb/internal/web/server"
	"nmb/platform"
	"nmb/platform/linux/rtnl"
)

// The network links of the general build (package N-01b part 2, brief docs/briefs/N-01.md 3.1-3.5,
// 3.12): the daemon keeps a read-only link watcher (platform/linux/rtnl; reads need no
// capability) and shows it in its record (net_watch, net_links, net_resyncs, net_events) and in
// the owner's web area links.list; nmbd --status adds a links section from its own read of the
// kernel. Nothing here changes a link, an address or a route.

// netReasonGone is the reason when the watcher stopped after it started.
const netReasonGone = "watch_stopped"

// netState is the daemon's link watcher.
type netState struct {
	mu     sync.Mutex
	w      *rtnl.Watcher
	reason string // why there is no watcher ("": it runs)
}

// startNet opens the backend and the watcher and runs it for the daemon's life. A failure
// (seccomp, an old kernel) leaves the reason; the daemon runs on without links.
func startNet() *netState {
	n := &netState{}
	b, err := rtnl.Open()
	if err != nil {
		n.reason = reasonOf(err)
		return n
	}
	w, err := rtnl.NewWatcher(b)
	if err != nil {
		_ = b.Close()
		n.reason = reasonOf(err)
		return n
	}
	n.w = w
	go func() {
		err := w.Run(context.Background())
		_ = b.Close()
		n.mu.Lock()
		defer n.mu.Unlock()
		n.reason = netReasonGone
		if err != nil {
			n.reason = reasonOf(err)
		}
	}()
	return n
}

// reasonOf is a code for the record: the platform error's code and errno ("permission_eperm").
func reasonOf(err error) string {
	var pe *platform.Error
	if errors.As(err, &pe) {
		if pe.Errno != "" {
			return pe.Code + "_" + strings.ToLower(pe.Errno)
		}
		return pe.Code
	}
	return "failed"
}

// snapshot is the newest snapshot and the reason when there is none or the watch ended.
func (n *netState) snapshot() (*rtnl.Snapshot, string) {
	n.mu.Lock()
	reason := n.reason
	n.mu.Unlock()
	if reason != "" || n.w == nil {
		return nil, reason
	}
	s := n.w.Current()
	if s == nil {
		return nil, "starting"
	}
	return s, ""
}

// members are the record's members of the watcher.
func (n *netState) members() []status.Member {
	s, reason := n.snapshot()
	if s == nil {
		return []status.Member{{Name: "net_watch", Value: reason}}
	}
	return []status.Member{{Name: "net_watch", Value: "ok"}, {Name: "net_links", Value: int64(len(s.Links))},
		{Name: "net_resyncs", Value: int64(min(s.Resyncs, maxFigure))}, {Name: "net_events", Value: int64(min(s.Events, maxFigure))}}
}

// maxFigure caps a counter in the record (a JSON-safe integer).
const maxFigure = 1<<53 - 1

// view is links.list's answer, with addresses (owner only).
func (n *netState) view() links.View {
	s, reason := n.snapshot()
	if s == nil {
		return links.View{State: links.StateUnknown, Reason: reason, Links: []links.Link{}}
	}
	return links.View{State: links.StateOK, Links: linkRows(s, true), Resyncs: s.Resyncs, Events: s.Events}
}

// operName names an IF_OPER_* value (linux/if.h).
func operName(v uint8) string {
	names := [...]string{"unknown", "notpresent", "down", "lowerlayerdown", "testing", "dormant", "up"}
	if int(v) < len(names) {
		return names[v]
	}
	return "unknown"
}

// linkRows is the snapshot's links by index; addresses only when withAddrs.
func linkRows(s *rtnl.Snapshot, withAddrs bool) []links.Link {
	idx := make([]int32, 0, len(s.Links))
	for i := range s.Links {
		idx = append(idx, i)
	}
	slices.Sort(idx)
	out := make([]links.Link, 0, len(idx))
	for _, i := range idx {
		l := s.Links[i]
		row := links.Link{Name: l.Name, Index: l.Index, Kind: l.Kind, AdminUp: l.AdminUp(), OperState: operName(l.OperState),
			Addresses: []string{}, DefaultRoutes: defaults(s, i)}
		if l.HasCarrier {
			c := l.Carrier
			row.Carrier = &c
		}
		_, row.UsableV4 = s.UsableAddr(i, 4)
		_, row.UsableV6 = s.UsableAddr(i, 6)
		if withAddrs {
			row.Addresses = addrsOf(s, i)
		}
		out = append(out, row)
	}
	return out
}

func addrsOf(s *rtnl.Snapshot, link int32) []string {
	out := []string{}
	for _, a := range s.Addrs {
		if a.Link == link {
			out = append(out, a.Prefix.String())
		}
	}
	return out
}

// defaults are the default routes through the link (a multipath route's hops count each).
func defaults(s *rtnl.Snapshot, link int32) []links.DefaultRoute {
	out := []links.DefaultRoute{}
	add := func(r rtnl.Route, gw fmt.Stringer, valid bool, flags uint32) {
		d := links.DefaultRoute{Family: 4, Metric: r.Metric, Owned: r.Owned(), Dead: flags&(rtnl.RouteDead|rtnl.RouteLinkDown) != 0}
		if r.Family == 10 {
			d.Family = 6
		}
		if valid {
			g := gw.String()
			d.Gateway = &g
		}
		out = append(out, d)
	}
	for _, r := range s.Routes {
		if !r.Default() || r.Table != rtnl.TableMain {
			continue
		}
		if r.Link == link {
			add(r, r.Gateway, r.Gateway.IsValid(), r.Flags)
		}
		for _, h := range r.Hops {
			if h.Link == link {
				add(r, h.Gateway, h.Gateway.IsValid(), h.Flags)
			}
		}
	}
	return out
}

// linksArea registers links.list over the daemon's watcher.
func linksArea(n *netState) area {
	return func(srv *server.Server, _ routerd.GeneralParts) error {
		a, err := links.New(n.view)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// linksOut adds the links section to each Write of the status client's answer: the client's own
// read of the kernel (no capability), without addresses (the --status output may be shared).
type linksOut struct {
	to   io.Writer
	read func() ([]links.Link, error)
	json bool
}

func (w *linksOut) Write(p []byte) (int, error) {
	rows, err := w.read()
	var line string
	var value any = rows
	if err != nil {
		line, value = "links: unknown ("+reasonOf(err)+")\n", map[string]string{"state": links.StateUnknown, "reason": reasonOf(err)}
	} else {
		line = linksText(rows)
	}
	if _, err := w.to.Write(WithMember(p, "links", value, line, w.json)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// readLinks is one full read of the kernel by the status client.
func readLinks() ([]links.Link, error) {
	b, err := rtnl.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = b.Close() }()
	// A context without a deadline: each request ends after nl.DefaultTimeout of silence.
	s, err := b.Snapshot(context.Background())
	if err != nil {
		return nil, err
	}
	rows := linkRows(s, false)
	for i := range rows {
		rows[i].Addresses = nil
	}
	return rows, nil
}

// linksText is the plain form, one line per link.
func linksText(rows []links.Link) string {
	var b strings.Builder
	yn := func(v bool) string {
		if v {
			return "yes"
		}
		return "no"
	}
	for _, r := range rows {
		kind := r.Kind
		if kind == "" {
			kind = "physical"
		}
		fmt.Fprintf(&b, "link %s: index=%d kind=%s up=%s oper=%s ipv4=%s ipv6=%s", sanitize(r.Name), r.Index,
			sanitize(kind), yn(r.AdminUp), r.OperState, yn(r.UsableV4), yn(r.UsableV6))
		if r.Carrier != nil {
			b.WriteString(" carrier=" + yn(*r.Carrier))
		}
		for _, d := range r.DefaultRoutes {
			fmt.Fprintf(&b, " default%d(metric=%d", d.Family, d.Metric)
			if d.Dead {
				b.WriteString(",linkdown")
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// sanitize keeps a kernel name printable: a link's name is the kernel's, any byte but '/' and
// white space; control and non-ASCII bytes are shown as '?'.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '!' || r > '~' {
			return '?'
		}
		return r
	}, s)
}
