package ipc

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// The halves of T-IPC-2 and T-C03-83 that need two real users (F-04c section 6 runs T-IPC-2 in
// the integration tier) run in the namespace tier on F-06b's netns.Users: the bed's uid 0 and its
// second user, uid 1, are two real users of one kernel, and SO_PEERCRED gives each of them as it
// is. The sockets are abstract (the bed's own network namespace holds them), so the second user
// reaches them without any folder of the first. The unit-tier stand-ins stay: TestCallerAllowList,
// TestPeerResolvedFromCredentials, TestClientChecksTheServersUser.

// abstractName is a socket name of this test in the bed's own network namespace.
func abstractName(t testing.TB) string { return "@nmb-ipc-" + strings.ToLower(t.Name()) }

const twoUsersFrame = `{"v":1,"id":3,"verb":"config.bridge_handover","args":{}}` + "\n"

// T-IPC-2 with two real users: a verb whose callers are the components of uid 0 ("priv") answers
// a peer of uid 0 and refuses a peer of another real uid (1), and the server asked the Resolver
// for the uid SO_PEERCRED gave, not for its own.
func TestPeerCheckWithTwoRealUsers(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		p := &peers{uid: me()}
		p.set("priv")
		srv, err := NewServer(Config{Clock: fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil), Self: []string{"config"},
			Verbs: []Verb{emptyVerb("config.bridge_handover", Callers{Components: []string{"priv"}})}, Peers: p})
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: abstractName(t), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = srv.Serve(ln) }()
		defer func() { _ = srv.Close() }()
		if got := exchangeOnce(t, abstractName(t)); got != `{"v":1,"id":3,"ok":true,"result":{}}`+"\n" {
			t.Fatalf("the peer of uid 0 (priv): %q", got)
		}
		res := b.AsUser(1, "other")
		if !res.Passed() {
			t.Fatalf("the client as uid 1: %v\n%s", res.Err, res.Output)
		}
		checkError(t, string(res.Data), 3, CodeRefused)
		if asked := p.askedFor(); len(asked) != 2 || asked[0] != me() || asked[1] != 1 {
			t.Fatalf("the Resolver was asked for %v, want [%d 1] (the peers' SO_PEERCRED uids)", asked, me())
		}
	}, netns.Users(2), netns.Role("other", func(t testing.TB) []byte {
		return []byte(exchangeOnce(t, abstractName(t)))
	}))
}

// exchangeOnce sends twoUsersFrame and returns the answer line ("" when the server closed).
func exchangeOnce(t testing.TB, name string) string {
	t.Helper()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte(twoUsersFrame)); err != nil {
		t.Fatalf("write: %v", err)
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	return line
}

// T-C03-83 with an impostor of another real uid: a socket served by uid 1 where the client expects
// its server to be uid 0 is refused by SO_PEERCRED (reason peer_mismatch) before the client sends
// anything. The other half (the owner check through the folder's handle) needs a socket file of
// uid 1 in a folder of uid 0 and stays with its unit stand-in TestClientChecksTheServersUser.
func TestImpostorOfAnotherRealUser(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		done := make(chan struct{})
		var dialErr error
		go func() {
			defer close(done)
			dialErr = dialImpostor(t)
		}()
		res := b.AsUser(1, "impostor")
		<-done
		if e, ok := dialErr.(*Error); !ok || e.Code != CodeRefused || e.Reason() != ReasonPeerMismatch {
			t.Fatalf("a server of uid 1 where uid %d was expected: %v", me(), dialErr)
		}
		if !res.Passed() || string(res.Data) != "accepted=1 bytes=0" {
			t.Fatalf("the impostor: %q %v\n%s", res.Data, res.Err, res.Output)
		}
	}, netns.Users(2), netns.Role("impostor", func(t testing.TB) []byte {
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: abstractName(t), Net: "unix"})
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer func() { _ = ln.Close() }()
		c, err := ln.Accept()
		if err != nil {
			t.Fatalf("accept: %v", err)
		}
		n, _ := io.Copy(io.Discard, c) // until the refusing client closes
		_ = c.Close()
		return []byte("accepted=1 bytes=" + itoa(n))
	}))
}

// dialImpostor dials the abstract socket as a client that expects its server to be uid 0 (me()),
// retrying until the impostor listens, bounded by the test's real deadline.
func dialImpostor(t testing.TB) error {
	ctx := tier.RealDeadline(t, 30*time.Second)
	clk := fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil)
	target := Target{UID: me(), dial: func() (*net.UnixConn, error) {
		for {
			c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: abstractName(t), Net: "unix"})
			if err == nil || ctx.Err() != nil {
				return c, err
			}
		}
	}}
	cl, err := Dial(ctx, clk, target, nil)
	if err == nil {
		_ = cl.Call(ctx, "status.get", map[string]string{}, nil)
		_ = cl.Close()
	}
	return err
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
