//go:build !router

// Package components is the optional parts of the general build (package COMP): a fixed catalog
// of NMB's own services (binary, unit, sysusers file) and the system programs they need (distro
// package names per family), the strict request the web page writes, and the root helper's work
// (nmb-components-apply). The installer reads the same catalog from packaging/install/components.tsv,
// which a test keeps equal to Catalog.
package components

import (
	"slices"
	"strings"
)

// Package manager families. On an ostree system the dnf names are layered with rpm-ostree and
// take effect after a restart.
const (
	FamApt    = "apt"
	FamDnf    = "dnf"
	FamOstree = "rpm-ostree"
	FamNone   = "none"
)

// Component is one optional part. Every name is fixed here; nothing of a request reaches a path
// or a command line except the id that selects one of these.
type Component struct {
	ID          string   `json:"id"`
	Binaries    []string `json:"binaries,omitempty"` // in the kit's bin/, installed to the bin folder
	Units       []string `json:"units,omitempty"`    // in the kit's units/, installed to /etc/systemd/system
	Sysusers    []string `json:"sysusers,omitempty"` // in the kit's sysusers/, installed to /etc/sysusers.d
	Apt         []string `json:"apt,omitempty"`      // Debian/Ubuntu package names
	Dnf         []string `json:"dnf,omitempty"`      // Fedora/RHEL/AlmaLinux package names (also rpm-ostree)
	Program     string   `json:"program,omitempty"`  // the outside program it needs; without package names the install kit brings it
	Delegated   string   `json:"delegated,omitempty"`
	Recommended bool     `json:"recommended"`
}

// Catalog is the fixed list, in the page's order. Ookla is delegated to the terms page (package
// TERMS): its install follows the owner's acceptance of Ookla's terms there, never here.
func Catalog() []Component {
	return []Component{
		{ID: "iperf3-client", Apt: []string{"iperf3"}, Dnf: []string{"iperf3"}, Program: "iperf3", Recommended: true},
		{ID: "iperf3-server", Binaries: []string{"nmb-iperf3"}, Units: []string{"nmb-iperf3.service"}, Sysusers: []string{"nmb-iperf3.conf"}, Recommended: true},
		{ID: "bot", Binaries: []string{"nmb-bot"}, Units: []string{"nmb-bot.service"}, Sysusers: []string{"nmb-bot.conf"}, Recommended: true},
		{ID: "adblock", Binaries: []string{"nmb-adblock"}, Units: []string{"nmb-adblock.service"}, Sysusers: []string{"nmb-adblock.conf"}},
		{ID: "wireguard", Binaries: []string{"nmb-wg"}, Units: []string{"nmb-wg.service"}, Sysusers: []string{"nmb-wg.conf"}},
		{ID: "openvpn", Binaries: []string{"nmb-ovpn"}, Units: []string{"nmb-ovpn.service"}, Sysusers: []string{"nmb-ovpn.conf"},
			Apt: []string{"openvpn"}, Dnf: []string{"openvpn"}, Program: "openvpn"},
		{ID: "proxy", Binaries: []string{"nmb-proxy"}, Units: []string{"nmb-proxy.service"}, Sysusers: []string{"nmb-proxy.conf"}},
		{ID: "tailscale", Units: []string{"nmb-tailscale-key.service"}, Program: "tailscale"},
		{ID: "capture", Binaries: []string{"nmb-capture"}, Units: []string{"nmb-capture.path", "nmb-capture.service"}, Sysusers: []string{"nmb-capture.conf"}},
		// OONI (package M-13): the runner is installed here; it does nothing before the owner's
		// consent on the terms page, which also fetches the pinned program.
		{ID: "ooni", Binaries: []string{"nmb-ooni"}, Units: []string{"nmb-ooni.service"}, Sysusers: []string{"nmb-ooni.conf"}},
		// Results collector (package S-13b): a server of its own for the owner's other boxes; it
		// listens on 8600 only after a device key and its admin password are set by hand.
		{ID: "collector", Binaries: []string{"nmb-collector"}, Units: []string{"nmb-collector.service"}, Sysusers: []string{"nmb-collector.conf"}},
		// Command line (package GAPS-LAST): nmb-cli, no unit and no user of its own.
		{ID: "cli", Binaries: []string{"nmb-cli"}, Recommended: true},
		{ID: "ookla", Units: []string{"nmb-ookla.service"}, Delegated: "/speed/engines"},
	}
}

// Lookup finds a component by id.
func Lookup(id string) (Component, bool) {
	for _, c := range Catalog() {
		if c.ID == id {
			return c, true
		}
	}
	return Component{}, false
}

// IDs is every id of the catalog.
func IDs() []string {
	var out []string
	for _, c := range Catalog() {
		out = append(out, c.ID)
	}
	return out
}

// Packages is the component's package names for a family (none for FamNone).
func (c Component) Packages(fam string) []string {
	switch fam {
	case FamApt:
		return c.Apt
	case FamDnf, FamOstree:
		return c.Dnf
	}
	return nil
}

// Installable reports a component the helper installs (not a delegated one).
func (c Component) Installable() bool { return c.Delegated == "" }

// FamilyOf maps os-release's ID and ID_LIKE to a family; ostree wins over the distro.
func FamilyOf(id, idLike string, ostree bool) string {
	if ostree {
		return FamOstree
	}
	words := append([]string{id}, strings.Fields(idLike)...)
	for _, w := range words {
		switch w {
		case "debian", "ubuntu", "raspbian":
			return FamApt
		case "fedora", "rhel", "almalinux", "centos", "rocky":
			return FamDnf
		}
	}
	return FamNone
}

// ParseOSRelease reads ID and ID_LIKE of an os-release file (quotes removed).
func ParseOSRelease(b []byte) (id, idLike string) {
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			id = v
		case "ID_LIKE":
			idLike = v
		}
	}
	return id, idLike
}

// TSV renders the catalog for the installer: one line per component,
// id, recommended (0/1), binaries, units, sysusers, apt, dnf, program, delegated; lists are
// comma-separated, an empty field is "-".
func TSV() string {
	var b strings.Builder
	b.WriteString("# Generated from internal/components.Catalog (package COMP); a test keeps it equal.\n")
	b.WriteString("# id\trecommended\tbinaries\tunits\tsysusers\tapt\tdnf\tprogram\tdelegated\n")
	for _, c := range Catalog() {
		rec := "0"
		if c.Recommended {
			rec = "1"
		}
		f := []string{c.ID, rec, list(c.Binaries), list(c.Units), list(c.Sysusers), list(c.Apt), list(c.Dnf), one(c.Program), one(c.Delegated)}
		b.WriteString(strings.Join(f, "\t") + "\n")
	}
	return b.String()
}

func list(l []string) string { return one(strings.Join(l, ",")) }

func one(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// NameOK reports a fixed name of the catalog: lower-case letters, digits, '-', '.', no '/'.
func NameOK(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '-' || s[0] == '.' {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.')
	})
}

// validCatalog checks every name of the catalog (a test calls it; the helper before acting).
func validCatalog() bool {
	seen := []string{}
	for _, c := range Catalog() {
		if !NameOK(c.ID) || slices.Contains(seen, c.ID) {
			return false
		}
		seen = append(seen, c.ID)
		if c.Program != "" && !NameOK(c.Program) {
			return false
		}
		if !slices.ContainsFunc(slices.Concat(c.Binaries, c.Units, c.Sysusers, c.Apt, c.Dnf), badName) {
			continue
		}
		return false
	}
	return true
}

// badName is the negation of NameOK, for slices.ContainsFunc.
func badName(n string) bool { return !NameOK(n) }
