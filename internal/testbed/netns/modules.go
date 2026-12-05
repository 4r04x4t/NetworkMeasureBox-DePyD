package netns

import (
	"fmt"
	"os"
	"path"
	"strings"
	"syscall"

	"nmb/internal/testbed/tier"
)

// Link kinds and other kernel features the builders use, and the module that provides each
// (5.4.7). A kind is available when its module is built in (modules.builtin) or loaded
// (/proc/modules); otherwise making it would make the kernel load the module.
func kindModules() map[string]string {
	return map[string]string{
		"veth": "veth", "bridge": "bridge", "netem": "sch_netem", "tap": "tun",
		"nftables": "nf_tables", "nft-reject": "nft_reject_inet", "dummy": "dummy", "macvlan": "macvlan", "vlan": "8021q",
		"wireguard": "wireguard",
	}
}

// moduleSource reads what the kernel has; a test gives recorded files.
type moduleSource interface {
	loaded() (string, error)  // the text of /proc/modules
	builtin() (string, error) // the text of /lib/modules/<release>/modules.builtin
}

type realModules struct{}

func (realModules) loaded() (string, error) {
	b, err := os.ReadFile("/proc/modules")
	return string(b), err
}

func (realModules) builtin() (string, error) {
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return "", err
	}
	var rel strings.Builder
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		rel.WriteByte(byte(c)) // #nosec G115 -- uname's release is ASCII
	}
	if r := rel.String(); r == "" || strings.ContainsAny(r, "/") || r == "." || r == ".." {
		return "", fmt.Errorf("netns: kernel release %q", r)
	}
	b, err := os.ReadFile(path.Join("/lib/modules", rel.String(), "modules.builtin"))
	return string(b), err
}

// moduleName is a module's name as the kernel keeps it: dashes become underscores.
func moduleName(s string) string { return strings.ReplaceAll(s, "-", "_") }

// haveModule reports whether the module is loaded or built in. A file that cannot be read
// counts as "not there" for its part: the check fails safe.
func haveModule(src moduleSource, module string) bool {
	want := moduleName(module)
	if text, err := src.loaded(); err == nil {
		for _, line := range strings.Split(text, "\n") {
			if f := strings.Fields(line); len(f) > 0 && moduleName(f[0]) == want {
				return true
			}
		}
	}
	if text, err := src.builtin(); err == nil {
		for _, line := range strings.Split(text, "\n") {
			base := strings.TrimSuffix(path.Base(strings.TrimSpace(line)), ".ko")
			if base != "" && moduleName(base) == want {
				return true
			}
		}
	}
	return false
}

// NeedKind is needKind for a test that makes the link with product code (N-13's WireGuard
// link): the same "not run" when the module is neither loaded nor built in.
func (b *Bed) NeedKind(kind string) {
	b.t.Helper()
	b.needKind(kind)
}

// needKind ends the test as "not run: module <name> not loaded" when a kind's module is neither
// loaded nor built in, before anything is made; with NMB_TESTBED_ALLOW_MODULE_LOAD=1 (the PC's
// run N) it lets the kernel load it (5.4.4, 5.4.7).
func (b *Bed) needKind(kind string) {
	b.t.Helper()
	module, ok := kindModules()[kind]
	if !ok {
		b.t.Fatalf("netns: unknown link kind %q", kind)
		return
	}
	if b.allowLoad || haveModule(b.mods, module) {
		return
	}
	tier.NotRun(b.t, tier.TierNetns, "-", tier.ReasonModuleNotLoaded, "module "+module+" not loaded (kind "+kind+")")
}
