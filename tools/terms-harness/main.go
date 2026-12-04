//go:build !router

// Command terms-harness runs the root half of package TERMS on the real kernel: nmbd's
// --ookla-accept, --ookla-install and --ookla-withdraw code (fulld.OoklaCommand) on a scratch
// state root whose daemon folder belongs to another user, with a fake download (no request to
// Ookla). tools/terms-harness.sh runs it as root under the [Service] settings of
// nmb-ookla-install.service ("install") and nmb-ookla-withdraw.service ("withdraw"), so the
// capabilities, the system call filter and ProtectSystem of each unit are proven. It also checks
// that /etc and /usr are read-only, and the network: reachable in install, absent in withdraw.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/fulld"
)

// The scratch root (the script's ReadWritePaths) and the daemon user it stands in for.
const (
	scratch  = "/var/lib/nmb-terms-harness"
	stateUID = 65534
	dialTo   = "install.speedtest.net:443"
)

func archive() []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	prog := []byte("\x7fELF terms harness program")
	_ = tw.WriteHeader(&tar.Header{Name: "speedtest", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(prog))})
	_, _ = tw.Write(prog)
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func deps(body []byte) fulld.OoklaDeps {
	sum := sha256.Sum256(body)
	return fulld.OoklaDeps{UID: 0, Clock: clock.New(nil, nil), Read: debug.ReadBuildInfo, RootID: 0,
		Places: fulld.Places{StateRoot: scratch, RootUID: 0, UID: stateUID, GID: stateUID, Known: true},
		Pin:    func() (string, [32]byte, bool) { return "https://install.invalid/a.tgz", sum, true },
		Fetch: func(context.Context, string, string, int64) (int, string, []byte, error) {
			return 200, "", body, nil
		}}
}

func readOnly(paths ...string) error {
	for _, p := range paths {
		err := os.WriteFile(filepath.Join(p, "nmb-terms-harness"), nil, 0o600)
		if err == nil {
			_ = os.Remove(filepath.Join(p, "nmb-terms-harness"))
			return fmt.Errorf("%s is writable", p)
		}
	}
	return nil
}

func dial() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", dialTo)
	if err == nil {
		_ = c.Close()
	}
	return err
}

func command(d fulld.OoklaDeps, action string) error {
	var out, errb bytes.Buffer
	if code := fulld.OoklaCommand(context.Background(), d, action, &out, &errb); code != 0 {
		return fmt.Errorf("%s: %s", action, errb.String())
	}
	return nil
}

func owner(p string) (uint32, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	return fi.Sys().(*syscall.Stat_t).Uid, nil
}

func install(d fulld.OoklaDeps) error {
	if err := dial(); err != nil {
		return fmt.Errorf("network: %w", err)
	}
	for _, a := range []string{fulld.OoklaAccept, fulld.OoklaInstall} {
		if err := command(d, a); err != nil {
			return err
		}
	}
	prog := filepath.Join(scratch, "nmb-ookla", "1.2.0", "speedtest")
	if uid, err := owner(prog); err != nil || uid != 0 {
		return fmt.Errorf("program %s: uid %d %v", prog, uid, err)
	}
	if uid, err := owner(filepath.Join(scratch, "nmbd", "ookla-install.json")); err != nil || uid != stateUID {
		return fmt.Errorf("install record: uid %d %v", uid, err)
	}
	return nil
}

func withdraw(d fulld.OoklaDeps) error {
	if err := dial(); err == nil {
		return fmt.Errorf("network reachable in the withdraw unit")
	}
	if err := command(d, fulld.OoklaWithdraw); err != nil {
		return err
	}
	for _, p := range []string{filepath.Join(scratch, "nmb-ookla", "1.2.0", "speedtest"), filepath.Join(scratch, "nmbd", "ookla-acceptance.json")} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s left", p)
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 2 || os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "usage (root): terms-harness install|withdraw")
		os.Exit(2)
	}
	err := readOnly("/etc", "/usr/bin")
	if err == nil {
		switch os.Args[1] {
		case "install":
			err = install(deps(archive()))
		case "withdraw":
			err = withdraw(deps(archive()))
		default:
			err = fmt.Errorf("unknown step %q", os.Args[1])
		}
	}
	if err != nil {
		fmt.Println("terms-harness", os.Args[1], "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("terms-harness", os.Args[1], "ok")
}
