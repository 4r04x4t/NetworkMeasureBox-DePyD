package nl_test

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sort"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform"
	"nmb/platform/linux/nl"
)

func TestMain(m *testing.M) { host.Main(m) }

// hangLimit fails a test whose kernel answer never comes; it never decides a result.
const hangLimit = 20 * time.Second

func wan24(n int) netip.Prefix { return netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, n), 24) }

// ifinfomsg is an empty struct ifinfomsg (16 bytes).
func ifinfomsg() []byte { return make([]byte, 16) }

// linkNames dumps the links with nl and returns index -> name.
func linkNames(ctx context.Context, c *nl.Conn) (map[int32]string, error) {
	msgs, err := c.Execute(ctx, "link dump", nl.Message{Header: nl.Header{Type: unix.RTM_GETLINK, Flags: nl.FlagDump}, Data: ifinfomsg()})
	if err != nil {
		return nil, err
	}
	out := map[int32]string{}
	for _, m := range msgs {
		if m.Type != unix.RTM_NEWLINK || len(m.Data) < 16 {
			return nil, errors.New("not a link message")
		}
		attrs, err := nl.ParseAttrs(binary.NativeEndian, m.Data[16:])
		if err != nil {
			return nil, err
		}
		name, ok := nl.Find(attrs, unix.IFLA_IFNAME)
		if !ok {
			return nil, errors.New("link without a name")
		}
		out[int32(binary.NativeEndian.Uint32(m.Data[4:]))] = name.String() // #nosec G115 -- ifindex is a kernel int
	}
	return out, nil
}

// T-N01-01 (nl part), REQ-RM-0021, REQ-RM-1263, REQ-RM-1414, REQ-PP-0034: a link dump of nl on
// the real kernel in a namespace names the same links as the test bed's separate writer
// (F-06 decision Q6), with strict dump checking on; a refusal comes back as the platform error
// with the errno.
func TestNlDumpMatchesTestbed(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		want := map[int32]string{}
		for _, l := range a.Links() {
			want[l.Index] = l.Name
		}
		err := a.Do(func() error {
			c, err := nl.Dial(unix.NETLINK_ROUTE)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			if !c.Strict() {
				t.Error("NETLINK_GET_STRICT_CHK is off")
			}
			got, err := linkNames(tier.RealDeadline(t, hangLimit), c)
			if err != nil {
				return err
			}
			sameLinks(t, got, want)
			checkRefusal(t, c)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func sameLinks(t *testing.T, got, want map[int32]string) {
	t.Helper()
	if len(got) != len(want) || len(got) < 2 {
		t.Errorf("links %v, test bed %v", got, want)
	}
	for i, n := range want {
		if got[i] != n {
			t.Errorf("link %d: nl %q, test bed %q", i, got[i], n)
		}
	}
}

// checkRefusal deletes a link index that does not exist: not_found with ENODEV, confirmed by
// the kernel's acknowledgement.
func checkRefusal(t *testing.T, c *nl.Conn) {
	t.Helper()
	body := ifinfomsg()
	binary.NativeEndian.PutUint32(body[4:], 0x7ffffff0)
	_, err := c.Execute(tier.RealDeadline(t, hangLimit), "link delete", nl.Message{Header: nl.Header{Type: unix.RTM_DELLINK}, Data: body})
	var pe *platform.Error
	if !errors.As(err, &pe) || pe.Code != nl.CodeNotFound || pe.Errno != "ENODEV" {
		t.Errorf("delete of a missing link: %v", err)
	}
}

// O-F04-457, N01-R10 (net/nl-forged-sender on the real kernel): another process's netlink
// socket cannot put a datagram into nl's connected socket; if a kernel ever delivered one, the
// sender check would drop it. Either way the next answer is the kernel's.
func TestNlForgedSenderRefused(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a := b.Node("a")
		err := a.Do(func() error {
			c, err := nl.Dial(unix.NETLINK_ROUTE)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			sendErr := forge(t, c)
			if sendErr == nil {
				t.Log("the kernel delivered the forged datagram; the sender check must drop it")
			} else if !errors.Is(sendErr, unix.ECONNREFUSED) {
				t.Errorf("forged send: %v, want ECONNREFUSED", sendErr)
			}
			if _, err := linkNames(tier.RealDeadline(t, hangLimit), c); err != nil {
				t.Errorf("dump after the forgery: %v", err)
			}
			if f := c.Stats().Forged; (sendErr == nil) != (f == 1) {
				t.Errorf("forged datagrams counted %d, send error %v", f, sendErr)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

// forge sends an acknowledgement-shaped datagram to c's port id from an unconnected socket.
func forge(t *testing.T, c *nl.Conn) error {
	t.Helper()
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		t.Fatal(err)
	}
	ack := nl.AppendMessage(binary.NativeEndian, nil, nl.Message{Header: nl.Header{Type: nl.TypeError, Seq: 1, Pid: c.Pid()}, Data: make([]byte, 20)})
	return unix.Sendto(fd, ack, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Pid: c.Pid()})
}

// T-N01-02 (nl part), REQ-RM-0021, REQ-RM-0177, O-F04-391: an address added in the namespace
// arrives as an event; a subscription whose small buffer overflows reports ErrResync instead of
// losing events silently; the effective buffer size is read back.
func TestNlEventsAndResync(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		var fast, small *nl.Sub
		err := a.Do(func() (err error) {
			groups := []uint32{unix.RTNLGRP_LINK, unix.RTNLGRP_IPV4_IFADDR}
			if fast, err = nl.Subscribe(unix.NETLINK_ROUTE, groups, 0); err != nil {
				return err
			}
			small, err = nl.Subscribe(unix.NETLINK_ROUTE, groups, 1)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = fast.Close(), small.Close() }()
		t.Logf("receive buffers: default %d bytes, smallest %d bytes", fast.RcvBuf(), small.RcvBuf())
		b.Addr(a, "v0", wan24(1))
		waitAddr(t, fast)
		for n := 2; n < 120; n++ {
			b.Addr(a, "v0", wan24(n))
		}
		waitResync(t, small)
	})
}

// waitAddr reads events until an RTM_NEWADDR; the first one must come within one wait of
// 100 ms after the address was added (brief N-01 T-N01-02), later reads only skip link events.
func waitAddr(t *testing.T, s *nl.Sub) {
	t.Helper()
	ctx := tier.RealDeadline(t, hangLimit)
	for ctx.Err() == nil {
		msgs, err := s.Receive(100 * time.Millisecond)
		if errors.Is(err, nl.ErrNoEvent) {
			t.Fatal("no event within 100 ms of the change")
		}
		if err != nil {
			t.Fatalf("receive: %v", err)
		}
		if hasType(msgs, unix.RTM_NEWADDR) {
			return
		}
	}
	t.Fatal("no RTM_NEWADDR event")
}

func hasType(msgs []nl.Message, typ uint16) bool {
	for _, m := range msgs {
		if m.Type == typ {
			return true
		}
	}
	return false
}

func waitResync(t *testing.T, s *nl.Sub) {
	t.Helper()
	for range 1000 {
		_, err := s.Receive(time.Second)
		switch {
		case errors.Is(err, nl.ErrResync):
			return
		case errors.Is(err, nl.ErrNoEvent):
			t.Fatal("every event was read: the small buffer never overflowed")
		case err != nil:
			t.Fatalf("receive: %v", err)
		}
	}
	t.Fatal("no ErrResync")
}

// The generic netlink family lookup on the real kernel: the control family itself (always
// built) with its group; a family the kernel lacks is not_found.
func TestNlGenericFamily(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		err := b.Node("a").Do(func() error {
			c, err := nl.Dial(unix.NETLINK_GENERIC)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			ctx := tier.RealDeadline(t, hangLimit)
			f, err := c.FamilyByName(ctx, "nlctrl")
			if err != nil {
				return err
			}
			names := make([]string, 0, len(f.Groups))
			for n := range f.Groups {
				names = append(names, n)
			}
			sort.Strings(names)
			if f.ID != 0x10 || f.Groups["notify"] == 0 {
				t.Errorf("nlctrl: id %#x, groups %v", f.ID, names)
			}
			_, err = c.FamilyByName(ctx, "nmb-none")
			var pe *platform.Error
			if !errors.As(err, &pe) || pe.Code != nl.CodeNotFound {
				t.Errorf("a missing family: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
