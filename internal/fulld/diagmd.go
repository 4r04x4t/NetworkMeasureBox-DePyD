//go:build !router

package fulld

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"nmb/internal/netx"
	"nmb/internal/redact"
	"nmb/internal/speedstore"
	"nmb/internal/web/api/crashes"
	"nmb/internal/web/api/devlog"
)

// The Markdown diagnostics' parts on the box (package MISCGAPS c): the links from the kernel
// (name, flags, MTU, addresses; the hardware address is never read into the text), the default
// routes, the newest result rows, the crash heads and the LLM profile's scrubber.

const diagResults = 20

func (p Places) mdParts(store *speedstore.Store) devlog.MDParts {
	sc, err := redact.BuildScrubber(redact.ProfileLLM, nil)
	parts := devlog.MDParts{Links: diagLinks, Routes: diagRoutes(netx.SystemSources()),
		Results: diagRows(store), Crashes: crashHeads(crashFiles{p})}
	if err == nil {
		parts.Scrub = func(s string) string { return string(sc.Scrub(nil, []byte(s))) }
	}
	return parts
}

func diagLinks(context.Context) []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return []string{"(the links cannot be read)"}
	}
	out := make([]string, 0, len(ifs))
	for _, i := range ifs {
		var addrs []string
		if as, err := i.Addrs(); err == nil {
			for _, a := range as {
				addrs = append(addrs, a.String())
			}
		}
		out = append(out, fmt.Sprintf("%s: %s, MTU %d, %s", i.Name, i.Flags, i.MTU, strings.Join(addrs, " ")))
	}
	return out
}

func diagRoutes(src netx.Sources) func(context.Context) []string {
	return func(context.Context) []string {
		var out []string
		for _, fam := range []string{"IPv4", "IPv6"} {
			read := netx.DefaultRoute4
			if fam == "IPv6" {
				read = netx.DefaultRoute6
			}
			if r, err := read(src); err == nil {
				out = append(out, fmt.Sprintf("%s default: link %s, metric %d", fam, r.Link, r.Metric))
			} else {
				out = append(out, fam+" default: none")
			}
		}
		return out
	}
}

// diagRows are the newest result rows, newest last: time, engine, status and the figures it has.
func diagRows(st *speedstore.Store) func(context.Context) []string {
	return func(context.Context) []string {
		if st == nil {
			return nil
		}
		pg, err := st.Rows(max(st.LastID()-diagResults, 0), diagResults)
		if err != nil {
			return []string{"(the results cannot be read)"}
		}
		out := make([]string, 0, len(pg.Rows))
		for _, r := range pg.Rows {
			out = append(out, rowText(r))
		}
		return out
	}
}

func rowText(r speedstore.Row) string {
	s := time.Unix(r.TS/1000, 0).UTC().Format(time.RFC3339) + " " + r.Engine + " " + r.Trigger + " " + r.Status
	if r.DownBps != nil {
		s += fmt.Sprintf(", down %.1f Mbit/s", float64(*r.DownBps)/1e6)
	}
	if r.UpBps != nil {
		s += fmt.Sprintf(", up %.1f Mbit/s", float64(*r.UpBps)/1e6)
	}
	if r.PingUs != nil {
		s += fmt.Sprintf(", ping %.1f ms", float64(*r.PingUs)/1000)
	}
	if r.Error != nil {
		s += ", error: " + *r.Error
	}
	return s
}

func crashHeads(f crashes.Files) func(context.Context) []string {
	return func(context.Context) []string {
		b, err := f.Read()
		if err != nil {
			return []string{"(the crash list cannot be read)"}
		}
		l, err := crashes.Parse(b)
		if err != nil {
			return []string{"(the crash list cannot be read)"}
		}
		out := make([]string, 0, len(l))
		for _, e := range l {
			out = append(out, fmt.Sprintf("%s %s %s: %s", time.Unix(e.Found, 0).UTC().Format(time.RFC3339), e.Program, e.Version,
				strings.ReplaceAll(e.Head, "\n", " | ")))
		}
		return out
	}
}
