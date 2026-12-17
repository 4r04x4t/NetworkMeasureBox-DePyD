//go:build !router

package devlog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"time"

	"nmb/internal/web/server"
)

const (
	// MaxBundleBytes bounds total uncompressed data written into nmb-diagnostics.tar.gz.
	MaxBundleBytes = 2 << 20
	bundleName     = "nmb-diagnostics.tar.gz"
)

type bundleEntry struct {
	name string
	data []byte
}

func writeTarEntry(tw *tar.Writer, mod time.Time, name string, data []byte) error {
	hdr := &tar.Header{
		Name:    "nmb-diagnostics/" + name,
		Mode:    0o640,
		Size:    int64(len(data)),
		ModTime: mod,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func buildTarGzip(entries []bundleEntry, mod time.Time) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	used := 0
	for _, e := range entries {
		if len(e.data) == 0 || used+len(e.data) > MaxBundleBytes {
			continue
		}
		used += len(e.data)
		if err := writeTarEntry(tw, mod, e.name, e.data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (a *Area) serveDiagBundle(r *server.Request) server.Answer {
	if a.d.MD.Scrub == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no scrubber"}}
	}
	scrubJSON := func(v any) []byte {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return nil
		}
		return []byte(a.d.MD.Scrub(string(b)) + "\n")
	}
	mdText, _ := a.Markdown(r.Ctx)
	lines, _ := a.gather(r.Ctx, "all", "all", "", perService)
	var logBuf bytes.Buffer
	for _, l := range lines {
		logBuf.Write(l.Record)
		logBuf.WriteByte('\n')
	}
	entries := []bundleEntry{
		{name: "diagnostics.md", data: []byte(mdText)},
		{name: "diagnostics.json", data: scrubJSON(a.diagBody(r.Ctx))},
		{name: "logs.jsonl", data: []byte(a.d.MD.Scrub(logBuf.String()))},
	}
	if a.d.Services != nil {
		entries = append(entries, bundleEntry{name: "services.json", data: scrubJSON(a.d.Services(r.Ctx))})
	}
	if a.d.Settings != nil {
		entries = append(entries, bundleEntry{name: "settings.json", data: scrubJSON(a.d.Settings(r.Ctx))})
	}
	gz, err := buildTarGzip(entries, a.d.Now().UTC())
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeInternal, Detail: "could not create diagnostic bundle"}}
	}
	return server.Answer{Body: server.Document{Type: server.DocGzip, Inline: false, Bytes: gz, FileName: bundleName}}
}
