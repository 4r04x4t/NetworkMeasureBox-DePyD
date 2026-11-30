package log

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// peers is the test's System.ComponentOf: what the test user's uid hosts (one user on the PC;
// F-06b's netns.Users gives real second users).
type peers struct {
	mu    sync.Mutex
	comps []string
}

func (p *peers) set(c ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.comps = c
}

func (p *peers) ComponentOf(uint32) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.comps...), nil
}

// runDir opens RUN/<comp> of a throwaway layout as the checked folder the socket lives in.
func runDir(t testing.TB, run, comp string) *statefile.Dir {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(run, comp), 0o750); err != nil {
		t.Fatal(err)
	}
	root, err := statefile.OpenRoot("RUN", run, statefile.DirRule{UID: me(), GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d, err := root.Sub(comp, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// serve serves a logger's verbs on RUN/<comp>/ctl.sock.
func serve(t testing.TB, b *bed, l *Logger, dir *statefile.Dir, p *peers) {
	t.Helper()
	srv, err := ipc.NewServer(ipc.Config{Clock: b.clk, Self: []string{l.Component().String()},
		Verbs: l.Verbs(VerbSpecs()), Peers: p, Notice: l.IPCNotice})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
}

func dialLog(t testing.TB, ctx context.Context, b *bed, dir *statefile.Dir) *ipc.Client {
	t.Helper()
	cl, err := ipc.Dial(ctx, b.clk, ipc.ComponentTarget(dir, me()), VerbSpecs())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// T-C03-06 (REQ-PP-0152, O-F04-328): log.level over the component's own socket: the socket names
// the component, the answer carries the level and its end; a uid outside the verb's callers is
// refused; "*" is the API's loop over every component's socket.
func TestLogLevelVerb(t *testing.T) {
	b := newBed(t)
	run, _ := host.Layout(t).Dir(host.RootRun)
	p := &peers{}
	p.set("web")
	dirs := map[string]*statefile.Dir{}
	logs := map[string]*Logger{}
	for _, comp := range []Component{CompNetd(), CompProbe()} {
		logs[comp.String()] = b.logger(comp, ComponentOptions{})
		dirs[comp.String()] = runDir(t, run, comp.String())
		serve(t, b, logs[comp.String()], dirs[comp.String()], p)
	}
	ctx := tier.RealDeadline(t, 30*time.Second)
	var ans levelAnswer
	ttl := int64(600)
	if err := dialLog(t, ctx, b, dirs["netd"]).Call(ctx, VerbLevel, levelArgs{Level: "debug", TTLS: &ttl, By: "owner"}, &ans); err != nil {
		t.Fatal(err)
	}
	if ans.Level != "debug" || ans.UntilTS == nil || *ans.UntilTS != testStart.Add(10*time.Minute).UnixMilli() ||
		logs["probe"].st.level.effective() != LevelInfo {
		t.Fatalf("answer %+v; probe at %s", ans, logs["probe"].st.level.effective())
	}
	for comp, dir := range dirs { // "*": the API's loop over each component's socket
		if err := dialLog(t, ctx, b, dir).Call(ctx, VerbLevel, levelArgs{Level: "warn", By: "cli"}, &ans); err != nil || ans.Level != "warn" {
			t.Fatalf("%s: %+v %v", comp, ans, err)
		}
	}
	p.set("probe")
	err := dialLog(t, ctx, b, dirs["netd"]).Call(ctx, VerbLevel, levelArgs{Level: "debug", By: "owner"}, &ans)
	if ipc.CodeOf(err) != ipc.CodeRefused || logs["netd"].st.level.effective() != LevelWarn {
		t.Fatalf("a caller outside the list: %v, level %s", err, logs["netd"].st.level.effective())
	}
	p.set("web")
	err = dialLog(t, ctx, b, dirs["netd"]).Call(ctx, VerbPurge, purgeArgs{Scope: ScopeAll}, nil)
	if ipc.CodeOf(err) != ipc.CodeRefused {
		t.Fatalf("log.purge from the API: %v", err)
	}
}

// actorCases are the vector log/actor-by (O-F04-037).
func TestActorByVectors(t *testing.T) {
	b := newBed(t)
	run, _ := host.Layout(t).Dir(host.RootRun)
	p := &peers{}
	p.set("web")
	l := b.logger(CompNetd(), ComponentOptions{})
	dir := runDir(t, run, "netd")
	serve(t, b, l, dir, p)
	ctx := tier.RealDeadline(t, 30*time.Second)
	cl := dialLog(t, ctx, b, dir)
	var refused []string
	for _, v := range loadVectors(t, "actor-by.json", "actor_by") {
		var in struct {
			By string `json:"by"`
		}
		var want struct {
			Accepted bool `json:"accepted"`
		}
		mustJSON(t, v.Input, &in)
		mustJSON(t, v.Expect, &want)
		before := l.st.level.effective()
		err := cl.Call(ctx, VerbLevel, levelArgs{Level: "debug", By: in.By}, nil)
		if want.Accepted != (err == nil) {
			t.Fatalf("%s: by %q: %v", v.ID, in.By, err)
		}
		var ie *ipc.Error
		if !want.Accepted {
			refused = append(refused, in.By)
			if !errors.As(err, &ie) || ie.Code != ipc.CodeInvalid || len(ie.Issues) != 1 || ie.Issues[0].Field != "by" ||
				l.st.level.effective() != before {
				t.Fatalf("%s: %+v, level %s", v.ID, err, l.st.level.effective())
			}
			continue
		}
		if ev := b.events.all(); !strings.Contains(ev[len(ev)-1], `"by":"`+in.By+`"`) {
			t.Errorf("%s: the event does not carry by unchanged: %v", v.ID, ev[len(ev)-1])
		}
	}
	b.core.Close()
	seen := strings.Join(b.events.all(), "\n") + string(ringText(b)) + b.out.String()
	for _, r := range refused {
		if r != "" && strings.Contains(seen, `"`+r+`"`) { // as a JSON string: "maint:" is a prefix of an accepted value
			t.Errorf("the refused value %q appears in an event, line or the stream", r)
		}
	}
}
