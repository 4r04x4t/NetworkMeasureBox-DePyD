package tune

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform"
)

func TestMain(m *testing.M) { host.Main(m) }

// fixture is a sysctl tree with the files given.
func fixture(t *testing.T, files map[string]string) *Sysctl {
	t.Helper()
	dir := t.TempDir()
	for p, v := range files {
		f := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func code(err error) string {
	if pe, ok := err.(*platform.Error); ok {
		return pe.Code
	}
	return ""
}

// T-N01-70, REQ-TS-0132, NF-N01-10: a write returns old, new and changed, read back; the same
// value again changes nothing; a key outside the allow-list, a value out of range, a bad link
// name and a vm.* key are refused before any file is touched.
func TestSysctlSet(t *testing.T) {
	s := fixture(t, map[string]string{"net/ipv4/tcp_rmem": "4096\t131072\t6291456\n", "net/ipv4/ip_forward": "0\n",
		"net/ipv6/conf/eth0/accept_ra": "1\n"})
	r, err := s.Set(Name{Path: "net/ipv4/tcp_rmem"}, "4096 65536 4194304")
	if err != nil || !r.Changed || r.Old != "4096 131072 6291456" || r.New != "4096 65536 4194304" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := s.Set(Name{Path: "net/ipv4/tcp_rmem"}, "4096  65536 4194304"); err != nil || r.Changed {
		t.Errorf("second write %+v %v", r, err)
	}
	for _, c := range []struct {
		n    Name
		v    string
		want string
	}{
		{Name{Path: "net/ipv4/ip_forward"}, "1", "invalid"}, // the firewall's (F04d-R12)
		{Name{Path: "net/ipv4/tcp_rmem"}, "9 9 9", "invalid"},
		{Name{Path: "net/ipv4/tcp_rmem"}, "8192 4096 65536", "invalid"},
		{Name{Path: "net/ipv6/conf/{link}/accept_ra", Link: "../all"}, "0", "invalid"},
		{Name{Path: "net/ipv6/conf/{link}/accept_ra"}, "0", "invalid"},
		{Name{Path: "vm/swappiness"}, "10", "permission"},
		{Name{Path: "net/core/somaxconn"}, "1024", "unsupported"}, // the kernel has no such file
	} {
		if _, err := s.Set(c.n, c.v); code(err) != c.want {
			t.Errorf("%s=%q: %v, want %s", c.n, c.v, err, c.want)
		}
	}
	if r, err := s.Set(Name{Path: "net/ipv6/conf/{link}/accept_ra", Link: "eth0"}, "0"); err != nil || !r.Changed {
		t.Errorf("per-link %+v %v", r, err)
	}
}

// T-N01-71: Apply continues past a failure and reports it; a second run has changed = [].
func TestApplyIdempotent(t *testing.T) {
	s := fixture(t, map[string]string{"net/ipv4/conf/all/ignore_routes_with_linkdown": "0\n"})
	a := s.Apply(Required())
	if len(a.Changed) != 1 || len(a.Failed) != 1 || a.Failed[0].Code != "unsupported" {
		t.Fatalf("%+v", a)
	}
	if a := s.Apply(Required()); len(a.Changed) != 0 {
		t.Errorf("second run %+v", a)
	}
}

// Basic chooses bbr only when the kernel lists it, and its values per memory profile pass the
// allow-list's own checks.
func TestBasicProfile(t *testing.T) {
	has := func(p []Setting, path string) bool {
		for _, s := range p {
			if s.Name.Path == path {
				return true
			}
		}
		return false
	}
	if has(Basic(MemoryLow, "reno cubic"), "net/ipv4/tcp_congestion_control") {
		t.Error("bbr set without the kernel listing it")
	}
	for _, m := range []string{MemoryLow, MemoryStandard} {
		p := Basic(m, "reno cubic bbr")
		if !has(p, "net/ipv4/tcp_congestion_control") {
			t.Error("bbr not set while listed")
		}
		for _, st := range append(p, Required()...) {
			k, ok := lookup(st.Name.Path)
			if _, valid := k.check(st.Value); !ok || !valid || k.VM {
				t.Errorf("%s: %s=%q is not an allowed net.* value", m, st.Name.Path, st.Value)
			}
		}
	}
}

// T-N01-70..-72 on the real kernel (T-CAPS-2 part): in a network namespace whose user namespace
// the test owns, the required profile is written and read back, the second run changes nothing,
// and keys the namespace does not have are failures with their code, not silent.
func TestApplyInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		err := b.Node("a").Do(func() error {
			s, err := Open(ProcSys)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			first := s.Apply(Required())
			if len(first.Failed) != 0 || len(first.Changed) == 0 {
				t.Errorf("required: %+v", first)
			}
			if again := s.Apply(Required()); len(again.Changed) != 0 || len(again.Failed) != 0 {
				t.Errorf("required again: %+v", again)
			}
			cc, _ := s.read("net/ipv4/tcp_available_congestion_control")
			basic := s.Apply(Basic(MemoryLow, cc))
			t.Logf("basic in a namespace: %d changed, failed %+v", len(basic.Changed), basic.Failed)
			if again := s.Apply(Basic(MemoryLow, cc)); len(again.Changed) != 0 {
				t.Errorf("basic again changed %+v", again.Changed)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
