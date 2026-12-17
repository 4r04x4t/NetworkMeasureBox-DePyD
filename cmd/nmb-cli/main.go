//go:build !router

// Command nmb-cli is the box's command-line program (package GAPS-LAST; internal/nmbcli,
// docs/cli/nmb-cli.md). It installs the same seccomp filter as nmbd before it reads anything;
// root's commands run nmbd's own client bodies behind the same Require, and the web reads go
// to the box's own web API on the loopback address only.
package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"time"

	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/buildinfo"
	"nmb/internal/clock"
	"nmb/internal/fulld"
	"nmb/internal/nmbcli"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
)

func main() {
	state := sandbox.Install(sandbox.On)
	st, err := os.Stdin.Stat()
	d := nmbcli.Deps{
		Root:          os.Getuid() == 0,
		Stdin:         os.Stdin,
		StdinTerminal: err != nil || st.Mode()&os.ModeCharDevice != 0,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		Socket:        socket(state),
		Web:           webAPI(),
		Version:       version(),
		ReadSecret:    readSecret,
	}
	os.Exit(nmbcli.Main(d, os.Args[1:]))
}

// socket wires root's commands to nmbd's client bodies, each behind sandbox.Require.
func socket(state sandbox.Outcome) nmbcli.Socket {
	guard := func(stderr io.Writer, run func(sandbox.Proof) int) int {
		proof, err := sandbox.Require(state)
		if err != nil {
			return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
		}
		return run(proof)
	}
	p := fulld.System()
	return nmbcli.Socket{
		Status: func(asJSON bool, o, e io.Writer) int {
			return guard(e, func(pr sandbox.Proof) int { return routerd.Status(pr, fulld.StatusDeps(p, asJSON, o, e)) })
		},
		Results: func(outages bool, o, e io.Writer) int {
			return guard(e, func(pr sandbox.Proof) int { return routerd.Results(pr, fulld.ResultsDeps(p, outages, o, e)) })
		},
		Speed: func(cancel bool, o, e io.Writer) int {
			return guard(e, func(pr sandbox.Proof) int { return routerd.SpeedTest(pr, fulld.SpeedTestDeps(p, cancel, o, e)) })
		},
		Config: func(op nmbcli.ConfigOp, arg string, o, e io.Writer) int {
			return guard(e, func(sandbox.Proof) int { return fulld.ConfigSystem(fulld.ConfigOp(op), arg, o, e) })
		},
		Update: func(apply bool, o, e io.Writer) int {
			op := map[bool]fulld.UpdateOp{false: fulld.UpdateCheck, true: fulld.UpdateApply}[apply]
			// --yes: nmb-cli asked for it already (update --apply --yes, run update.apply --yes).
			return guard(e, func(sandbox.Proof) int { return fulld.UpdateSystem(op, true, rootCall(), nil, o, e) })
		},
		Terms: func(op, engine string, in io.Reader, o, e io.Writer) int {
			return guard(e, func(sandbox.Proof) int { return fulld.TermsSystem(op, engine, rootCallArgs(), in, o, e) })
		},
		LLM: func() ([]byte, error) {
			if _, err := sandbox.Require(state); err != nil {
				return nil, err
			}
			f := p.Folder()
			clk := clock.New(nil, nil)
			link := nmbdctl.Link{Clock: clk, Folder: nmbdlink.Folder{Root: f.Root, RootRule: f.RootRule, Name: f.Name, Rule: f.Rule}}
			ctx, cancel := clk.WithTimeout(context.Background(), llmWait)
			defer cancel()
			text, _, err := link.LLM(ctx)
			return text, err
		},
		Report: func(opts nmbcli.ReportOptions, o, e io.Writer) int {
			return guard(e, func(sandbox.Proof) int {
				return fulld.ReportSystem(p, fulld.ReportOptions{
					Window: opts.Window, Lang: opts.Lang, HTMLPath: opts.HTMLPath,
					CSVDir: opts.CSVDir, JSONSummary: opts.JSONSummary, SendEmail: opts.SendEmail,
				}, rootCallArgs(), o, e)
			})
		},
	}
}

// llmWait bounds root's llm: the verb's own 2 minutes and the reading of the parts.
const llmWait = 3 * time.Minute

// rootCallArgs asks the daemon one verb with its args as root's CLI.
func rootCallArgs() func(ctx context.Context, verb string, args, out any) error {
	clk, folder := clock.New(nil, nil), fulld.System().Folder()
	return func(ctx context.Context, verb string, args, out any) error {
		return routerd.CallRoot(ctx, clk, folder, verb, args, out)
	}
}

// rootCall asks the daemon one verb as root's CLI over the control socket (as nmbd's).
func rootCall() func(ctx context.Context, verb string, out any) error {
	clk, folder := clock.New(nil, nil), fulld.System().Folder()
	return func(ctx context.Context, verb string, out any) error {
		return routerd.CallRoot(ctx, clk, folder, verb, struct{}{}, out)
	}
}

// webAPI is the box's own web API on the loopback address; no proxy, no redirect followed.
func webAPI() nmbcli.Web {
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return nmbcli.Web{Base: "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(fulld.WebPort)), Client: client, Clock: clock.New(nil, nil)}
}

// version is the build's revision, or "unknown".
func version() string {
	fields, err := buildinfo.Read(debug.ReadBuildInfo)
	if err != nil {
		return "unknown"
	}
	for _, f := range fields {
		if f.Key == "revision" {
			return f.Value
		}
	}
	return "unknown"
}
