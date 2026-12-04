package firewall

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"nmb/platform/linux/nft"
)

// G3C-09: with the iPerf3 server on, TCP 5201 opens on the owner's link in both input chains,
// before their final drop, and on no other link; off, the model is as before; router mode adds
// nothing (its LAN already reaches the box, its uplinks stay closed).
func TestIperf3Open(t *testing.T) {
	on := false
	b := &fakeBackend{}
	c := &Controller{Backend: b, State: filepath.Join(t.TempDir(), "owner.json"), Enforce: func() (bool, string) { return true, "" },
		Conns: conns("192.0.2.10:22"), Iperf3: func() bool { return on }}
	c.Step(context.Background(), snap())
	if txt := text(b.applied[len(b.applied)-1]); strings.Contains(txt, "dport 5201 accept") || c.Status().Iperf3 {
		t.Fatal("open while off")
	}
	on = true
	c.Step(context.Background(), snap())
	last := b.applied[len(b.applied)-1]
	if !c.Status().Iperf3 || len(last) != 2 {
		t.Fatalf("status %+v, %d tables", c.Status(), len(last))
	}
	for _, tb := range last {
		rs := tb.Chains[0].Rules
		txt := nft.Text(tb)
		if strings.Count(txt, "dport 5201 accept") != 1 || !strings.Contains(txt, `iifname "eth0" meta l4proto 6 th dport 5201 accept`) ||
			rs[len(rs)-1].Stmt != nft.Drop || len(rs[len(rs)-1].Match) != 0 {
			t.Errorf("%s:\n%s", tb.Name, txt)
		}
	}
	r := RouterModel(Roles(snap()), []string{"eth0"}, RouterLinks{WAN: "eth0", LAN: "docker0"})
	if strings.Contains(text(r), "dport 5201 accept") {
		t.Error("router model opened 5201 itself")
	}
}

func text(ts []nft.Table) string {
	s := ""
	for _, tb := range ts {
		s += nft.Text(tb)
	}
	return s
}
