//go:build !router

package devlog

import (
	"bytes"

	obslog "nmb/internal/obs/log"
	"nmb/internal/web/server"
)

func (a *Area) servePurge(r *server.Request) server.Answer {
	comp := r.Body.Str("component")
	if comp != "" && comp != "all" {
		s, ok := a.source(comp)
		if !ok || s.Purge == nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the service has no log purge"}}
		}
	}
	cleared := map[string][]obslog.Cleared{}
	var purged []string
	var missing []string
	for _, s := range a.d.Sources {
		if comp != "" && comp != "all" && comp != s.Name {
			continue
		}
		if s.Purge == nil {
			missing = append(missing, s.Name)
			continue
		}
		c, err := s.Purge(r.Ctx)
		if err != nil {
			missing = append(missing, s.Name)
			continue
		}
		cleared[s.Name] = c
		purged = append(purged, s.Name)
	}
	if a.d.Audit != nil && len(purged) > 0 {
		a.d.Audit(auditPurge, purged)
	}
	if missing == nil {
		missing = []string{}
	}
	return server.Answer{Body: map[string]any{"cleared": cleared, "unavailable": missing}}
}

func (a *Area) formatLogs(lines []Line, jsonl bool) []byte {
	var buf bytes.Buffer
	for _, l := range lines {
		if jsonl {
			buf.Write(l.Record)
			buf.WriteByte('\n')
			continue
		}
		buf.WriteString(lineText(l))
		buf.WriteByte('\n')
	}
	out := buf.String()
	if a.d.MD.Scrub != nil {
		out = a.d.MD.Scrub(out)
	}
	return []byte(out)
}

func (a *Area) serveLogsDownload(r *server.Request) server.Answer {
	lines, _ := a.gather(r.Ctx, r.Query.Str("component"), r.Query.Str("level"), r.Query.Str("q"), perService)
	jsonl := r.Query.Str("format") == "jsonl"
	name := "nmb-logs.txt"
	if jsonl {
		name = "nmb-logs.jsonl"
	}
	return server.Answer{Body: server.Document{
		Type:     server.DocText,
		Inline:   false,
		FileName: name,
		Bytes:    a.formatLogs(lines, jsonl),
	}}
}

func (a *Area) serveLogsRaw(r *server.Request) server.Answer {
	lines, _ := a.gather(r.Ctx, r.Query.Str("component"), r.Query.Str("level"), r.Query.Str("q"), perService)
	return server.Answer{Body: server.Document{
		Type:     server.DocText,
		Inline:   true,
		FileName: "nmb-logs-raw.txt",
		Bytes:    a.formatLogs(lines, false),
	}}
}
