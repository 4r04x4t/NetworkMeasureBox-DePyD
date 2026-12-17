//go:build !router

// Package lag implements link aggregation (802.3ad LACP and bonding modes)
// planning and sysfs-based application for nmb-netd.
package lag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	ModeOff          = "off"
	Mode8023AD       = "802.3ad"
	ModeActiveBackup = "active-backup"
	ModeBalanceRR    = "balance-rr"
	ModeBalanceXOR   = "balance-xor"
	DefaultBond      = "bond0"
	DefaultMiimonMS  = 100
	DefaultLACPRate  = "slow"
)

// Plan describes the desired bonding/LACP state from [network] lag_* keys.
type Plan struct {
	Enabled    bool
	Bond       string
	Mode       string
	LACPRate   string
	MiimonMS   int
	Interfaces []string
}

// Parse builds and validates a Plan from raw [network] key-value pairs.
func Parse(vals map[string]string) (Plan, error) {
	mode := strings.ToLower(strings.TrimSpace(vals["lag_mode"]))
	if mode == "" || mode == ModeOff {
		return Plan{Enabled: false, Mode: ModeOff}, nil
	}
	if !validMode(mode) {
		return Plan{}, fmt.Errorf("lag: unsupported lag_mode %q", mode)
	}
	bond := strings.TrimSpace(vals["lag_name"])
	if bond == "" {
		bond = DefaultBond
	}
	if !validIfname(bond) {
		return Plan{}, fmt.Errorf("lag: invalid lag_name %q", bond)
	}
	rate := strings.ToLower(strings.TrimSpace(vals["lag_lacp_rate"]))
	if rate == "" {
		rate = DefaultLACPRate
	}
	if rate != "slow" && rate != "fast" {
		return Plan{}, fmt.Errorf("lag: invalid lag_lacp_rate %q", rate)
	}
	miimon := DefaultMiimonMS
	if raw := strings.TrimSpace(vals["lag_miimon_ms"]); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 10 || n > 10000 {
			return Plan{}, fmt.Errorf("lag: invalid lag_miimon_ms %q", raw)
		}
		miimon = n
	}
	ifaces, err := parseIfaces(vals["lag_interfaces"], bond)
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		Enabled:    true,
		Bond:       bond,
		Mode:       mode,
		LACPRate:   rate,
		MiimonMS:   miimon,
		Interfaces: ifaces,
	}, nil
}

func validMode(m string) bool {
	return m == Mode8023AD || m == ModeActiveBackup || m == ModeBalanceRR || m == ModeBalanceXOR
}

func validIfname(s string) bool {
	if len(s) == 0 || len(s) > 15 || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, "/ \t\r\n")
}

func parseIfaces(raw, bond string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !validIfname(p) || p == bond || seen[p] {
			return nil, fmt.Errorf("lag: invalid or duplicate member %q", p)
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) < 2 {
		return nil, errors.New("lag: at least 2 member interfaces required")
	}
	return out, nil
}

// Applier applies a bonding Plan to the host kernel (sysfs or test fake).
type Applier interface {
	EnsureBond(name, mode, lacpRate string, miimonMS int) error
	Enslave(bond, iface string) error
	DeleteBond(name string) error
}

// Reconcile applies p through a.
func Reconcile(a Applier, p Plan) error {
	if !p.Enabled {
		return nil
	}
	if err := a.EnsureBond(p.Bond, p.Mode, p.LACPRate, p.MiimonMS); err != nil {
		return err
	}
	for _, ifc := range p.Interfaces {
		if err := a.Enslave(p.Bond, ifc); err != nil {
			return err
		}
	}
	return nil
}

// SysfsApplier configures Linux bonding via /sys/class/net.
type SysfsApplier struct {
	Root string // default "/sys/class/net"
}

func (s SysfsApplier) root() string {
	if s.Root != "" {
		return s.Root
	}
	return "/sys/class/net"
}

func (s SysfsApplier) EnsureBond(name, mode, lacpRate string, miimonMS int) error {
	masters := filepath.Join(s.root(), "bonding_masters")
	if _, err := os.Stat(filepath.Join(s.root(), name)); err != nil { // #nosec G304 -- sysfs bond path
		if err := writeSys(masters, "+"+name); err != nil {
			return err
		}
	}
	base := filepath.Join(s.root(), name, "bonding")
	if err := writeSys(filepath.Join(base, "mode"), mode); err != nil {
		return err
	}
	if err := writeSys(filepath.Join(base, "miimon"), strconv.Itoa(miimonMS)); err != nil {
		return err
	}
	if mode == Mode8023AD {
		return writeSys(filepath.Join(base, "lacp_rate"), lacpRate)
	}
	return nil
}

func (s SysfsApplier) Enslave(bond, iface string) error {
	slavesPath := filepath.Join(s.root(), bond, "bonding", "slaves")
	if b, err := os.ReadFile(slavesPath); err == nil { // #nosec G304 -- sysfs slaves file
		if slices.Contains(strings.Fields(string(b)), iface) {
			return nil
		}
	}
	return writeSys(slavesPath, "+"+iface)
}

func (s SysfsApplier) DeleteBond(name string) error {
	return writeSys(filepath.Join(s.root(), "bonding_masters"), "-"+name)
}

func writeSys(path, val string) error {
	return os.WriteFile(path, []byte(val), 0o600) // #nosec G304 G306 -- sysfs control file
}
