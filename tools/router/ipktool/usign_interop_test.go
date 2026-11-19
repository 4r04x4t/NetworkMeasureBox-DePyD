package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Interop with the real usign of OpenWrt 22.03.7, run under qemu-mips-static with the image's
// rootfs. Runs only when NMB_ROUTER_ROOTFS names that rootfs (tools/router/build.sh sets it).
func TestUsignInterop(t *testing.T) {
	root := os.Getenv("NMB_ROUTER_ROOTFS")
	if root == "" {
		t.Skip("NMB_ROUTER_ROOTFS not set")
	}
	qemu, err := exec.LookPath("qemu-mips-static")
	if err != nil {
		t.Fatalf("NMB_ROUTER_ROOTFS is set but qemu-mips-static is not found: %v", err)
	}
	dir := t.TempDir()
	k := throwawayKey(t, 11)
	msg := filepath.Join(dir, "m")
	mustWrite(t, msg, "hello\n", 0o644)
	mustWrite(t, msg+".sig", string(k.Sign([]byte("hello\n"))), 0o644)
	mustWrite(t, filepath.Join(dir, "k.pub"), string(k.Public().Marshal("throwaway")), 0o644)
	usign := func(m string) ([]byte, error) {
		return exec.Command(qemu, "-L", root, // #nosec G204 G702 -- test only: qemu from PATH, the rootfs the developer named, no shell
			filepath.Join(root, "usr/bin/usign"), "-V", "-q", "-m", m, "-x", msg+".sig", "-p", filepath.Join(dir, "k.pub")).CombinedOutput()
	}
	if b, err := usign(msg); err != nil {
		t.Fatalf("usign refused our signature: %v %s", err, b)
	}
	mustWrite(t, filepath.Join(dir, "m2"), "hellO\n", 0o644)
	if _, err := usign(filepath.Join(dir, "m2")); err == nil {
		t.Fatal("usign accepted a changed message")
	}
}
