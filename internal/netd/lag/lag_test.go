//go:build !router

package lag

import (
	"reflect"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

type fakeApplier struct {
	calls []string
}

func (f *fakeApplier) EnsureBond(name, mode, lacpRate string, miimonMS int) error {
	f.calls = append(f.calls, "ensure:"+name+":"+mode+":"+lacpRate)
	return nil
}

func (f *fakeApplier) Enslave(bond, iface string) error {
	f.calls = append(f.calls, "enslave:"+bond+":"+iface)
	return nil
}

func (f *fakeApplier) DeleteBond(name string) error {
	f.calls = append(f.calls, "delete:"+name)
	return nil
}

func TestParseAndReconcile(t *testing.T) {
	if p, err := Parse(map[string]string{}); err != nil || p.Enabled {
		t.Fatalf("empty: %+v err=%v", p, err)
	}
	if _, err := Parse(map[string]string{"lag_mode": "802.3ad", "lag_interfaces": "eth0"}); err == nil {
		t.Fatal("expected error with <2 interfaces")
	}
	if _, err := Parse(map[string]string{"lag_mode": "bogus", "lag_interfaces": "eth0,eth1"}); err == nil {
		t.Fatal("expected error for bogus mode")
	}

	p, err := Parse(map[string]string{
		"lag_mode":       "802.3ad",
		"lag_interfaces": "eth0, eth1",
		"lag_lacp_rate":  "fast",
		"lag_miimon_ms":  "200",
	})
	if err != nil {
		t.Fatal(err)
	}
	fa := &fakeApplier{}
	if err := Reconcile(fa, p); err != nil {
		t.Fatal(err)
	}
	want := []string{"ensure:bond0:802.3ad:fast", "enslave:bond0:eth0", "enslave:bond0:eth1"}
	if !reflect.DeepEqual(fa.calls, want) {
		t.Fatalf("calls=%v want=%v", fa.calls, want)
	}
}
