package routerd

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/clock/bootfile"
	"nmb/internal/statefile"
	"nmb/internal/status"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// The status path with two real users (B-R22, B-R23; the namespace tier, PC only). The bed's
// uid 0 and its second user, uid 1, are two real users of one kernel, and the layout is the
// router's own with uid 1 in the place of nmb (372): a run root owned by uid 0 with mode 0755,
// the daemon's folder below it owned by uid 1 with mode 0750, the daemon running as uid 1
// without any privilege, and the status client run by uid 0, which reaches the folder as
// root does (it passes the mode) and is told apart by SO_PEERCRED alone.
//
// The daemon runs as a role (a process of uid 1). The bed tells it its run root over an
// abstract socket of the bed's own network namespace, and closing that connection stops it.
// Both ends read their boot stamp from two fixture files of the run root, never the machine's.

// rendezvous is the abstract socket the bed and a daemon role meet on.
func rendezvous(t testing.TB) string { return "@nmb-routerd-" + strings.ToLower(t.Name()) }

// usersFolder is the run folder of the two-user bed: the router's rules, uid 1 for nmb.
func usersFolder(root string) Folder {
	return Folder{Root: root, RootRule: statefile.DirRule{UID: 0, GID: statefile.AnyGroup, Mode: 0o755},
		Name: "nmbd", Rule: statefile.DirRule{UID: 1, GID: 1, Mode: 0o750}}
}

// usersClock is a machine clock on the bed's fixture files.
func usersClock(root string) clock.Clock {
	return clock.New(bootfile.Files{IDPath: filepath.Join(root, "boot_id"), UptimePath: filepath.Join(root, "uptime")}, nil)
}

func TestStatusPathWithTwoRealUsers(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) { twoUsers(t, b) }, netns.Users(2),
		netns.Role("daemon", func(t testing.TB) []byte { return daemonRole(t, true) }),
		netns.Role("daemon-root-unlisted", func(t testing.TB) []byte { return daemonRole(t, false) }))
}

// daemonRole is the daemon as uid 1: it learns its run root from the bed, runs until the bed
// closes the connection, and returns its exit code and its log lines. The table has a row for
// uid 0 (priv) only when rootListed.
func daemonRole(t testing.TB, rootListed bool) []byte {
	conn, err := net.Dial("unix", rendezvous(t))
	if err != nil {
		t.Fatalf("the daemon role: %v", err)
	}
	defer func() { _ = conn.Close() }()
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("the daemon role: no run root: %v", err)
	}
	root := strings.TrimSuffix(line, "\n")
	stop := make(chan os.Signal)
	go func() { // the bed closes the connection: stop
		_, _ = io.Copy(io.Discard, conn)
		close(stop)
	}()
	peers := PeerTable{1: Component}
	if rootListed {
		peers[0] = RootComponent
	}
	out := &syncBuf{}
	code := runBody(Deps{Clock: usersClock(root), Folder: usersFolder(root), Stdout: out, Stderr: out, Stop: stop,
		Pid: os.Getpid(), sandbox: "installed", Scrubber: sharedScrubber(), Profile: "router", Peers: peers, Memory: fixedMemory})
	return []byte("uid=" + itoa(os.Getuid()) + " exit=" + itoa(code) + "\n" + out.String())
}

// usersBed is the bed's side: the run root, and the rendezvous socket.
type usersBed struct {
	t    *testing.T
	b    *netns.Bed
	root string
	ln   net.Listener
	clk  clock.Clock
}

// twoUsers makes the router's folders as root does, then runs the daemon role twice: with
// root in its table (the client is answered; the socket's owner and server are checked
// against real other users) and without (root is refused by the table, and the daemon's log
// names uid 0).
func twoUsers(t *testing.T, b *netns.Bed) {
	u := &usersBed{t: t, b: b, root: b.SmallFS(1 << 20)}
	chmod(t, u.root, 0o755)
	dir := filepath.Join(u.root, "nmbd")
	mkdirMode(t, dir, 0o750)
	if err := os.Chown(dir, 1, 1); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(u.root, "boot_id"), reservedBootID(1)+"\n", 0o444)
	writeFile(t, filepath.Join(u.root, "uptime"), "500.00 1.00\n", 0o444)
	u.clk = usersClock(u.root)
	t.Cleanup(u.untilUnused) // before the bed unmounts the run root
	var err error
	if u.ln, err = net.Listen("unix", rendezvous(t)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = u.ln.Close() }()

	stop, result := u.startDaemon("daemon")
	code, out, errOut := u.untilServed()
	if code != ExitOK || !strings.HasPrefix(out, "daemon: ok\n") || !strings.Contains(out, "\nsandbox: installed\n") || errOut != "" {
		t.Fatalf("root asking the daemon of uid 1: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	u.checkOwners(dir)
	u.wrongOwnerExpected()
	if log := u.stopDaemon(stop, result); strings.Contains(log, `"event":"ipc_`) {
		t.Errorf("the daemon logged a refusal although root is in its table: %s", log)
	}

	stop, result = u.startDaemon("daemon-root-unlisted")
	code, out, errOut = u.untilServed()
	if code != ExitFailure || out != "daemon: unknown\nreason: no_answer\n" || errOut != "" {
		t.Fatalf("root asking a daemon whose table has no row for uid 0: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	log := u.stopDaemon(stop, result)
	for _, want := range []string{`"event":"ipc_peer_unknown","msg":"status socket notice","values":{"count":1,"uid":0}`,
		`"event":"ipc_refused","msg":"status socket notice","values":{"count":1,"uid":0,"verb":"status.get","code":"refused"}`} {
		if !strings.Contains(log, want) {
			t.Errorf("the daemon's log lacks %s:\n%s", want, log)
		}
	}
	u.impostor(dir)
}

// untilUnused waits until nothing of this process uses the run root's file system any more.
// A socket is reached from a thread whose working folder is the socket's folder
// (statefile's folder thread); that thread leaves the folder before the call returns and ends
// with its goroutine a moment later (or, on the main thread, is parked by the Go runtime, which
// is why it must leave first: FIX-statususers), and until then the bed cannot unmount the run root. umount2 with MNT_EXPIRE
// answers EBUSY while the file system is in use and EAGAIN once it is not, and unmounts nothing.
func (u *usersBed) untilUnused() {
	limit := tier.RealDeadline(u.t, waitLimit).Done()
	for syscall.Unmount(u.root, syscall.MNT_EXPIRE) == syscall.EBUSY {
		select {
		case <-limit:
			u.t.Error("the run root stays in use")
			return
		default:
		}
		pause := u.clk.NewTimer(5 * time.Millisecond)
		<-pause.C()
	}
}

// startDaemon starts a daemon role as uid 1 and hands it the run root; closing stop stops it.
func (u *usersBed) startDaemon(role string) (stop net.Conn, result <-chan netns.ChildResult) {
	u.t.Helper()
	res := make(chan netns.ChildResult, 1)
	go func() { res <- u.b.AsUser(1, role) }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := u.ln.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	select {
	case c, ok := <-accepted:
		if !ok {
			u.t.Fatal("the rendezvous socket was closed")
		}
		if _, err := c.Write([]byte(u.root + "\n")); err != nil {
			u.t.Fatal(err)
		}
		return c, res
	case r := <-res:
		u.t.Fatalf("the daemon role ended before it asked for its run root: %v\n%s", r.Err, r.Output)
	case <-tier.RealDeadline(u.t, waitLimit).Done():
		u.t.Fatal("the daemon role never asked for its run root")
	}
	return nil, nil
}

// untilServed asks as root (uid 0) until the daemon's socket takes the connection and the answer
// is the daemon's first published record. The daemon serves the socket a moment before it
// publishes that record (startStatus: listen, then publish), and an answer from between the two
// is the publisher's first state, starting (FIX-usersrace); it is asked again, within the same
// bound. Any other answer is returned as it is, a refusal too.
func (u *usersBed) untilServed() (code int, out, errOut string) {
	u.t.Helper()
	limit := tier.RealDeadline(u.t, waitLimit).Done()
	for {
		code, out, errOut = runClient(u.t, StatusDeps{Clock: u.clk, Folder: usersFolder(u.root), Scrubber: sharedScrubber()})
		early := strings.HasPrefix(out, "daemon: "+string(status.StateStarting)+"\n")
		if !early && !strings.Contains(errOut, codeStatusUnreachable) {
			return code, out, errOut
		}
		select {
		case <-limit:
			u.t.Fatalf("the daemon of uid 1 never served its first published record: exit %d, stdout %q, stderr %q", code, out, errOut)
		default:
		}
		pause := u.clk.NewTimer(10 * time.Millisecond)
		<-pause.C()
	}
}

// stopDaemon closes the rendezvous connection and returns the daemon's log; the role must
// have run as uid 1 and stopped with exit code 0.
func (u *usersBed) stopDaemon(stop net.Conn, result <-chan netns.ChildResult) string {
	u.t.Helper()
	_ = stop.Close()
	res := <-result
	if !res.Passed() || !strings.HasPrefix(string(res.Data), "uid=1 exit=0\n") {
		u.t.Fatalf("the daemon role: %v\ndata %q\n%s", res.Err, res.Data, res.Output)
	}
	return string(res.Data)
}

// checkOwners: what the daemon of uid 1 made belongs to uid 1, with the modes of the brief.
func (u *usersBed) checkOwners(dir string) {
	u.t.Helper()
	for name, want := range map[string]uint32{"ctl.sock": syscall.S_IFSOCK | 0o660, "run.json": syscall.S_IFREG | 0o640, "starts.json": syscall.S_IFREG | 0o640} {
		var st syscall.Stat_t
		if err := syscall.Lstat(filepath.Join(dir, name), &st); err != nil {
			u.t.Fatal(err)
		}
		if st.Uid != 1 || st.Gid != 1 || st.Mode != want {
			u.t.Errorf("%s: uid %d, gid %d, mode %o; want 1, 1, %o", name, st.Uid, st.Gid, st.Mode, want)
		}
	}
}

// wrongOwnerExpected: a client that expects root's socket refuses the socket of uid 1. Two
// checks stand in its way, the owner of the socket's name (read through the folder's handle,
// before the connect) and the server's uid (SO_PEERCRED, after it); from outside they give the
// same answer, so this shows that one of them holds, and impostor below that the second does.
func (u *usersBed) wrongOwnerExpected() {
	u.t.Helper()
	dir, err := usersFolder(u.root).handles()
	if err != nil {
		u.t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if view, why := askSocket(u.clk, dir, 0); view.Known || why != "status_unreachable: refused peer_mismatch" {
		u.t.Errorf("a client that expects uid 0 on the socket of uid 1: %+v, %q", view, why)
	}
}

// impostor (KF-0267): a socket that looks right and is served by the wrong user. Root makes
// ctl.sock in the daemon's folder, gives the socket's name to uid 1 and serves it itself. The
// client's owner check passes; SO_PEERCRED says uid 0 where uid 1 is expected, and the client
// refuses with peer_mismatch before it sends a byte.
func (u *usersBed) impostor(dir string) {
	u.t.Helper()
	path := filepath.Join(dir, "ctl.sock")
	removeAll(u.t, path)
	fd := socketAt(u.t, path)
	if err := os.Lchown(path, 1, 1); err != nil {
		u.t.Fatal(err)
	}
	if err := syscall.Listen(fd, 4); err != nil {
		u.t.Fatal(err)
	}
	got := make(chan int, 1)
	go func() { // accept the client and count what it sends before it leaves
		c, _, err := syscall.Accept(fd)
		if err != nil {
			got <- -1
			return
		}
		buf := make([]byte, 256)
		n, _ := syscall.Read(c, buf)
		_ = syscall.Close(c)
		got <- n
	}()
	code, out, errOut := runClient(u.t, StatusDeps{Clock: u.clk, Folder: usersFolder(u.root), Scrubber: sharedScrubber()})
	if code != ExitFailure || out != "daemon: unknown\nreason: no_answer\n" || errOut != "nmbd: status_unreachable: refused peer_mismatch\n" {
		u.t.Errorf("a socket of uid 1 served by uid 0: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	select {
	case n := <-got:
		if n != 0 {
			u.t.Errorf("the impostor read %d bytes from the client, want none", n)
		}
	case <-tier.RealDeadline(u.t, waitLimit).Done():
		u.t.Error("the client never connected to the impostor: the peer check was not reached")
	}
	_ = syscall.Close(fd)
}
