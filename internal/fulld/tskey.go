//go:build !router

package fulld

import (
	"context"
	"errors"
	"fmt"
	"io"
	"nmb/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nmb/internal/tailscale"
)

// The headless Tailscale login of the general build (package TS-INSTALL, owner 2026-12-04):
// nmbd --tailscale-key-login, run as root by nmb-tailscale-key.service when an auth key file was
// left by the installer (/etc/nmb/tailscale-authkey, root 0600) or dropped on the boot
// partition. The key goes once to tailscaled over its LocalAPI (tailscale.LoginAuthKey) and the
// file is overwritten and removed, whatever tailscaled answered; only when tailscaled is not
// running is it kept for the unit's next start. The key is never printed, logged or kept.

// tsKeyFiles are the places an auth key is looked for, in order: the installer's, then the
// boot partition's (Raspberry Pi OS and Ubuntu mount it at /boot/firmware).
func tsKeyFiles() []string {
	return []string{"/etc/nmb/tailscale-authkey", "/boot/firmware/nmb-tailscale-authkey", "/boot/nmb-tailscale-authkey"}
}

// tsKeyMax bounds the file read (a key is at most 200 bytes, a line end and spaces allowed).
const tsKeyMax = 256

// tsKeyWait bounds the login (the start call and the prefs change).
const tsKeyWait = 45 * time.Second

// TailscaleKeySystem is nmbd --tailscale-key-login on the system: root only.
func TailscaleKeySystem(stdout, stderr io.Writer) int {
	if os.Getuid() != 0 {
		_, _ = fmt.Fprintln(stderr, "nmbd: --tailscale-key-login: root only")
		return 1
	}
	clk := clock.New(nil, nil)
	c := tailscale.New(System().TailscaleSocket, clk)
	return tsKeyLogin(tsKeyFiles(), c.LoginAuthKey, clk, stdout, stderr)
}

// tsKeyLogin uses the first key file found in files. Exit 0: handed to tailscaled, or no file; 1: refused
// or failed (the file is removed); 2: tailscaled is not running (the file is kept).
func tsKeyLogin(files []string, login func(context.Context, string) error, clk clock.Clock, stdout, stderr io.Writer) int {
	for _, f := range files {
		key, err := readKeyFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			shred(f)
			_, _ = fmt.Fprintf(stderr, "nmbd: tailscale key %s: %v; removed\n", f, err)
			return 1
		}
		ctx, cancel := clk.WithTimeout(context.Background(), tsKeyWait)
		err = login(ctx, key)
		cancel()
		if errors.Is(err, tailscale.ErrNotRunning) {
			_, _ = fmt.Fprintf(stderr, "nmbd: tailscale key %s: tailscaled is not running; kept for the next start\n", f)
			return 2
		}
		shred(f)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "nmbd: tailscale key %s: login refused (%s); removed\n", f, tsKeyReason(err))
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "tailscale-key: the key in %s was handed to tailscaled (it logs in or refuses on its own; see tailscale status); removed\n", f)
		return 0
	}
	_, _ = fmt.Fprintln(stdout, "tailscale-key: no key file")
	return 0
}

// tsKeyReason is a fixed word for err: tailscaled's own text could hold the key.
func tsKeyReason(err error) string {
	switch {
	case errors.Is(err, tailscale.ErrBadAuthKey):
		return "not a Tailscale auth key"
	case errors.Is(err, tailscale.ErrForbidden):
		return "forbidden"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "tailscaled refused it"
}

// readKeyFile reads a key file: a regular file (no link), at most tsKeyMax bytes, one key.
func readKeyFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- the key file of nmbd's own folder, no link followed
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return "", errors.New("a link, not a file")
		}
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > tsKeyMax {
		return "", errors.New("not a small regular file")
	}
	b := make([]byte, tsKeyMax+1)
	n, _ := io.ReadFull(f, b)
	key := strings.TrimSpace(string(b[:n]))
	clear(b)
	if n > tsKeyMax || !tailscale.ValidAuthKey(key) {
		return "", tailscale.ErrBadAuthKey
	}
	return key, nil
}

// shred overwrites the file's bytes with zeros, syncs and removes it, then syncs its folder.
// A link is removed, not followed.
func shred(path string) {
	if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0); err == nil { // #nosec G304 -- the key file of nmbd's own folder, no link followed
		if st, err := f.Stat(); err == nil && st.Mode().IsRegular() {
			_, _ = f.Write(make([]byte, min(st.Size(), 4096)))
			_ = f.Sync()
		}
		_ = f.Close()
	}
	_ = os.Remove(path)
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
