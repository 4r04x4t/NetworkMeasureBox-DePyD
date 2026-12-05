//go:build !router

package ooklasvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/speed/ookla"
)

// The service's places (packaging/systemd/nmb-ookla.service).
const (
	// Base holds the root-owned program folders (<version>/speedtest, install.json) and the
	// service user's home (StateDirectory=nmb-ookla/home).
	Base = "/var/lib/nmb-ookla"
	// SocketPath is where nmbd asks (RuntimeDirectory=nmb-ookla).
	SocketPath = "/run/nmb-ookla/ookla.sock"
	// InstallFile is the root-owned copy of the install record beside the program.
	InstallFile = "install.json"
	peerUser    = "nmbd"
	passwdPath  = "/etc/passwd"
	passwdMax   = 1 << 20
	recordMax   = 4096
)

// ProgramDir is the folder of the pinned version.
func ProgramDir(base string) string { return filepath.Join(base, ookla.PinnedVersion) }

// HomeDir is the service user's home for the program.
func HomeDir(base string) string { return filepath.Join(base, "home") }

// LoadInstall reads the root-owned install record beside the program: the record, the folder
// and the program must be owned by root and not writable by group or others (KF-0079).
func LoadInstall(base string) (ookla.Install, error) {
	dir := ProgramDir(base)
	for _, p := range []string{base, dir, filepath.Join(dir, InstallFile)} {
		if err := rootOwned(p); err != nil {
			return ookla.Install{}, err
		}
	}
	b, err := readBounded(filepath.Join(dir, InstallFile), recordMax)
	if err != nil {
		return ookla.Install{}, err
	}
	in, err := ookla.ParseInstall(b)
	if err != nil || filepath.Dir(in.Path) != dir || in.Version != ookla.PinnedVersion {
		return ookla.Install{}, errors.New("ooklasvc: install record refused")
	}
	return in, rootOwned(in.Path)
}

func rootOwned(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("ooklasvc: %s is not root-owned and closed", p)
	}
	return nil
}

func readBounded(p string, max int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed places of the service
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("ooklasvc: file too large")
	}
	return b, nil
}

// LookupUID is the uid of name in a passwd file.
func LookupUID(passwd []byte, name string) (uint32, bool) {
	for _, line := range bytes.Split(passwd, []byte{'\n'}) {
		f := bytes.Split(line, []byte{':'})
		if len(f) < 7 || string(f[0]) != name {
			continue
		}
		u, err := strconv.ParseUint(string(f[2]), 10, 32)
		return uint32(u), err == nil && u != 0
	}
	return 0, false
}

// ServeSystem is nmb-ookla --serve: the install record, nmbd's uid, the socket (mode 0666:
// the peer's uid is the gate), then Serve until SIGTERM or SIGINT. One line on refusal.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-ookla: %s\n", code) }
	lg, lerr := svclog.Open(obslog.CompSpeed(), svclog.Options{Out: stderr,
		Journal: svclog.OnJournal(os.Stderr), RunDir: filepath.Dir(SocketPath)})
	if lerr == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("%s", code) }
	} else {
		logf("log_unstructured " + lerr.Error())
	}
	refuse := func(why string, err error) int {
		_, _ = fmt.Fprintf(stderr, "nmb-ookla: refused: %s: %v\n", why, err)
		return 1
	}
	in, err := LoadInstall(Base)
	if err != nil {
		return refuse("not_installed", err)
	}
	pw, err := readBounded(passwdPath, passwdMax)
	if err != nil {
		return refuse("no_passwd", err)
	}
	uid, ok := LookupUID(pw, peerUser)
	if !ok {
		return refuse("no_user", errors.New(peerUser))
	}
	home := HomeDir(Base)
	clk := clock.New(nil, nil)
	l, err := ookla.NewLocal(in, home, filepath.Join(home, "tmp"), clk, nil)
	if err != nil {
		return refuse("install_record", err)
	}
	_ = os.Remove(SocketPath) // a stale socket of an earlier start in our own runtime folder
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath, Net: "unix"})
	if err != nil {
		return refuse("listen", err)
	}
	if err := os.Chmod(SocketPath, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		return refuse("socket_mode", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	s := &Server{Listener: ln, PeerUID: uid, Run: l.Run, Servers: l.Servers, Clock: clk, Logf: logf, LogSvc: lg}
	if err := s.Serve(ctx); err != nil {
		return refuse("serve", err)
	}
	return 0
}
