//go:build !router

package fulld

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/api/links"
)

const netHang = 20 * time.Second

// N-01b part 2 (brief N-01 3.1-3.5, T-N01-02, REQ-RM-0021; orchestrator decisions 2026-12-03):
// the daemon's watcher in a namespace gives the record members net_*, the owner's links.list
// view with names, addresses and the default route, never a MAC; nmbd --status's links
// section is the client's own read, without addresses.
func TestNetLinksInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		wan := netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 1), 24)
		b.Addr(a, "v0", wan)
		b.Route(a, netip.MustParsePrefix("0.0.0.0/0"), reserved.IPv4(reserved.BlockBoxWAN, 2))
		var n *netState
		if err := a.Do(func() error { n = startNet(); return nil }); err != nil {
			t.Fatal(err)
		}
		if n.w == nil {
			t.Fatalf("watcher not started: %s", n.reason)
		}
		v := waitView(t, n, func(v links.View) bool { return findLink(v.Links, "v0") != nil })
		row := findLink(v.Links, "v0")
		if len(row.Addresses) != 1 || row.Addresses[0] != wan.String() || !row.UsableV4 || len(row.DefaultRoutes) != 1 {
			t.Errorf("v0 row %+v", row)
		}
		body, _ := json.Marshal(v)
		if bytes.Contains(body, []byte("mac")) || bytes.Contains(body, []byte(a.Link("v0").MAC.String())) {
			t.Errorf("a MAC in the view: %s", body)
		}
		checkMembers(t, n)
		checkStatusSection(t, a)
	})
}

func waitView(t *testing.T, n *netState, ok func(links.View) bool) links.View {
	t.Helper()
	ctx := tier.RealDeadline(t, netHang)
	ch := n.w.Notices()
	for {
		if v := n.view(); v.State == links.StateOK && ok(v) {
			return v
		}
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("the view never showed the link: %+v", n.view())
		}
	}
}

func findLink(rows []links.Link, name string) *links.Link {
	for i := range rows {
		if rows[i].Name == name {
			return &rows[i]
		}
	}
	return nil
}

func checkMembers(t *testing.T, n *netState) {
	t.Helper()
	m := n.members()
	if len(m) != 4 || m[0].Name != "net_watch" || m[0].Value != "ok" || m[1].Value.(int64) < 2 {
		t.Errorf("members %+v", m)
	}
}

func checkStatusSection(t *testing.T, a *netns.Node) {
	t.Helper()
	var plain, js bytes.Buffer
	err := a.Do(func() error {
		w := &linksOut{to: &plain, read: readLinks}
		if _, err := w.Write([]byte("state: ok\n")); err != nil {
			return err
		}
		wj := &linksOut{to: &js, read: readLinks, json: true}
		_, err := wj.Write([]byte("{\"state\":\"ok\"}\n"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.String(), "link v0: index=") || !strings.Contains(plain.String(), "ipv4=yes") ||
		!strings.Contains(plain.String(), "default4(metric=0)") {
		t.Errorf("plain section:\n%s", plain.String())
	}
	var got struct {
		Links []links.Link `json:"links"`
	}
	if err := json.Unmarshal(js.Bytes(), &got); err != nil || findLink(got.Links, "v0") == nil {
		t.Fatalf("json section %s: %v", js.String(), err)
	}
	if r := findLink(got.Links, "v0"); len(r.Addresses) != 0 {
		t.Errorf("addresses in --status: %v", r.Addresses)
	}
}

// Without a watcher the record says why and the view is unknown, never an empty list that
// looks measured.
func TestNetStateWithoutWatcher(t *testing.T) {
	n := &netState{reason: "permission_eperm"}
	if m := n.members(); len(m) != 1 || m[0].Value != "permission_eperm" {
		t.Errorf("members %+v", m)
	}
	if v := n.view(); v.State != links.StateUnknown || v.Reason != "permission_eperm" {
		t.Errorf("view %+v", v)
	}
	if s := sanitize("a\x1bb\xffc"); s != "a?b?c" {
		t.Errorf("sanitize %q", s)
	}
}
