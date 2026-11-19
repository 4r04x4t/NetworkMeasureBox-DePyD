package netns_test

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// abstractSocket is an abstract Unix socket name of the test (no file; per network namespace).
func abstractSocket(t testing.TB) string { return "@nmb-" + strings.ToLower(t.Name()) }

// F-04c T-IPC-2: in a bed with two users, a Unix-socket server sees the client's uid and gid 1
// of the bed through SO_PEERCRED.
func TestSecondUserPeerCred(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		l, err := net.Listen("unix", abstractSocket(t))
		if err != nil {
			t.Fatal(err)
		}
		creds := make(chan *unix.Ucred, 1)
		go acceptCred(l, creds)
		res := b.AsUser(1, "client")
		_ = l.Close()
		if !res.Passed() {
			t.Fatalf("the client as uid 1: %s %v\n%s", res.Data, res.Err, res.Output)
		}
		c := <-creds
		if c == nil || c.Uid != 1 || c.Gid != 1 {
			t.Fatalf("SO_PEERCRED %+v, want uid 1 gid 1 (the client said %q)", c, res.Data)
		}
		if string(res.Data) != "uid=1 gid=1 groups=0" {
			t.Errorf("the client saw itself as %q", res.Data)
		}
	}, netns.Users(2), netns.Role("client", func(t testing.TB) []byte {
		c, err := net.Dial("unix", abstractSocket(t))
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		_, _ = c.Write([]byte("hi"))
		_ = c.Close()
		groups, _ := os.Getgroups()
		return []byte(fmt.Sprintf("uid=%d gid=%d groups=%d", os.Getuid(), os.Getgid(), len(groups)))
	}))
}

func acceptCred(l net.Listener, out chan<- *unix.Ucred) {
	c, err := l.Accept()
	if err != nil {
		out <- nil
		return
	}
	defer func() { _ = c.Close() }()
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		out <- nil
		return
	}
	var cred *unix.Ucred
	_ = raw.Control(func(fd uintptr) {
		cred, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	out <- cred
}

// statusLine reads one line of /proc/self/status.
func statusLine(t testing.TB, key string) string {
	t.Helper()
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatalf("no %s line", key)
	return ""
}

// 5.4.1 point 1: a Users bed started unmapped has no capability after its first execve, and the
// full set (its bounding set) after the second, as the mapped uid 0.
func TestUsersReexecGetsCapabilities(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		if c := b.StageOneCapEff(); c != "0000000000000000" {
			t.Errorf("CapEff before the second execve %q, want 0000000000000000", c)
		}
		eff, bnd := statusLine(t, "CapEff"), statusLine(t, "CapBnd")
		if eff != bnd || eff == "0000000000000000" {
			t.Errorf("CapEff after the second execve %s, want the bounding set %s", eff, bnd)
		}
		if uid := os.Getuid(); uid != 0 || b.Users() != 3 {
			t.Errorf("uid %d, users %d", uid, b.Users())
		}
		// Exactly the users asked for are mapped (0 to the caller, 1 and 2 to the first two
		// subordinate ids), and datagram ICMP is open to exactly those gids: a range wider than
		// the map is refused by the kernel (EINVAL) and the bed could not be made.
		um, err := os.ReadFile("/proc/self/uid_map")
		if err != nil {
			t.Fatal(err)
		}
		if l := strings.Split(strings.TrimSpace(string(um)), "\n"); len(l) != 2 || strings.Fields(l[1])[2] != "2" {
			t.Errorf("uid_map %q, want the caller and 2 subordinate ids", um)
		}
		pr, err := os.ReadFile("/proc/sys/net/ipv4/ping_group_range")
		if err != nil || strings.Join(strings.Fields(string(pr)), " ") != "0 2" {
			t.Errorf("ping_group_range %q %v, want 0 2", pr, err)
		}
	}, netns.Users(3))
}

// roleOutcome is what a role child reports of a parent path it ran on a recorder.
func roleOutcome(rec *host.Recorder) []byte {
	return []byte(fmt.Sprintf("skipped=%v failed=%v errors=%q\n%s", rec.Skipped(), rec.Failed(), rec.Errors(), strings.Join(rec.Logs(), "\n")))
}

// 5.4.1 point 4: a Users bed started from inside a user namespace mapped back to the caller (the
// shape of F-00's offline wrapper) ends "not run: newuidmap write refused (EPERM)" with the
// helper's message, never as a run with one user.
func TestUsersNotRunWhenNewuidmapRefused(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		res := b.NestedMappedBack("wrapper")
		out := string(res.Data)
		if !res.Passed() || !strings.HasPrefix(out, "skipped=true failed=false") {
			t.Fatalf("the parent path in the wrapper's shape: %s\n%s", out, res.Output)
		}
		for _, want := range []string{"reason=" + string(tier.ReasonNewuidmapRefused), "Operation not permitted", "feature=users"} {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
	}, netns.Role("wrapper", func(t testing.TB) []byte {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { netns.ParentPath(tb, 2) })
		return roleOutcome(rec)
	}))
}

// 5.4.1 point 4, 5.4.7: when new user namespaces are refused (here by max_user_namespaces 0 in
// a nested namespace; a sandbox gives EPERM), the bed ends "not run: user namespaces refused"
// with the errno.
func TestNotRunWhenUserNamespacesRefused(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		res := b.NestedRoot("sandbox")
		out := string(res.Data)
		if !res.Passed() || !strings.HasPrefix(out, "skipped=true failed=false") {
			t.Fatalf("the start path with namespaces refused: %s\n%s", out, res.Output)
		}
		for _, want := range []string{"reason=" + string(tier.ReasonUserNSRefused), syscall.ENOSPC.Error()} {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
	}, netns.Role("sandbox", func(t testing.TB) []byte {
		if err := netns.WriteSysctl("user/max_user_namespaces", "0"); err != nil {
			t.Fatal(err)
		}
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { netns.StartPath(tb, 0) })
		return roleOutcome(rec)
	}))
}

// 5.1.4, catalogue row 7: a program in the bed's time namespace sees "30 s after boot" on
// CLOCK_BOOTTIME (/proc/uptime) and CLOCK_MONOTONIC, without root.
func TestTimeNamespaceUptime(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		res := b.InTimeNS(30*time.Second, "clocks")
		if !res.Passed() {
			t.Fatalf("the role in a time namespace: %v\n%s", res.Err, res.Output)
		}
		f := strings.Fields(string(res.Data))
		if len(f) != 2 {
			t.Fatalf("clocks %q", res.Data)
		}
		for i, name := range []string{"CLOCK_BOOTTIME (/proc/uptime)", "CLOCK_MONOTONIC"} {
			v, err := strconv.ParseFloat(f[i], 64)
			if err != nil || v < 30 || v >= 90 {
				t.Errorf("%s in the time namespace: %q, want 30 s and a little more", name, f[i])
			}
		}
		plain := b.Main().Child("clocks")
		t.Logf("outside the time namespace the same role saw %q", plain.Data)
	}, netns.Role("clocks", func(t testing.TB) []byte {
		up, err := os.ReadFile("/proc/uptime")
		if err != nil {
			t.Fatal(err)
		}
		var mono unix.Timespec
		if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono); err != nil {
			t.Fatal(err)
		}
		return []byte(strings.Fields(string(up))[0] + " " + strconv.FormatInt(int64(mono.Sec), 10))
	}))
}

// F-04b T-PRUNE-2: a SmallFS of 1 MiB takes 1 MiB of data and then refuses with ENOSPC.
func TestSmallFSFillsAtSize(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		const size = 1 << 20
		f, err := os.Create(filepath.Join(b.SmallFS(size), "fill"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		total, err := fill(f, 4096, 2*size)
		if !errors.Is(err, syscall.ENOSPC) || total > size || total < size-4096 {
			t.Fatalf("wrote %d bytes, then %v; want about %d, then ENOSPC", total, err, size)
		}
	})
}

func fill(f *os.File, chunk, limit int) (int, error) {
	buf := make([]byte, chunk)
	total := 0
	for total < limit {
		n, err := f.Write(buf)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
