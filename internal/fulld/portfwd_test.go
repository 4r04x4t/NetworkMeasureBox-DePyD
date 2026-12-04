//go:build !router

package fulld

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/web/api/portfwd"
)

// The page's list round-trips through the state file; none is an empty list.
func TestPortfwdStore(t *testing.T) {
	s := portfwdStore{storedPlaces(t)}
	if got, err := s.Load(); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	want := []portfwd.Rule{{Proto: "tcp", Port: 8443, To: netip.MustParseAddr("192.0.2.10"), ToPort: 443}}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(); err != nil || len(got) != 1 || got[0] != want[0] {
		t.Fatalf("kept: %v %v", got, err)
	}
}

// A factory reset sends an empty list to nmb-netd and removes the page's copy; netd not
// answering fails it and keeps the copy.
func TestResetClearsForwards(t *testing.T) {
	p := storedPlaces(t)
	s := portfwdStore{p}
	if err := s.Save([]portfwd.Rule{{Proto: "tcp", Port: 8443, To: netip.MustParseAddr("192.0.2.10"), ToPort: 443}}); err != nil {
		t.Fatal(err)
	}
	clk := clock.New(nil, nil)
	down := func(context.Context) (net.Conn, error) { return nil, errors.New("down") }
	if p.removePageFiles(down, clk) == nil {
		t.Fatal("reset without netd")
	}
	if got, _ := s.Load(); len(got) != 1 {
		t.Fatal("copy removed without netd")
	}
	got := make(chan string, 1)
	dial := func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			line, _ := bufio.NewReader(b).ReadString('\n')
			got <- line
			_, _ = b.Write([]byte(`{"applied":true,"index":-1,"active":0}` + "\n"))
			_ = b.Close()
		}()
		return a, nil
	}
	if err := p.removePageFiles(dial, clk); err != nil {
		t.Fatal(err)
	}
	if line := <-got; !strings.Contains(line, `"op":"firewall.forward.set"`) || !strings.Contains(line, `"rules":null`) && !strings.Contains(line, `"rules":[]`) {
		t.Fatalf("sent %q", line)
	}
	if rules, _ := s.Load(); len(rules) != 0 {
		t.Fatal("copy kept")
	}
}
