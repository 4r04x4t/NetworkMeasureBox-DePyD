//go:build nmbprobe && !router

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/fulld"
)

// The system modes run nmbd's code on the places they are given. Root's places where the
// daemon's user was not found (the case the trace's namespace makes: state_folder_not_of_nmbd):
// --web-password is refused with that reason and writes no file, as nmbd's setWebPassword;
// the clients find no daemon and end with 1; nothing is written below the root.
func TestSystemModesOnRootsPlacesWithoutTheUser(t *testing.T) {
	root := probeRoot(t)
	p := places(root)
	p.UID, p.GID, p.Known, p.Reason = 0, 0, false, fulld.ReasonStateOwner
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	var out, errOut bytes.Buffer
	if code := runSystem(modeWeb, false, p, in, &out, &errOut); code != exitRefused || out.Len() != 0 ||
		errOut.String() != "web-login: refused: "+fulld.ReasonStateOwner+"\n" {
		t.Fatalf("--web-password: exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	for _, mode := range []string{modeStatus, modeOutages, modeResults, modeSpeed, modeSpeedCancel} {
		out.Reset()
		errOut.Reset()
		if code := runSystem(mode, false, p, in, &out, &errOut); code != 1 {
			t.Errorf("--%s without a daemon: exit %d, stdout %q, stderr %q", mode, code, out.String(), errOut.String())
		}
	}
	for _, d := range []string{"run/nmbd", "lib/nmbd", "etc"} {
		left, err := os.ReadDir(filepath.Join(root, d))
		if err != nil || len(left) != 0 {
			t.Fatalf("%s after the clients: %v, %v", d, left, err)
		}
	}
	if strings.Contains(errOut.String(), "refusing to start") {
		t.Fatal(errOut.String())
	}
}
