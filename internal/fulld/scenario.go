//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/selftest/scenario"
	"nmb/internal/web/api/selftest"
	"nmb/internal/web/server"
)

// Verbs of the guided self test (GAPS6 item 4, P-17): root's CLI; the web area calls the same runner.
const (
	VerbScenarioList     = "selftest.list"
	VerbScenarioStart    = "selftest.start"
	VerbScenarioStatus   = "selftest.status"
	VerbScenarioAnswer   = "selftest.answer"
	VerbScenarioAbort    = "selftest.abort"
	VerbScenarioWatchdog = "selftest.watchdog"
	scenarioVerbTimeout  = 30 * time.Second
)

// harmlessKeys: the watchdog test sets one of them to its running value (router mode's DHCP).
func harmlessKeys() []string {
	return []string{"dhcp_lease_time", "dhcp_enabled", "dns_fallback_enabled"}
}

// scenarioLive is the one runner of the daemon, shared by the CLI's verbs and the web area.
type scenarioLive struct {
	once sync.Once
	r    *scenario.Runner
}

// runner makes the runner on first use and reverts a scenario change an earlier nmbd left.
func (p Places) scenarioRunner(clk clock.Clock) *scenario.Runner {
	s := p.scen
	if s == nil {
		s = &scenarioLive{}
	}
	s.once.Do(func() {
		lg := p.log
		s.r = &scenario.Runner{Env: netdScenario{clk: clk}, Now: clk.Wall, NewID: newChangeID,
			Sleep: func(ctx context.Context, d time.Duration) { _ = clk.Sleep(ctx, d) },
			Logf: func(f string, a ...any) {
				if lg != nil {
					lg.Logger().Info("selftest_scenario", fmt.Sprintf(f, a...))
				}
			}}
		go func() {
			ctx, cancel := clk.WithTimeout(context.Background(), scenarioVerbTimeout)
			defer cancel()
			s.r.Recover(ctx)
		}()
	})
	return s.r
}

// netdScenario is nmb-netd over its socket.
type netdScenario struct{ clk clock.Clock }

func (n netdScenario) net(ctx context.Context, r netdsvc.NetRequest) (netdsvc.NetReply, error) {
	return netdsvc.CallNet(ctx, netdDial, n.clk, r)
}

func (n netdScenario) Look(ctx context.Context) (scenario.Look, error) {
	st, err := netdsvc.Read(ctx, netdDial, n.clk)
	if err != nil {
		return scenario.Look{}, err
	}
	g, err := n.net(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetGet})
	if err != nil {
		return scenario.Look{}, err
	}
	return lookOf(st, g), nil
}

// lookOf reads nmb-netd's status and settings as the checks need them.
func lookOf(st netdsvc.Status, g netdsvc.NetReply) scenario.Look {
	l := scenario.Look{Choice: g.Values["mode"], Pending: g.Pending, PPPUser: g.Values["pppoe_user"] != "",
		WiFiKey: g.Values["wifi_psk"] == netdsvc.SecretSet,
		Online:  st.Measuring.RouteLink != "" && (st.Measuring.HasV4 || st.Measuring.HasV6)}
	if st.Mode != nil {
		l.Mode = st.Mode.Active
		if st.Mode.Pending != nil && l.Pending == "" {
			l.Pending = st.Mode.Pending.ChangeID
		}
	}
	if st.WAN != nil && st.WAN.PPPoE != nil {
		l.PPP = st.WAN.PPPoE.State == "up"
	}
	if st.DHCP != nil {
		l.Clients = st.DHCP.Leases
	}
	return l
}

func (n netdScenario) Set(ctx context.Context, id string, v map[string]string, d time.Duration) (string, error) {
	a, err := n.net(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetSet, ChangeID: id, Values: v, DeadlineS: int(d / time.Second)})
	if err != nil {
		return "", err
	}
	if !a.Applied {
		return a.Code + " " + a.Key, nil
	}
	return "", nil
}

func (n netdScenario) Revert(ctx context.Context, id string) error {
	a, err := n.net(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetRevert, ChangeID: id})
	if err == nil && !a.Applied {
		err = errors.New(a.Code)
	}
	return err
}

func (n netdScenario) Harmless(ctx context.Context) (map[string]string, error) {
	g, err := n.net(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetGet})
	if err != nil {
		return nil, err
	}
	for _, k := range harmlessKeys() {
		// its running value, or "" (the default) for a key set nowhere: either way no change
		if !slices.Contains(g.Locked, k) {
			return map[string]string{k: g.Values[k]}, nil
		}
	}
	return nil, errors.New("no unlocked setting to hold")
}

// ScenarioArgs are the verbs' arguments.
type ScenarioArgs struct {
	ID     string `json:"id,omitempty"`
	Answer string `json:"answer,omitempty"`
	Dry    bool   `json:"dry,omitempty"`
}

// watchdogAnswer is selftest.watchdog's answer (an IPC answer is an object).
type watchdogAnswer struct {
	Results []scenario.Result `json:"results"`
}

// ScenarioList is selftest.list: every scenario with its steps and the preflight now.
type ScenarioList struct {
	Scenarios []ScenarioPlan `json:"scenarios"`
}

// ScenarioPlan is one scenario's dry run.
type ScenarioPlan struct {
	scenario.Scenario
	Preflight []scenario.Result `json:"preflight"`
	Error     string            `json:"error,omitempty"`
}

// scenarioPlans is the dry run of every scenario (or of one).
func scenarioPlans(ctx context.Context, r *scenario.Runner, only string) (ScenarioList, error) {
	var out ScenarioList
	for _, s := range scenario.All() {
		if only != "" && s.ID != only {
			continue
		}
		sc, pre, err := r.Plan(ctx, s.ID)
		pl := ScenarioPlan{Scenario: sc, Preflight: pre}
		if err != nil {
			pl.Error = err.Error()
		}
		out.Scenarios = append(out.Scenarios, pl)
	}
	if len(out.Scenarios) == 0 {
		return out, scenario.ErrUnknown
	}
	return out, nil
}

// scenarioVerbs are root's verbs over the runner.
func (p Places) scenarioVerbs(clk clock.Clock) []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	r := p.scenarioRunner(clk)
	v := func(name string, h func(ctx context.Context, a ScenarioArgs) (any, error)) ipc.Verb {
		return ipc.Verb{Spec: ipc.Spec{Name: name, Callers: callers, AnswerTimeout: scenarioVerbTimeout},
			Handle: func(ctx context.Context, q *ipc.Request) (any, error) {
				var a ScenarioArgs
				if len(q.Args) > 0 && json.Unmarshal(q.Args, &a) != nil {
					return nil, errors.New("bad arguments")
				}
				return h(ctx, a)
			}}
	}
	ok := func(err error) (any, error) { return r.Status(), err }
	return []ipc.Verb{
		v(VerbScenarioList, func(ctx context.Context, a ScenarioArgs) (any, error) { return scenarioPlans(ctx, r, a.ID) }),
		v(VerbScenarioStart, func(ctx context.Context, a ScenarioArgs) (any, error) { return r.Start(ctx, a.ID) }),
		v(VerbScenarioStatus, func(context.Context, ScenarioArgs) (any, error) { return r.Status(), nil }),
		v(VerbScenarioAnswer, func(_ context.Context, a ScenarioArgs) (any, error) { return ok(r.Answer(a.Answer)) }),
		v(VerbScenarioAbort, func(context.Context, ScenarioArgs) (any, error) { return ok(r.Abort()) }),
		v(VerbScenarioWatchdog, func(ctx context.Context, _ ScenarioArgs) (any, error) {
			return watchdogAnswer{r.WatchdogTest(ctx)}, nil
		}),
	}
}

// ScenarioSystem is nmb-cli selftest: list, plan ID (dry run), start ID, status, answer
// done|failed|skip, abort, watchdog (arm and disarm with the running values).
func ScenarioSystem(op, arg string, call func(ctx context.Context, verb string, args, out any) error, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioVerbTimeout+5*time.Second)
	defer cancel()
	var err error
	switch op {
	case "list", "plan":
		var l ScenarioList
		err = call(ctx, VerbScenarioList, ScenarioArgs{ID: arg}, &l)
		if err == nil {
			printPlans(stdout, l, op == "plan")
			return 0
		}
	case "watchdog":
		var a watchdogAnswer
		err = call(ctx, VerbScenarioWatchdog, ScenarioArgs{}, &a)
		if err == nil {
			return printResults(stdout, a.Results)
		}
	default:
		verb := map[string]string{"start": VerbScenarioStart, "status": VerbScenarioStatus, "answer": VerbScenarioAnswer, "abort": VerbScenarioAbort}[op]
		var st scenario.State
		err = call(ctx, verb, ScenarioArgs{ID: arg, Answer: arg}, &st)
		if err == nil {
			printState(stdout, st)
			return 0
		}
	}
	_, _ = fmt.Fprintf(stderr, "selftest %s: %v\n", op, err)
	return 1
}

func printPlans(w io.Writer, l ScenarioList, steps bool) {
	for _, s := range l.Scenarios {
		_, _ = fmt.Fprintf(w, "%s: changes %v; nmb-netd restores it after 45 min whatever happens\n", s.ID, s.Change)
		if s.Error != "" {
			_, _ = fmt.Fprintf(w, "  preflight not checked: %s\n", s.Error)
		}
		for _, x := range s.Preflight {
			_, _ = fmt.Fprintf(w, "  preflight %-4s %s\n", x.Verdict, x.Check)
		}
		if steps {
			printSteps(w, s.Steps)
		}
	}
}

func printSteps(w io.Writer, steps []scenario.Step) {
	for _, st := range steps {
		who := "box"
		if st.Person {
			who = "you"
		}
		_, _ = fmt.Fprintf(w, "  step %-12s (%s) %s\n", st.ID, who, st.Say)
	}
}

func printState(w io.Writer, st scenario.State) {
	_, _ = fmt.Fprintf(w, "%s %s step=%s\n", st.Phase, st.Scenario, st.Step)
	if st.Phase == scenario.PhaseWaiting {
		_, _ = fmt.Fprintf(w, ">>> %s\n    (nmb-cli selftest answer done|failed|skip)\n", st.Say)
	}
	_ = printResults(w, st.Results)
}

func printResults(w io.Writer, rs []scenario.Result) int {
	code := 0
	for _, x := range rs {
		if x.Verdict == scenario.Fail {
			code = 1
		}
		_, _ = fmt.Fprintf(w, "  %-4s [%s] %s %s\n", x.Verdict, x.Step, x.Check, x.Detail)
	}
	return code
}

// scenarioArea registers the guided self test's web area over the daemon's one runner.
func (p Places) scenarioArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := selftest.New(p.scenarioRunner(clk), gp.Audit)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
