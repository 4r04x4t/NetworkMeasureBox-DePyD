//go:build !router

package components

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nmb/internal/clock"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The machine's fixed places and programs (relative to Machine.Root).
const (
	WantFile    = "/var/lib/nmbd/components/want"
	StateDir    = "/var/lib/nmb-components" // the helper's StateDirectory (0755): state.json 0644
	BackupDir   = "/var/backups/nmb-components"
	UnitDir     = "/etc/systemd/system"
	SysusersDir = "/etc/sysusers.d"
	osRelease   = "/etc/os-release"
	ostreeMark  = "/run/ostree-booted"
	bootIDFile  = "/proc/sys/kernel/random/boot_id"
	kitUsr      = "/usr/lib/nmbd/kit"
	kitLocal    = "/usr/local/lib/nmbd/kit"
	binUsr      = "/usr/bin"
	binLocal    = "/usr/local/bin"

	Systemctl = "/usr/bin/systemctl"
	Sysusers  = "/usr/bin/systemd-sysusers"
	AptGet    = "/usr/bin/apt-get"
	Dnf       = "/usr/bin/dnf"
	RpmOstree = "/usr/bin/rpm-ostree"

	fileMax    = 64 << 20
	outMax     = 64 << 10
	runTimeout = 2 * time.Minute
	pkgTimeout = 15 * time.Minute
)

// Exec runs one program with its argument list and extra environment within the bound.
type Exec func(bound time.Duration, prog string, args, env []string) ([]byte, int, error)

// Machine is the real place: every path below Root ("/" on the box, a fake tree in tests), fixed
// programs through Exec (nil is the real runner: no shell, a fixed environment, cwd /).
type Machine struct {
	Root  string
	UID   int // the owner every target folder must have (0 on the box)
	Exec  Exec
	Clock clock.Clock // bounds each real program run
}

func (m Machine) p(rel string) string { return filepath.Join(m.Root, rel) }

func (m Machine) run(bound time.Duration, prog string, args []string, env ...string) error {
	ex := m.Exec
	if ex == nil {
		ex = m.realExec
	}
	_, _, err := ex(bound, prog, args, env)
	return err
}

func (m Machine) ok(prog string, args ...string) bool { return m.run(runTimeout, prog, args) == nil }

func (m Machine) realExec(bound time.Duration, prog string, args, env []string) ([]byte, int, error) {
	ctx, cancel := m.Clock.WithTimeout(context.Background(), bound)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs, catalog names
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}, env...)
	cmd.Dir = "/"
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limited{w: &out, n: outMax}, &limited{w: &out, n: outMax}
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	}
	return out.Bytes(), code, err
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(b []byte) (int, error) {
	k := min(len(b), l.n)
	l.n -= k
	_, _ = l.w.Write(b[:k])
	return len(b), nil
}

func (m Machine) exists(rel string) bool { _, err := os.Lstat(m.p(rel)); return err == nil }

// Ostree reports an image-based system (/usr read-only).
func (m Machine) Ostree() bool { return m.exists(ostreeMark) }

// Family is the package manager family of the system.
func (m Machine) Family() string {
	b, _ := readBounded(m.p(osRelease), 16<<10)
	id, like := ParseOSRelease(b)
	return FamilyOf(id, like, m.Ostree())
}

// BinDir is where NMB's binaries go: /usr/local/bin on an ostree system.
func (m Machine) BinDir() string {
	if m.Ostree() {
		return binLocal
	}
	return binUsr
}

// Kit is the folder of the files shipped with nmbd (bin/, units/, sysusers/).
func (m Machine) Kit() string {
	if m.Ostree() {
		return kitLocal
	}
	return kitUsr
}

// HasProgram reports an outside program in the usual folders.
func (m Machine) HasProgram(name string) bool {
	for _, d := range []string{"/usr/bin", "/usr/sbin", "/usr/local/bin", "/usr/local/sbin"} {
		if fi, err := os.Stat(m.p(d + "/" + name)); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// Loaded reports a unit systemd knows.
func (m Machine) Loaded(unit string) bool {
	return m.ok(Systemctl, "--quiet", "cat", "--", unit)
}

// Active and Enabled ask systemd.
func (m Machine) Active(unit string) bool { return m.ok(Systemctl, "is-active", "--quiet", "--", unit) }
func (m Machine) Enabled(unit string) bool {
	return m.ok(Systemctl, "is-enabled", "--quiet", "--", unit)
}

// Systemctl runs one of the fixed verbs on catalog units.
func (m Machine) Systemctl(verb string, units ...string) error {
	switch verb {
	case "daemon-reload":
		return m.run(runTimeout, Systemctl, []string{"daemon-reload"})
	case "enable", "disable":
		return m.run(runTimeout, Systemctl, append([]string{verb, "--now", "--"}, units...))
	}
	return ErrWant
}

// SysusersApply creates the users of one installed sysusers file.
func (m Machine) SysusersApply(name string) error {
	return m.run(runTimeout, Sysusers, []string{"--", m.p(SysusersDir + "/" + name)})
}

// InstallPackages installs catalog package names with the family's manager; restart is true when
// they take effect only after a restart (rpm-ostree). Exact argument lists, no shell.
func (m Machine) InstallPackages(fam string, names []string) (restart bool, err error) {
	for _, n := range names {
		if !NameOK(n) {
			return false, ErrWant
		}
	}
	switch fam {
	case FamApt:
		env := "DEBIAN_FRONTEND=noninteractive"
		if err := m.run(pkgTimeout, AptGet, []string{"-q", "update"}, env); err != nil {
			return false, err
		}
		return false, m.run(pkgTimeout, AptGet, append([]string{"-q", "-y", "--no-install-recommends", "install"}, names...), env)
	case FamDnf:
		return false, m.run(pkgTimeout, Dnf, append([]string{"-q", "-y", "install"}, names...))
	case FamOstree:
		return true, m.run(pkgTimeout, RpmOstree, append([]string{"install", "--idempotent", "--allow-inactive"}, names...))
	}
	return false, errors.New("components: no package manager")
}

// BootID is the running boot's id (a needs-restart mark holds while it is the same).
func (m Machine) BootID() string {
	b, _ := readBounded(m.p(bootIDFile), 64)
	return strings.TrimSpace(string(b))
}

// ErrUnsafe is a target that is a link, or a folder not owned by the owner or writable by others.
var ErrUnsafe = errors.New("components: unsafe target")

// checkTarget refuses a target that is a symbolic link (or not a regular file) and a folder that
// is not the owner's or that others may write.
func (m Machine) checkTarget(rel string) error {
	fi, err := os.Lstat(m.p(filepath.Dir(rel)))
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if fi, err = os.Stat(m.p(filepath.Dir(rel))); err != nil {
			return err
		}
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != m.UID || fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%w: %s", ErrUnsafe, filepath.Dir(rel))
	}
	t, err := os.Lstat(m.p(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !t.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrUnsafe, rel)
	}
	return nil
}

// Place copies a kit file over a target: a regular source (no link), a temporary file made
// exclusively in the target folder, then a rename. bin rewrites /usr/bin/ in a unit's
// ExecStart lines when the binaries go elsewhere.
func (m Machine) Place(srcRel, dstRel string, mode os.FileMode, bin string) error {
	if err := m.checkTarget(dstRel); err != nil {
		return err
	}
	b, err := readBounded(m.p(srcRel), fileMax)
	if err != nil {
		return fmt.Errorf("kit file %s: %w", srcRel, err)
	}
	if bin != "" && bin != binUsr {
		b = bytes.ReplaceAll(b, []byte("ExecStart="+binUsr+"/"), []byte("ExecStart="+bin+"/"))
	}
	return writeAtomic(m.p(dstRel), b, mode)
}

// Remove deletes a target; a link or a missing file is not followed.
func (m Machine) Remove(rel string) error {
	if err := m.checkTarget(rel); err != nil {
		return err
	}
	if err := os.Remove(m.p(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Backup copies the targets that exist into a new folder (0700) below BackupDir; it returns
// the folder's name. A target that is a link refuses the whole action.
func (m Machine) Backup(name string, rels []string) (string, error) {
	dir := BackupDir + "/" + name
	if err := os.MkdirAll(m.p(BackupDir), 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(m.p(dir), 0o700); err != nil {
		return "", err
	}
	for _, r := range rels {
		if err := m.checkTarget(r); err != nil {
			return "", err
		}
		b, err := readBounded(m.p(r), fileMax)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := writeAtomic(m.p(dir+"/"+strings.ReplaceAll(strings.TrimPrefix(r, "/"), "/", "_")), b, 0o600); err != nil {
			return "", err
		}
	}
	return name, nil
}

func readBounded(p string, max int) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed places
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, ErrUnsafe
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, errors.New("components: file too large")
	}
	return b, nil
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".nmb-tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode) // #nosec G304 -- fixed places
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}

// appendLine adds one line to a file of the helper's folder (0600, no link followed).
func appendLine(p, line string) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- the helper's folder
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// fsMode is the permission bits of a mode number; anything outside them is dropped.
func fsMode(m int) os.FileMode {
	if m < 0 || m > int(os.ModePerm) {
		m &= int(os.ModePerm)
	}
	return os.FileMode(uint32(m)) & os.ModePerm
}

// ReadWant reads nmbd's request (nil when there is none).
func (m Machine) ReadWant() []byte {
	b, err := readBounded(m.p(WantFile), WantMax+1)
	if err != nil {
		return nil
	}
	return b
}

// ReadReport reads the helper's published report (nmbd's side).
func ReadReport(root string) (Report, error) {
	b, err := readBounded(filepath.Join(root, StateDir, stateName), 1<<20)
	if err != nil {
		return Report{}, err
	}
	var r Report
	return r, json.Unmarshal(b, &r)
}
