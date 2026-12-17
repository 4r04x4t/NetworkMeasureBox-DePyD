//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/netdsvc"
	"nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/report/llmbundle"
	"nmb/internal/routerd"
	"nmb/internal/web/api/devlog"
	"nmb/internal/web/server"
)

// openNmbdLog builds nmbd's log on stderr (its level.json in the run folder, for this boot) and
// gives the writer the daemon's text lines go to.
func openNmbdLog(runDir string, stderr io.Writer) (*svclog.Svc, io.Writer) {
	lg, err := svclog.Open(log.CompNmbd(), svclog.Options{Out: stderr,
		Journal: svclog.OnJournal(os.Stderr), RunDir: runDir, Trace: true})
	if err != nil {
		return nil, stderr
	}
	return lg, lg.TextWriter("nmbd: ")
}

func errRefused() error { return errors.New("log verb refused") }

func nmbdSource(self *svclog.Svc) devlog.Source {
	return devlog.Source{Name: "nmbd", Trace: true,
		Get: func(context.Context) (svclog.State, error) {
			st, code := self.Answer(svclog.VerbGet, "", 0, 0, "owner")
			return deref(st, code)
		},
		Level: func(_ context.Context, l string, m, max int) (svclog.State, error) {
			st, code := self.Answer(svclog.VerbLevel, l, m, max, "owner")
			return deref(st, code)
		},
		Tail: func(_ context.Context, lv, q string, n int) (log.Page, error) {
			pg, code := self.Tail(lv, q, n, nil)
			if code != "" {
				return log.Page{}, errRefused()
			}
			return *pg, nil
		},
		Purge: func(context.Context) ([]log.Cleared, error) {
			cl, code := self.Purge(log.ScopeAll)
			if code != "" {
				return nil, errRefused()
			}
			return cl, nil
		}}
}

func netdSource(clk clock.Clock) devlog.Source {
	return devlog.Source{Name: "netd", Trace: true,
		Get: func(ctx context.Context) (svclog.State, error) {
			a, err := netdsvc.CallLog(ctx, netdDial, clk, netdsvc.LogRequest{Op: svclog.VerbGet})
			return stateOf(a.Log, err)
		},
		Level: func(ctx context.Context, l string, m, max int) (svclog.State, error) {
			a, err := netdsvc.CallLog(ctx, netdDial, clk, netdsvc.LogRequest{Op: svclog.VerbLevel, Level: l, Minutes: m, MaxMinutes: max, By: "owner"})
			return stateOf(a.Log, err)
		},
		Tail: func(ctx context.Context, lv, q string, n int) (log.Page, error) {
			a, err := netdsvc.CallLog(ctx, netdDial, clk, netdsvc.LogRequest{Op: svclog.VerbTail, Level: lv, Q: q, Limit: n})
			if err != nil || a.Tail == nil {
				return log.Page{}, errRefused()
			}
			return *a.Tail, nil
		},
		Purge: func(ctx context.Context) ([]log.Cleared, error) {
			a, err := netdsvc.CallLog(ctx, netdDial, clk, netdsvc.LogRequest{Op: svclog.VerbPurge})
			if err != nil {
				return nil, err
			}
			return a.Purged, nil
		}}
}

// devlogArea registers the developer log area over each service's control socket.
func (p Places) devlogArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		bound := func() time.Time { return clk.Wall().Add(3 * time.Second) }
		sources := []devlog.Source{nmbdSource(p.log), netdSource(clk)}
		sources = append(sources, p.moreSources(clk, bound)...)
		a, err := devlog.New(p.devlogDeps(clk, gp, sources))
		if err != nil {
			return err
		}
		p.md.set(a.Markdown) // the bot's /diag (package GAPS-4)
		b, err := llmbundle.New(p.llmDeps(clk, gp.Runner, historyOf(gp), netdDial, a.Warnings))
		if err != nil {
			return err
		}
		p.llm.setBuilder(b) // the AI summary of the web route and the bot's /ai and /llm (LLMB)
		return a.Register(srv)
	}
}

// devlogDeps are the diagnostics area's parts beside the log sources.
func (p Places) devlogDeps(clk clock.Clock, gp routerd.GeneralParts, sources []devlog.Source) devlog.Deps {
	src := p.speedconfSource()
	return devlog.Deps{Sources: sources, Audit: gp.Audit, Now: clk.Wall,
		Settings: p.settingsDiag(schema.Load()), Services: p.servicesDiag(gp.Clock), MD: p.mdParts(gp.Store),
		MaxMinutes: func() int { return speedconf.DebugTTLMin(src) }, LLM: p.llmText,
		Facts: func(context.Context) map[string]any {
			return map[string]any{"version": Identity(debug.ReadBuildInfo), "go": runtime.Version(),
				"arch": runtime.GOARCH, "os": runtime.GOOS, "profile": ProfileName}
		}}
}

type sockCall func(ctx context.Context, verb, level, q string, minutes, max, limit int) (json.RawMessage, json.RawMessage, error)

func socketSource(name string, call sockCall) devlog.Source {
	return devlog.Source{Name: name,
		Get: func(ctx context.Context) (svclog.State, error) {
			l, _, err := call(ctx, svclog.VerbGet, "", "", 0, 0, 0)
			return stateRaw(l, err)
		},
		Level: func(ctx context.Context, lv string, m, max int) (svclog.State, error) {
			l, _, err := call(ctx, svclog.VerbLevel, lv, "", m, max, 0)
			return stateRaw(l, err)
		},
		Tail: func(ctx context.Context, lv, q string, n int) (log.Page, error) {
			_, t, err := call(ctx, svclog.VerbTail, lv, q, 0, 0, n)
			var pg log.Page
			if err != nil || json.Unmarshal(t, &pg) != nil {
				return log.Page{}, errRefused()
			}
			return pg, nil
		}}
}

func deref(st *svclog.State, code string) (svclog.State, error) {
	if code != "" || st == nil {
		return svclog.State{}, errRefused()
	}
	return *st, nil
}

func stateOf(st *svclog.State, err error) (svclog.State, error) {
	if err != nil {
		return svclog.State{}, err
	}
	return deref(st, "")
}

func stateRaw(b json.RawMessage, err error) (svclog.State, error) {
	var st svclog.State
	if err != nil || json.Unmarshal(b, &st) != nil || st.Component == "" {
		return svclog.State{}, errRefused()
	}
	return st, nil
}
