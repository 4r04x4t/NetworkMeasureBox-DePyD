package peercred

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// LOGFIX item 2: the refusal names the peer's uid, gid, pid and comm (before: only the code).
func TestRefusalNamesThePeer(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	cl, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	c, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	got := Refusal("x_peer_refused", c, func(pid int32) string {
		if int(pid) != os.Getpid() {
			t.Errorf("pid %d, want %d", pid, os.Getpid())
		}
		return "nmb-cli\n"
	})
	want := "x_peer_refused uid=" + strconv.Itoa(os.Getuid()) + " gid=" + strconv.Itoa(os.Getgid()) +
		" pid=" + strconv.Itoa(os.Getpid()) + " comm=nmb-cli"
	if got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestCommIsCleanedAndAbsentIsNamed(t *testing.T) {
	p := Peer{UID: 1, GID: 2, PID: 3}
	cases := map[string]string{"": NoComm, "a b\"c\x01": "a_b_c_", strings.Repeat("z", 30): strings.Repeat("z", commMax)}
	for in, want := range cases {
		got := Text("c", p, func(int32) string { return in })
		if !strings.HasSuffix(got, " comm="+want) {
			t.Errorf("%q: %q", in, got)
		}
	}
	if got := Text("c", p, nil); !strings.HasSuffix(got, "comm="+NoComm) {
		t.Errorf("nil comm: %q", got)
	}
}

func FuzzCleanComm(f *testing.F) {
	f.Add("nmbd\n")
	f.Fuzz(func(t *testing.T, s string) {
		c := cleanComm(s)
		if len(c) > commMax || strings.ContainsAny(c, " \"\\\n\x00") {
			t.Fatalf("%q -> %q", s, c)
		}
	})
}
