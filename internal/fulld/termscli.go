//go:build !router

package fulld

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooklasvc"
	"nmb/internal/oonisvc"
	"nmb/internal/speed/ookla"
	"nmb/internal/web/api/terms"
)

// nmb-cli terms (owner, 2026-12-05): list, show, accept and withdraw an engine's terms from the
// command line. It reads and writes the very records the web terms page does (the same
// terms.Deps functions: Ookla's acceptance record, RTR's consent, OONI's consent), so the page
// and the CLI always show the same state. Accept prints the terms first and takes the owner's
// typed "yes" (nmb-cli asks only on a terminal and refuses --yes). The daemon logs each change
// through terms.note (cli_* events, beside the page's web_* ones).

// The operations.
const (
	TermsList     = "list"
	TermsShow     = "show"
	TermsAccept   = "accept"
	TermsWithdraw = "withdraw"
)

// The engines with terms.
const (
	EngineOokla = "ookla"
	EngineRTR   = "rtr"
	EngineOONI  = "ooni"
)

// TermsEngines are the engines nmb-cli terms knows, in list order.
func TermsEngines() []string { return []string{EngineOokla, EngineRTR, EngineOONI} }

// ooniRisksURL and ooniSummary: NMB's short summary of OONI Probe's risks (the web card's).
const (
	ooniRisksURL = "https://ooni.org/about/risks/"
	ooniSummary  = `OONI Probe: you accept that this box tests which websites and apps are blocked on your
network. Others on the network (your provider, an employer, a state) can see these tests;
in some countries they can be unlawful or dangerous. Read the risks first:
  ` + ooniRisksURL + `
The results are kept on this box; uploading them to OONI stays off (the web page can turn it on).`
)

// termsBound bounds one network step (RTR's terms call).
const termsBound = 30 * time.Second

// TermsCLIDeps are the command's parts: the terms page's own functions and the daemon's log.
type TermsCLIDeps struct {
	UID          int
	Now          func() time.Time
	OoklaState   func() terms.OoklaState
	OoklaAccept  func(at time.Time) error
	OoklaCommand func(action string, stdout, stderr io.Writer) int // install and withdraw, as nmbd --ookla-*
	RTR          terms.RTRDeps
	OONI         terms.OONIDeps
	Note         func(event, name string) error // the daemon's log line (terms.note)
	In           io.Reader                      // the owner's typed answer
}

// TermsSystem runs nmb-cli terms on the real machine as the calling user.
func TermsSystem(op, engine string, call func(ctx context.Context, verb string, args, out any) error, in io.Reader, stdout, stderr io.Writer) int {
	p, clk := System(), clock.New(nil, nil)
	st := rtrState{o: StateOpener{Open: p.openState, Rule: p.fileRule(), Root: p.StateRoot}}
	d := TermsCLIDeps{UID: realMachine().getuid(), Now: clk.Wall, In: in,
		OoklaState:  func() terms.OoklaState { return ooklaTermsState(st, ookla.Pin, ooklasvc.SocketPath) },
		OoklaAccept: func(at time.Time) error { return ooklaWebAccept(st, ookla.Pin, at) },
		OoklaCommand: func(action string, o, e io.Writer) int {
			return OoklaCommandSystem(action, o, e)
		},
		RTR: p.rtrTerms(st, clk), OONI: ooniTerms(st, oonisvc.SocketPath, clk),
		Note: func(event, name string) error {
			ctx, cancel := clk.WithTimeout(context.Background(), termsBound)
			defer cancel()
			var ack struct{}
			return call(ctx, "terms.note", map[string]string{"event": event, "name": name}, &ack)
		}}
	if !p.Known {
		_, _ = fmt.Fprintf(stderr, "terms: refused: %s\n", p.Reason)
		return 1
	}
	return Terms(context.Background(), d, op, engine, stdout, stderr)
}

// Terms runs one operation.
func Terms(ctx context.Context, d TermsCLIDeps, op, engine string, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "terms: refused: %s\n", reason)
		return 1
	}
	switch {
	case op == TermsList:
		termsList(d, stdout)
		return 0
	case !knownEngine(engine):
		return refuse("unknown engine " + engine)
	case op == TermsShow:
		if reason := termsShow(ctx, d, engine, stdout); reason != "" {
			return refuse(reason)
		}
		return 0
	case d.UID != rootUID:
		return refuse("root only")
	case op == TermsAccept:
		return termsAccept(ctx, d, engine, stdout, stderr)
	case op == TermsWithdraw:
		return termsWithdraw(d, engine, stdout, stderr)
	}
	return refuse("unknown operation " + op)
}

func knownEngine(e string) bool {
	for _, k := range TermsEngines() {
		if e == k {
			return true
		}
	}
	return false
}

// termsList prints one line per engine: its state and where its terms are.
func termsList(d TermsCLIDeps, stdout io.Writer) {
	o := d.OoklaState()
	_, _ = fmt.Fprintf(stdout, "ookla  %-12s  %s (nmb-cli terms show ookla)\n", ooklaWord(o), ookla.LinkTerms)
	r := d.RTR.State()
	rs, url := terms.StateNotAccepted, "nmb-cli terms show rtr"
	if r.Accepted {
		rs, url = terms.StateAccepted, fmt.Sprintf("%s (version %d)", r.URL, r.Version)
	}
	_, _ = fmt.Fprintf(stdout, "rtr    %-12s  %s\n", rs, url)
	n := d.OONI.State()
	ns := terms.StateNotAccepted
	if n.Accepted {
		ns = terms.StateAccepted
	}
	_, _ = fmt.Fprintf(stdout, "ooni   %-12s  %s (nmb-cli terms show ooni)\n", ns, ooniRisksURL)
}

func ooklaWord(s terms.OoklaState) string {
	switch {
	case s.Running:
		return terms.StateRunning
	case s.Installed:
		return terms.StateInstalled
	case s.Accepted:
		return terms.StateAccepted
	}
	return terms.StateNotAccepted
}

// termsShow prints the terms: NMB's summary with the links, or RTR's current version and link.
func termsShow(ctx context.Context, d TermsCLIDeps, engine string, stdout io.Writer) string {
	switch engine {
	case EngineOokla:
		_, _ = fmt.Fprintln(stdout, ookla.Summary)
	case EngineOONI:
		_, _ = fmt.Fprintln(stdout, ooniSummary)
	case EngineRTR:
		t, err := d.rtrTerms(ctx)
		if err != nil {
			return "terms_unreachable"
		}
		_, _ = fmt.Fprintf(stdout, "RTR-NetTest (Austrian regulator RTR): you accept its terms of use, version %d:\n  %s\n"+
			"- the box registers with RTR's control service and its results are stored by RTR;\n"+
			"- RTR publishes results in open data without the box's address.\n", t.Version, t.URL)
	}
	return ""
}

func (d TermsCLIDeps) rtrTerms(ctx context.Context) (terms.RTRTerms, error) {
	ctx, cancel := context.WithTimeout(ctx, termsBound)
	defer cancel()
	return d.RTR.Terms(ctx)
}

// confirmed reads the owner's answer: exactly "yes".
func confirmed(in io.Reader, stdout io.Writer) bool {
	_, _ = fmt.Fprint(stdout, "Type yes to accept: ")
	line, _ := bufio.NewReader(io.LimitReader(in, 64)).ReadString('\n')
	return strings.TrimSpace(line) == "yes"
}

// termsAccept prints the terms, takes "yes" and writes the record; Ookla is installed when
// its program is missing, OONI's runner fetches its program (as the page's Prepare).
func termsAccept(ctx context.Context, d TermsCLIDeps, engine string, stdout, stderr io.Writer) int {
	var shown terms.RTRTerms
	if engine == EngineRTR {
		t, err := d.rtrTerms(ctx)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "terms: refused: terms_unreachable")
			return 1
		}
		shown = t
	}
	if termsShow(ctx, d, engine, stdout) != "" || !confirmed(d.In, stdout) {
		_, _ = fmt.Fprintln(stderr, "terms: not accepted (the answer was not yes)")
		return 1
	}
	var err error
	name := ""
	switch engine {
	case EngineOokla:
		err, name = d.OoklaAccept(d.Now()), ookla.PinnedVersion
	case EngineRTR:
		err = d.RTR.Accept(ctx, shown.Version, d.Now())
		name = d.RTR.State().Service
	case EngineOONI:
		err, name = d.OONI.Accept(d.Now(), false), d.OONI.Version
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "terms: refused: state_write_failed")
		return 1
	}
	d.note(stderr, "cli_"+engine+"_accept", name)
	_, _ = fmt.Fprintf(stdout, "terms: %s accepted\n", engine)
	return d.afterAccept(engine, name, stdout, stderr)
}

// afterAccept gets the engine's program: Ookla's install (nmbd --ookla-install) when it is not
// installed, OONI's fetch by its runner.
func (d TermsCLIDeps) afterAccept(engine, name string, stdout, stderr io.Writer) int {
	switch {
	case engine == EngineOokla && !d.OoklaState().Installed:
		if code := d.OoklaCommand(OoklaInstall, stdout, stderr); code != 0 {
			return code
		}
		d.note(stderr, "cli_ookla_install", name)
	case engine == EngineOONI:
		if err := d.OONI.Prepare(); err != nil {
			_, _ = fmt.Fprintln(stderr, "terms: OONI's runner did not answer; it fetches the program at its next start")
		}
	}
	return 0
}

func termsWithdraw(d TermsCLIDeps, engine string, stdout, stderr io.Writer) int {
	name := ""
	var err error
	switch engine {
	case EngineOokla:
		if code := d.OoklaCommand(OoklaWithdraw, stdout, stderr); code != 0 {
			return code
		}
		name = ookla.PinnedVersion
	case EngineRTR:
		name = d.RTR.State().Service
		err = d.RTR.Withdraw()
	case EngineOONI:
		name, err = d.OONI.Version, d.OONI.Withdraw()
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "terms: refused: state_write_failed")
		return 1
	}
	d.note(stderr, "cli_"+engine+"_withdraw", name)
	_, _ = fmt.Fprintf(stdout, "terms: %s withdrawn\n", engine)
	return 0
}

// note asks the daemon to log the change; a daemon that is not running is said, not fatal
// (the record is written either way).
func (d TermsCLIDeps) note(stderr io.Writer, event, name string) {
	if name == "" {
		name = "-"
	}
	if err := d.Note(event, name); err != nil {
		_, _ = fmt.Fprintf(stderr, "terms: the daemon did not log %s (%v)\n", event, err)
	}
}
