//go:build !router

package server

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// Document is an answer that is a whole file rather than JSON (the SLA dossier and its CSV
// files, package R-03b): the bytes are made in full before anything is sent, so a failed render
// sends nothing (brief R-03 4.16). Only the types below are allowed.
type Document struct {
	Type     string // one of the Doc types below
	FileName string // the download name: [A-Za-z0-9._-] only, else no name is given
	Inline   bool   // shown in the browser (the dossier); false: saved
	Bytes    []byte
	// Sandbox: the bytes are a foreign page (a captive portal's, GAPS-6 item 6) shown in a frame
	// of the Web UI: cspPortal (no script, no form, no request, an opaque origin). DocHTML only.
	Sandbox bool
}

// The document types.
const (
	DocHTML = "text/html; charset=utf-8"
	DocCSV  = "text/csv; charset=utf-8"
	// DocCSS is a style sheet the box wrote itself from checked values (package P-09s: the
	// chosen theme's colour tokens); never a byte of an uploaded file.
	DocCSS = "text/css; charset=utf-8"
	// DocPCAP is a packet capture file the box's capture helper wrote (package G7b); saved only.
	DocPCAP = "application/vnd.tcpdump.pcap"
)

// cspDocument is the dossier's policy: no script, no request of any kind; its own inline style
// and inline SVG only.
const cspDocument = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'none'; " +
	"base-uri 'none'; form-action 'none'"

// cspPortal is a foreign page's policy: the sandbox without any token (no script, no form, no
// plugin, no navigation of the Web UI, an origin of its own), nothing loaded but its inline
// style and data: images, framed only by the Web UI itself.
const cspPortal = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'self'; " +
	"base-uri 'none'; form-action 'none'"

func safeFileName(n string) bool {
	if n == "" || len(n) > 128 || strings.HasPrefix(n, ".") {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func writeDocument(x *exchange, d Document) {
	if d.Type != DocHTML && d.Type != DocCSV && d.Type != DocCSS && d.Type != DocPCAP {
		x.fail(errCode(CodeInternal, "the answer could not be encoded"))
		return
	}
	h := x.w.Header()
	h.Set("Content-Type", d.Type)
	h.Set("Cache-Control", cacheNever)
	h.Set("Content-Security-Policy", cspDocument)
	if d.Sandbox && d.Type == DocHTML {
		h.Set("Content-Security-Policy", cspPortal)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "SAMEORIGIN") // the Web UI's own frame only
	}
	h.Set("Vary", "Accept-Encoding")
	disp := "attachment"
	if d.Inline && d.Type != DocPCAP {
		disp = "inline"
	}
	if safeFileName(d.FileName) {
		disp += `; filename="` + d.FileName + `"`
	}
	if d.Type != DocCSS {
		h.Set("Content-Disposition", disp)
	}
	body := d.Bytes
	if len(body) > gzipFrom && acceptsGzip(x.r) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		if zw.Close() == nil {
			body = buf.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	x.w.WriteHeader(http.StatusOK)
	_, _ = x.w.Write(body)
}
