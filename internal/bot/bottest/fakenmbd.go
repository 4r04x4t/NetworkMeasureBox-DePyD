package bottest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// FakeNmbd is the tests' nmbd (brief section 7: a scripted control socket serving status
// records): the real ipc server and the real status publisher on a control socket in a run
// folder of the test's own user, with the details the test sets. The bot's link reads it the
// way it reads nmbd.
type FakeNmbd struct {
	// Root and Name are the run root and the daemon's folder below it; UID owns them.
	Root string
	Name string
	UID  uint32

	mu     sync.Mutex
	pub    *status.Publisher
	srv    *ipc.Server
	ln     *ipc.Listener
	dir    *statefile.Dir
	frozen bool
	calls  int
}

// nmbdMaxAge is nmbd's max_age_ms (15 s).
const nmbdMaxAge = 15 * time.Second

// botPeer gives every uid the component bot: the fake serves the test's own user as the bot.
type botPeer struct{}

func (botPeer) ComponentOf(uint32) ([]string, error) { return []string{"bot"}, nil }

// StartNmbd serves a record with details from a new folder "nmbd" below the run root root,
// which must be a folder of the calling user. Stop ends it.
func StartNmbd(clk clock.Clock, root string, details map[string]any) (*FakeNmbd, error) {
	return StartNmbdWith(clk, root, details, nil)
}

// StartNmbdWith is StartNmbd with more verbs beside status.get (the general build's bot calls
// the speed rows, the outages and the runner; package S-11g).
func StartNmbdWith(clk clock.Clock, root string, details map[string]any, extra []ipc.Verb) (*FakeNmbd, error) {
	n := &FakeNmbd{Root: root, Name: "nmbd", UID: uint32(os.Getuid())} // #nosec G115 -- a uid fits uint32
	if err := os.Mkdir(filepath.Join(root, n.Name), 0o750); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := n.listen(clk, extra); err != nil {
		return nil, err
	}
	return n, n.Set(details)
}

func (n *FakeNmbd) listen(clk clock.Clock, extra []ipc.Verb) error {
	pub, err := status.NewPublisher(status.Options{Clock: clk, Component: "nmbd", MaxAge: nmbdMaxAge,
		LastRestart: status.Restart{Reason: "clean", TS: 1},
		Level:       func() (string, int64, bool) { return "info", 0, false }})
	if err != nil {
		return err
	}
	verb := pub.GetVerb(ipc.Spec{Callers: ipc.Callers{AnyComponent: true}})
	answer := verb.Handle
	verb.Handle = func(ctx context.Context, req *ipc.Request) (any, error) {
		n.mu.Lock()
		n.calls++
		frozen := n.frozen
		n.mu.Unlock()
		if !frozen {
			pub.Touch() // a healthy nmbd confirms its record all the time
		}
		return answer(ctx, req)
	}
	srv, err := ipc.NewServer(ipc.Config{Clock: clk, Self: []string{"nmbd"}, Peers: botPeer{}, Verbs: append([]ipc.Verb{verb}, extra...)})
	if err != nil {
		return err
	}
	rootDir, err := statefile.OpenRoot("RUN", n.Root, statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup})
	if err != nil {
		return err
	}
	defer func() { _ = rootDir.Close() }()
	dir, err := rootDir.Sub(n.Name, statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		return err
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		_ = dir.Close()
		return err
	}
	n.pub, n.srv, n.ln, n.dir = pub, srv, ln, dir
	go func() { _ = srv.Serve(ln) }()
	return nil
}

// Set publishes a record with these details (state ok).
func (n *FakeNmbd) Set(details map[string]any) error {
	names := make([]string, 0, len(details))
	for k := range details {
		names = append(names, k)
	}
	sort.Strings(names)
	members := make([]status.Member, 0, len(names))
	for _, k := range names {
		members = append(members, status.Member{Name: k, Value: details[k]})
	}
	return n.pub.Publish(status.Update{State: status.StateOK, Details: members})
}

// Freeze makes the fake a hung nmbd: it answers, but does not confirm its record any more, so
// the record goes stale after 15 s of the clock. Thaw undoes it.
func (n *FakeNmbd) Freeze(frozen bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.frozen = frozen
}

// Calls is how many status.get calls were answered.
func (n *FakeNmbd) Calls() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls
}

// Stop closes the socket and the server: from then on nobody answers.
func (n *FakeNmbd) Stop() {
	_ = n.srv.Close()
	_ = n.ln.Close()
	_ = n.dir.Close()
}
