//go:build !router

package maint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"nmb/internal/clock"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The machine's fixed places.
const (
	WantFile      = "/var/lib/nmbd/maint/want"
	StateDir      = "/var/lib/nmb-maint" // the helper's StateDirectory (0755): status 0644, backup 0600
	systemctl     = "/usr/bin/systemctl"
	timedatectl   = "/usr/bin/timedatectl"
	journalctl    = "/usr/bin/journalctl"
	readMax       = 256 << 10
	runTimeout    = 30 * time.Second
	statusName    = "status.json"
	backupName    = "sysctl-backup.json"
	dnsProbeName  = "example.com" // IANA's reserved name: resolvable everywhere, tells nothing about the box
	maxListed     = 64
	mountinfoPath = "/proc/self/mountinfo"
)

// diskPaths are the folders whose free room the audit reports.
func diskPaths() []string { return []string{"/", "/var", "/var/lib/nmbd", "/var/log"} }

// File system magics of read-only images (statfs(2) f_type).
const (
	erofsMagic    = 0xE0F5E1E2
	squashfsMagic = 0x73717368
	stRdonly      = 0x1 // ST_RDONLY of f_flags
)

// Machine is the real System: fixed programs, fixed arguments, no shell, an empty environment.
type Machine struct {
	Clock clock.Clock // bounds each program and the DNS ask; the box's wall time
}

func (m Machine) run(prog string, args ...string) ([]byte, error) {
	ctx, cancel := m.Clock.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs; arguments from allow-lists
	cmd.Env = []string{"LC_ALL=C"}
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, left: readMax}
	err := cmd.Run()
	return out.Bytes(), err
}

type limited struct {
	w    io.Writer
	left int
}

func (l *limited) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > l.left {
		p = p[:l.left]
	}
	l.left -= len(p)
	_, _ = l.w.Write(p)
	return n, nil
}

// Services reads each allow-listed unit's LoadState, ActiveState, MemoryCurrent and CPUUsageNSec.
func (m Machine) Services() []Service {
	var out []Service
	for _, u := range Units() {
		b, err := m.run(systemctl, "show", "-p", "LoadState", "-p", "ActiveState", "-p", "MemoryCurrent", "-p", "CPUUsageNSec", "--", u)
		s := Service{Unit: u, Active: "unknown"}
		if err == nil {
			s = ServiceOf(u, ParseShow(b))
		}
		out = append(out, s)
	}
	return out
}

// ServiceOf is unit u's record from its systemctl show properties.
func ServiceOf(u string, p map[string]string) Service {
	s := Service{Unit: u, Active: "unknown", Loaded: p["LoadState"] == "loaded"}
	if a := p["ActiveState"]; wordOK(a) {
		s.Active = a
	}
	s.MemBytes, s.CPUNs = Figure(p["MemoryCurrent"]), Figure(p["CPUUsageNSec"])
	return s
}

// Figure is a systemd counter: decimal digits only; "[not set]", empty, and UINT64_MAX (systemd's
// "infinity", no value) are absent.
func Figure(v string) *uint64 {
	if v == "" || len(v) > 20 {
		return nil
	}
	var n uint64
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c < '0' || c > '9' || n > (math.MaxUint64-uint64(c-'0'))/10 {
			return nil
		}
		n = n*10 + uint64(c-'0')
	}
	if n == math.MaxUint64 {
		return nil
	}
	return &n
}

// ParseShow reads "Key=Value" lines of systemctl show.
func ParseShow(b []byte) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			out[k] = v
		}
	}
	return out
}

func wordOK(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c == '-') {
			return false
		}
	}
	return true
}

// Restart restarts an allow-listed unit (checked again here).
func (m Machine) Restart(unit string) error {
	if !UnitAllowed(unit) {
		return ErrWant
	}
	_, err := m.run(systemctl, "restart", "--", unit)
	return err
}

// Disks is the free room of the fixed folders that exist.
func (m Machine) Disks() []Disk {
	mi, _ := readBounded(mountinfoPath) // without it statfs alone decides
	var out []Disk
	for _, p := range diskPaths() {
		var st syscall.Statfs_t
		if syscall.Statfs(p, &st) != nil || st.Blocks == 0 {
			continue
		}
		d := diskOf(p, &st)
		d.ReadOnly = d.ReadOnly || mountReadOnly(mi, p)
		out = append(out, d)
	}
	return out
}

// mountReadOnly: the mount that holds path (the longest mount point above it, the last one
// mounted wins) has a read-only super block ("ro" in its super options), whatever its file
// system type. The mount's own "ro" is not enough: a sandbox (ProtectSystem=strict, as the
// helper's own unit) binds every folder read-only over a writable file system.
func mountReadOnly(mountinfo []byte, path string) bool {
	best, ro := -1, false
	for _, line := range strings.Split(string(mountinfo), "\n") {
		f := strings.Fields(line)
		sep := slices.Index(f, "-")
		if len(f) < 6 || sep < 6 || sep+3 >= len(f) {
			continue
		}
		mp := f[4]
		if !(mp == "/" || path == mp || strings.HasPrefix(path, mp+"/")) || len(mp) < best {
			continue
		}
		best = len(mp)
		ro = hasOpt(f[sep+3], "ro")
	}
	return ro
}

func hasOpt(opts, o string) bool { return slices.Contains(strings.Split(opts, ","), o) }

// diskOf is one folder's free room from its statfs answer.
func diskOf(path string, st *syscall.Statfs_t) Disk {
	bs := uint64(st.Bsize) // #nosec G115 -- a block size is positive
	return Disk{Path: path, FreeMiB: st.Bavail * bs >> 20, FreePct: st.Bavail * 100 / st.Blocks, ReadOnly: readOnlyImage(st)}
}

// readOnlyImage: a file system that is read-only by its kind. statfs's ST_RDONLY is the
// mount's flag, which a sandbox's read-only bind also sets, so mountinfo's super options
// decide the rest (mountReadOnly).
func readOnlyImage(st *syscall.Statfs_t) bool {
	return uint32(st.Type) == erofsMagic || uint32(st.Type) == squashfsMagic // #nosec G115 -- a magic number
}

// TimeSync is timedatectl's NTPSynchronized: yes, no or unknown.
func (m Machine) TimeSync() string {
	b, err := m.run(timedatectl, "show", "-p", "NTPSynchronized", "--value")
	switch strings.TrimSpace(string(b)) {
	case "yes":
		return "yes"
	case "no":
		if err == nil {
			return "no"
		}
	}
	return "unknown"
}

// DNS resolves a fixed name through the box's resolver.
func (m Machine) DNS() string {
	ctx, cancel := m.Clock.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if addrs, err := net.DefaultResolver.LookupHost(ctx, dnsProbeName); err == nil && len(addrs) > 0 {
		return "ok"
	}
	return "failed"
}

// ReadSysctl reads an allow-listed key.
func (m Machine) ReadSysctl(key string) (string, error) {
	p := ProcPath(key)
	if p == "" {
		return "", ErrSysctl
	}
	b, err := readBounded(p)
	if err != nil {
		return "", err
	}
	return Canon(string(b)), nil
}

// WriteSysctl writes an allow-listed key (the value was checked by the caller: an allow-listed
// value, or the backup the helper read itself).
func (m Machine) WriteSysctl(key, value string) error {
	p := ProcPath(key)
	if p == "" || strings.ContainsAny(value, "\n\x00") || len(value) > 128 {
		return ErrSysctl
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0) // #nosec G304 -- a fixed /proc/sys path of the allow-list
	if err != nil {
		return err
	}
	_, werr := f.WriteString(value + "\n")
	return errors.Join(werr, f.Close())
}

var (
	fwDirect = regexp.MustCompile(`Direct firmware load for ([A-Za-z0-9._/+-]{1,128}) failed`)
	fwFailed = regexp.MustCompile(`firmware: failed to load ([A-Za-z0-9._/+-]{1,128})`)
)

// Drivers reads this boot's kernel messages for missing firmware and the PCI and USB devices
// without a driver.
func (m Machine) Drivers() Drivers {
	d := Drivers{MissingFirmware: []string{}, Unbound: []Device{}}
	if b, err := m.run(journalctl, "-k", "-b", "-o", "cat", "--no-pager"); err == nil {
		d.MissingFirmware = MissingFirmware(b)
	}
	for _, bus := range []string{"pci", "usb"} {
		d.Unbound = append(d.Unbound, unbound(bus)...)
	}
	if len(d.Unbound) > maxListed {
		d.Unbound = d.Unbound[:maxListed]
	}
	return d
}

// MissingFirmware is the sorted, distinct firmware names of kernel messages (at most 64).
func MissingFirmware(log []byte) []string {
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{fwDirect, fwFailed} {
		for _, m := range re.FindAllSubmatch(log, -1) {
			if name := string(m[1]); !strings.Contains(name, "..") {
				seen[name] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) > maxListed {
		out = out[:maxListed]
	}
	return out
}

func unbound(bus string) []Device {
	base := filepath.Join("/sys/bus", bus, "devices")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []Device
	for _, e := range entries {
		dir := filepath.Join(base, e.Name())
		if _, err := os.Lstat(filepath.Join(dir, "driver")); err == nil {
			continue
		}
		b, err := readBounded(filepath.Join(dir, "modalias"))
		alias := strings.TrimSpace(string(b))
		if err != nil || !ModaliasOK(alias) {
			continue
		}
		out = append(out, Device{Bus: bus, Name: e.Name(), Modalias: alias})
	}
	return out
}

// ModaliasOK checks the form: a modalias of printable characters without space, at most 256.
func ModaliasOK(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}

// Now is the wall time in Unix seconds.
func (m Machine) Now() int64 { return m.Clock.Wall().Unix() }

func readBounded(p string) ([]byte, error) {
	f, err := os.Open(p) // #nosec G304 -- fixed paths of this package
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, readMax))
}

// ReadWant reads nmbd's request file (empty when missing).
func ReadWant() []byte {
	b, err := readBounded(WantFile)
	if err != nil {
		return nil
	}
	return b
}

// FileStore keeps the backup and the status in the helper's state folder.
type FileStore struct{ Dir string }

func (s FileStore) LoadBackup() (map[string]string, bool) {
	b, err := readBounded(filepath.Join(s.Dir, backupName))
	var m map[string]string
	if err != nil || json.Unmarshal(b, &m) != nil || len(m) == 0 {
		return nil, false
	}
	return m, true
}

func (s FileStore) SaveBackup(m map[string]string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, backupName), b, 0o600)
}

func (s FileStore) ClearBackup() error {
	err := os.Remove(filepath.Join(s.Dir, backupName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s FileStore) LoadStatus() Status {
	st, _ := ReadStatus(filepath.Join(s.Dir, statusName))
	return st
}

func (s FileStore) SaveStatus(st Status) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, statusName), b, 0o644)
}

// StatusFile is the published status.
func StatusFile() string { return filepath.Join(StateDir, statusName) }

// ReadStatus reads a status file (nmbd reads it read-only).
func ReadStatus(p string) (Status, error) {
	b, err := readBounded(p)
	if err != nil {
		return Status{}, err
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil {
		return Status{}, err
	}
	return st, nil
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- the helper's own folder
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
